package web

import (
	"encoding/hex"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/proeugene/logfalcon/internal/msp"
	"github.com/proeugene/logfalcon/internal/recordinghealth"
	"github.com/proeugene/logfalcon/internal/storage"
)

// Only one request may allocate a scan buffer and decode frames at a time.
var recordingScan = make(chan struct{}, 1)

func recordingHealthURL(id string) string { return "/recording/health?session=" + url.QueryEscape(id) }

func (s *Server) handleRecordingHealth(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("session")
	if !validCaptureSession(id) {
		s.sendError(w, r, 404, "Saved recording not found.")
		return
	}
	select {
	case recordingScan <- struct{}{}:
		defer func() { <-recordingScan }()
	default:
		w.Header().Set("Retry-After", "5")
		s.sendError(w, r, 503, "Another recording check is running. Try again shortly.")
		return
	}
	m, err := readExtractionManifest(s.storagePath, id)
	if err != nil {
		s.sendError(w, r, 404, "Saved recording manifest unavailable.")
		return
	}
	data, ok := readHealthBytes(s.storagePath, id, m, 0, recordinghealth.InspectBytes)
	if !ok {
		s.sendError(w, r, 409, "The saved recording is missing, unreadable or differs in length from its manifest. Health is unknown.")
		return
	}
	if r.Context().Err() != nil {
		return
	}
	report, eligible, mismatch := inspectSavedCopy(m, data)
	if mismatch {
		s.sendError(w, r, 409, "The saved file differs from its recorded SHA-256. Keep the controller data and check storage.")
		return
	}
	ref, config := s.healthReference(id, m)
	s.sendHTML(w, r, 200, renderRecordingHealth(s.Version, id, report, ref, config, checkedCapacity(m, report, eligible)))
}

// Read from a pinned file, bounding allocation before converting to int on ARM.
func readHealthBytes(root, id string, m *storage.Manifest, offset, limit int64) ([]byte, bool) {
	if m.Version != 1 || m.File.Name != storage.RawFlashFilename || offset < 0 || offset >= m.File.Bytes {
		return nil, false
	}
	f, err := storage.OpenSessionFile(root, id, storage.RawFlashFilename)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	before, err := f.Stat()
	if err != nil || before.Size() != m.File.Bytes {
		return nil, false
	}
	data := make([]byte, min(limit, m.File.Bytes-offset))
	if _, err = f.ReadAt(data, offset); err != nil {
		return nil, false
	}
	after, err := f.Stat()
	return data, err == nil && after.Size() == before.Size() && after.ModTime().Equal(before.ModTime())
}

// Follow the historical comparison for this session, never the live controller pointer.
func (s *Server) healthReference(id string, m *storage.Manifest) (string, map[string]string) {
	check, err := storage.ReadCaptureCheck(s.storagePath, id)
	if err != nil || check.Comparison.ReferenceSessionID == "" || check.SHA256 != m.File.SHA256 || check.Bytes != m.File.Bytes {
		return "", nil
	}
	uid := m.FC.UID
	if len(uid) != 24 || uid == strings.Repeat("0", 24) || strings.EqualFold(uid, strings.Repeat("f", 24)) {
		return "", nil
	}
	controller, _, _ := strings.Cut(id, "/")
	if _, err := hex.DecodeString(uid); err != nil || m.FC.Variant != "BTFL" || m.FC.BlackboxDevice != msp.BlackboxDeviceFlash || controller != "fc_BTFL_uid-"+uid[:8] {
		return "", nil
	}
	ref := check.Comparison.ReferenceSessionID
	prior, err := storage.ReadManifest(s.storagePath, ref)
	if err != nil || prior.FC.UID != uid || prior.FC.Variant != m.FC.Variant || prior.File.Bytes != check.Comparison.ReferenceBytes || len(prior.Recordings) == 0 {
		return "", nil
	}
	if !prior.ControllerDataRetained || prior.EraseAttempted || prior.EraseCompleted || prior.FC.BlackboxDevice != msp.BlackboxDeviceFlash {
		return "", nil
	}
	digest := prior.File.SHA256
	if saved := check.Comparison.ReferenceSHA256; saved != "" && digest != saved {
		return "", nil
	}
	if len(digest) != 64 || strings.ToLower(digest) != digest {
		return "", nil
	}
	if _, err := hex.DecodeString(digest); err != nil || (check.Comparison.Outcome == storage.CaptureIdentical && digest != m.File.SHA256) {
		return "", nil
	}
	offset := prior.Recordings[len(prior.Recordings)-1].Offset
	data, ok := readHealthBytes(s.storagePath, ref, prior, offset, recordinghealth.MaxHeader+1)
	if !ok {
		return "", nil
	}
	return ref, recordinghealth.ReferenceHeader(data).Config
}

