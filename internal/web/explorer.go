package web

import (
	_ "embed"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/proeugene/logfalcon/internal/recordinghealth"
	"github.com/proeugene/logfalcon/internal/storage"
)

//go:embed explorer.js
var explorerJS string

//go:embed explorer.css
var explorerCSS string

func explorerURL(id string) string { return "/recording/explorer?session=" + url.QueryEscape(id) }

func explorerAttrs(href string) string {
	if href == "" {
		return " hidden"
	}
	return ` href="` + esc(href) + `"`
}

func (s *Server) handleExplorer(w http.ResponseWriter, r *http.Request) {
	// Keep Origin on same-site form submissions for the simulator's POST guard.
	// The external app link also explicitly suppresses its referrer.
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("X-DNS-Prefetch-Control", "off")
	q, err := url.ParseQuery(r.URL.RawQuery)
	id := q.Get("session")
	if err != nil || len(q) != 1 || len(q["session"]) != 1 || !validCaptureSession(id) {
		s.sendError(w, r, 404, "Choose one saved copy from the library.")
		return
	}
	select {
	case recordingScan <- struct{}{}:
		defer func() { <-recordingScan }()
	default:
		w.Header().Set("Retry-After", "5")
		s.sendError(w, r, 503, "A recording check is running. Try again shortly.")
		return
	}
	m, err := storage.ReadManifest(s.storagePath, id)
	if err != nil {
		s.sendError(w, r, 404, "Cannot read the saved manifest. Check this copy in Recordings.")
		return
	}
	// Older manifests can lack file names, hashes and controller information.
	// Retain the ordinary full-file path whenever its existing length check passes.
	f, err := storage.OpenSessionFile(s.storagePath, id, storage.RawFlashFilename)
	if err != nil {
		s.sendError(w, r, 404, "The original recording is unavailable.")
		return
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || st.Size() <= 0 || st.Size() != m.File.Bytes {
		s.sendError(w, r, 409, "The file size differs from its saved manifest or the copy is empty. Check storage.")
		return
	}
	data := make([]byte, min(st.Size(), int64(recordinghealth.InspectBytes)))
	_, err = f.ReadAt(data, 0)
	after, statErr := f.Stat()
	if err != nil || statErr != nil || after.Size() != st.Size() || !after.ModTime().Equal(st.ModTime()) {
		s.sendError(w, r, 409, "Could not read a stable copy. Check storage and retry.")
		return
	}
	if r.Context().Err() != nil {
		return
	}
	report, eligible, mismatch := inspectSavedCopy(m, data)
	headers := m.Recordings
	if len(headers) == 0 {
		headers = storage.ReadHeaderPrefix(io.NewSectionReader(f, 0, st.Size()))
	}
	original := url.URL{Path: "/download/" + id + "/" + storage.RawFlashFilename}
	var b strings.Builder
	b.WriteString("<style>" + explorerCSS + "</style>")
	b.WriteString(pageIntro("", "Blackbox Viewer", "Save the .bbl here, then choose it in the Betaflight App."))
	b.WriteString(`<div class="handover"><div class="handover-main"><section class="panel handover-step"><span class="eyebrow">Step 1</span><h2>Save a recording</h2>`)
	if mismatch {
		b.WriteString(`<p class="warning-card" role="alert">The saved file differs from its recorded SHA-256. Keep the controller data. Download the original for investigation only.</p>`)
	}
	name := bblDownloadName(id, headers)
	fmt.Fprintf(&b, `<p class="handover-name">%s</p><div class="handover-buttons"><a class="btn primary" id="original" href="%s">%s Download original · %s</a>`, esc(name), esc(original.String()), icon("download"), recordingSize(st.Size()))
	if eligible {
		shareButton(&b, name, m.File.SHA256, st.Size(), "original")
	}
	b.WriteString(`</div><p class="field-note">The original includes every byte of this copy. Keep it even if you save a single recording.</p>`)
	if eligible {
		writeChoices(&b, id, s.csrfToken, m, report)
	} else if !mismatch {
		reason := "A complete set of recording boundaries could not be verified."
		if st.Size() > recordinghealth.InspectBytes {
			reason = "This copy exceeds the 8 MiB check limit."
		} else if report.Limited {
			reason = "The recording check reached its scan limit."
		}
		fmt.Fprintf(&b, `<p class="field-note">%s Use the whole file and choose a log in Blackbox Viewer if available.</p>`, reason)
	}
	b.WriteString(`<p id="share-result" class="field-note" role="status"></p></section>`)
	b.WriteString(viewerInstructions)
	b.WriteString(`</div><aside class="handover-info"><section class="panel handover-step"><h2>Recording check</h2>`)
	if mismatch {
		b.WriteString("<p>Recording evidence unavailable due to the checksum mismatch.</p>")
	} else {
		writeReadiness(&b, report)
	}
	if !mismatch && m.Version == 1 && m.File.Name == storage.RawFlashFilename {
		fmt.Fprintf(&b, `<a class="text-link" href="%s">Full recording health</a>`, esc(recordingHealthURL(id)))
	}
	b.WriteString("</section>")
	if !mismatch {
		b.WriteString(checkedCapacity(id, m, report, eligible))
	}
	fmt.Fprintf(&b, `<a class="text-link" href="%s">Recording details</a></aside></div>`, esc(recordingURL(id)))
	s.sendHTML(w, r, 200, renderShell("Blackbox Viewer", "dashboard", s.Version, b.String(), explorerJS))
}

func writeChoices(b *strings.Builder, id, csrf string, m *storage.Manifest, report recordinghealth.Report) {
	b.WriteString(`<details class="handover-choices"><summary>Choose individual recordings (` + fmt.Sprint(len(report.Recordings)) + `)</summary><p class="field-note">Last in file first. File order does not establish flight times. Individual files omit padding.</p>`)
	fmt.Fprintf(b, `<form id="extract-form" action="/recording/selected" method="post"><input type="hidden" name="session" value="%s"><input type="hidden" name="dump" value="%s"><input type="hidden" name="csrf_token" value="%s">`, esc(id), esc(m.File.SHA256), esc(csrf))
	for i := len(report.Recordings) - 1; i >= 0; i-- {
		c := report.Recordings[i]
		linkID := fmt.Sprintf("extract-%d", i)
		fmt.Fprintf(b, `<div class="handover-row"><label><input type="checkbox" name="pick" value="%d:%s"> Recording %d</label><span class="field-note">%s`, c.Offset, esc(c.SHA256), i+1, recordingSize(int64(c.Bytes)))
		if c.SpanUS != nil {
			fmt.Fprintf(b, " · %.3f s sampled", float64(*c.SpanUS)/1e6)
		}
		if c.DuplicateOf > 0 {
			fmt.Fprintf(b, " · Same bytes as recording %d", c.DuplicateOf)
		}
		fmt.Fprintf(b, `</span><div class="handover-buttons"><a class="btn" id="%s" href="%s" aria-label="Download recording %d">Download .bbl</a>`, linkID, esc(extractionURL(id, c, m.File.SHA256)), i+1)
		shareButton(b, extractedName(id, c), c.SHA256, int64(c.Bytes), linkID)
		b.WriteString("</div></div>")
	}
	b.WriteString(`<button id="zip-picks" class="secondary">Download selected ZIP</button><p class="field-note">Unzip before opening the .bbl files.</p></form></details>`)
}

func shareButton(b *strings.Builder, name, digest string, size int64, link string) {
	fmt.Fprintf(b, `<button type="button" hidden class="secondary prepare-share" data-link="%s" data-name="%s" data-size="%d" data-digest="%s">Prepare to share</button>`, link, esc(name), size, esc(digest))
}

func writeReadiness(b *strings.Builder, report recordinghealth.Report) {
	if report.Limited {
		b.WriteString(`<p class="warning-card">Partial check. Later recordings may be outside the scan.</p>`)
	}
	if len(report.Recordings) == 0 {
		b.WriteString("<p>No supported recording header found in the bytes checked.</p>")
		return
	}
	for i := len(report.Recordings) - 1; i >= 0; i-- {
		c := report.Recordings[i]
		open := ""
		if i == len(report.Recordings)-1 {
			open = " open"
		}
		fmt.Fprintf(b, `<details class="readiness"%s><summary>Recording %d · %s</summary><p>%s</p><p>%s</p>`, open, i+1, esc(c.State), esc(c.Reason), esc(healthChannels(c.Header.Fields)))
		if c.Gap != "" {
			fmt.Fprintf(b, "<p>%s</p>", esc(c.Gap))
		}
		if f := c.Header.Fields; f != nil {
			if f.Filtered == 7 && f.Unfiltered == 7 {
				b.WriteString("<p>Both gyro sets declare all three axes for comparison in the viewer.</p>")
			} else {
				b.WriteString("<p>A full three-axis comparison needs both gyro sets.</p>")
			}
			if len(f.Motors) > 0 || len(f.RPM) > 0 {
				if slices.Equal(slices.Sorted(slices.Values(f.Motors)), slices.Sorted(slices.Values(f.RPM))) {
					b.WriteString("<p>Motor and eRPM indices match.</p>")
				} else {
					b.WriteString("<p>Motor and eRPM indices differ. Some channel pairs may be unavailable.</p>")
				}
			}
		}
		b.WriteString("</details>")
	}
	b.WriteString(`<p class="field-note">Header declarations alone cannot confirm usable samples. An end event does not guarantee playback.</p>`)
}

const viewerInstructions = `<section class="panel handover-step"><span class="eyebrow">Step 2</span><h2>Open in Betaflight</h2>
<p>Choose <strong>Blackbox Viewer</strong> in the Betaflight App. Use its file picker to open your downloaded .bbl.</p>
<a class="btn secondary" id="open-viewer" href="https://app.betaflight.com/" rel="noopener noreferrer" referrerpolicy="no-referrer" target="_blank">Open Betaflight App ↗</a>
<p class="field-note">Opens the app only. No file is sent. If the hotspot has no internet, use an installed viewer or reconnect after the download finishes.</p>
<details data-device="phone"><summary>iPhone or iPad</summary><p>Use Safari for the download. In the viewer’s file picker, browse to Downloads in Files. If the hotspot sign-in window blocks downloads, open LogFalcon in Safari.</p></details>
<details data-device="android"><summary>Android</summary><p>Download in your browser. In Blackbox Viewer choose the .bbl from Downloads in the system file picker.</p></details>
<details data-device="desktop"><summary>Mac, Windows or Linux</summary><p>Open Downloads and locate the .bbl. Choose it in Blackbox Viewer or use your installed Blackbox Explorer’s open-file command.</p></details>
<p class="field-note" id="remember-device" hidden>Only your choice of instructions is remembered in this browser.</p>
</section>`