func renderRecordingHealth(version, id string, report recordinghealth.Report, ref string, config map[string]string, capacity string) string {
	var b strings.Builder
	b.WriteString(pageIntro("", "Recording health", "Experimental · Advisory only. This check cannot establish flight duration, completeness, playability or copy integrity. It never changes the saved file or erase decisions."))
	download := url.URL{Path: "/download/" + id + "/" + storage.RawFlashFilename}
	fmt.Fprintf(&b, `<div class="editor"><section class="panel form-panel"><div class="health-actions"><a class="btn primary" href="%s">Download original .bbl</a><a class="btn secondary" href="%s">Recording details</a></div>`, esc(download.String()), esc(recordingURL(id)))
	fmt.Fprintf(&b, `<p><a class="text-link" href="%s">Use Blackbox Viewer</a></p>`, esc(explorerURL(id)))
	fmt.Fprintf(&b, `<p class="technical">%s</p><p>Read %d bytes. The check covers up to 8 MiB, 32 candidates and 262,144 main samples. Product markers can be missing or occur inside data.</p>`, esc(id), report.Bytes)
	if report.Limited {
		b.WriteString("<p><strong>Partial results.</strong> The byte or candidate limit was reached. More recordings may exist.</p>")
	}
	if len(report.Recordings) == 0 {
		b.WriteString("<p>No exact recording header found in the bytes read. Recording health is unknown.</p>")
	}
	if len(config) > 0 {
		fmt.Fprintf(&b, `<p>Values are compared with the last indexed header of the file currently at <a href="%s">the saved reference path</a>. Older copies may lack a reference digest. The reference is not rehashed here, so a replacement file may differ. Only shared declarations are compared.</p>`, esc(recordingURL(ref)))
	} else {
		b.WriteString("<p>Reference comparison unavailable. No matching saved reference header could be read.</p>")
	}
	b.WriteString("</section>")
	b.WriteString(capacity)
	for i, c := range report.Recordings {
		fmt.Fprintf(&b, `<section class="panel form-panel"><h2>Candidate %d · %s</h2><p class="technical">Byte %d · %d bytes</p><p>%s</p>`, i+1, esc(c.State), c.Offset, c.Bytes, esc(c.Reason))
		if c.DuplicateOf != 0 {
			fmt.Fprintf(&b, "<p>Bytes match candidate %d.</p>", c.DuplicateOf)
		}
		span, gaps := "unknown", "Gap evidence unknown."
		if c.SpanUS != nil {
			span = fmt.Sprintf("%d µs", *c.SpanUS)
			if *c.SpanUS >= 1000000 {
				span = fmt.Sprintf("%.3f s (%s)", float64(*c.SpanUS)/1e6, span)
			}
			gaps = "Iteration steps and increasing times agree in the decoded prefix. Gaps can go undetected."
		}
		if c.Gap != "" {
			gaps = "Possible gap or reset. " + c.Gap
		}
		if c.MaxIntervalUS > 0 {
			gaps += fmt.Sprintf(" Longest observed interval %d µs.", c.MaxIntervalUS)
		}
		fmt.Fprintf(&b, "<p>%d decoded samples · Observed span %s</p><p>%s</p>", c.Samples, span, esc(gaps))
		b.WriteString("<h3>Declared fields</h3><p>" + esc(healthChannels(c.Header.Fields)) + "</p><p class=\"field-note\">Field names alone cannot confirm sensor data or working telemetry.</p>")
		writeHealthConfig(&b, c.Header.Config, config)
		b.WriteString("</section>")
	}
	b.WriteString("</div>")
	return renderShell("Recording health", "dashboard", version, b.String(), "")
}

func healthChannels(f *recordinghealth.Fields) string {
	if f == nil {
		return "Filtered and unfiltered gyro, motor and RPM fields unknown."
	}
	indexes := func(name string, ids []int) string {
		if len(ids) == 0 {
			return "No " + name + " fields."
		}
		return fmt.Sprintf("%s indices %v.", name, ids)
	}
	return gyroGroup("Filtered", f.Filtered) + " " + gyroGroup("Unfiltered", f.Unfiltered) + " " + indexes("motor", f.Motors) + " " + indexes("eRPM", f.RPM)
}

func writeHealthConfig(b *strings.Builder, current, prior map[string]string) {
	if len(current) == 0 {
		b.WriteString("<p>Selected configuration values unknown.</p>")
		return
	}
	changes, compared := 0, 0
	var rows strings.Builder
	for _, key := range slices.Sorted(maps.Keys(current)) {
		value := current[key]
		fmt.Fprintf(&rows, "<li>%s · %s", esc(key), esc(value))
		if old, ok := prior[key]; ok {
			compared++
			if old != value {
				changes++
				fmt.Fprintf(&rows, " <strong>(reference %s)</strong>", esc(old))
			}
		} else if len(prior) > 0 {
			rows.WriteString(" (reference unknown)")
		}
		rows.WriteString("</li>")
	}
	b.WriteString(`<details class="technical"><summary>Selected configuration`)
	if compared > 0 {
		fmt.Fprintf(b, " · %d of %d compared values changed", changes, compared)
	} else if len(prior) > 0 {
		b.WriteString(" · No shared values")
	}
	b.WriteString("</summary><ul>" + rows.String() + "</ul></details>")
}
