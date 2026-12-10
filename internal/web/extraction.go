package web

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/proeugene/logfalcon/internal/jsoncheck"
	"github.com/proeugene/logfalcon/internal/msp"
	"github.com/proeugene/logfalcon/internal/recordinghealth"
	"github.com/proeugene/logfalcon/internal/storage"
)

func extractionURL(id string, c recordinghealth.Recording, dump string) string {
	return "/recording/extract?" + url.Values{
		"session": {id}, "offset": {strconv.Itoa(c.Offset)}, "sha256": {c.SHA256}, "dump": {dump},
	}.Encode()
}

func extractedName(id string, c recordinghealth.Recording) string {
	base := strings.TrimSuffix(bblDownloadName(id, nil), ".bbl")
	return fmt.Sprintf("%s_offset-%d.bbl", base, c.Offset)
}

// Ambiguous manifest fields cannot establish which bytes were saved.
func readExtractionManifest(root, id string) (*storage.Manifest, error) {
	f, err := storage.OpenSessionFile(root, id, storage.ManifestFilename)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	var m storage.Manifest
	if err != nil || len(raw) > limit || !jsoncheck.Unique(raw) || json.Unmarshal(raw, &m) != nil {
		return nil, errors.New("invalid recording manifest")
	}
	return &m, nil
}

// Both pages use the same integrity check. A clipped prefix cannot validate
// a saved digest or justify a forecast, but can show header declarations.
func inspectSavedCopy(m *storage.Manifest, data []byte) (recordinghealth.Report, bool, bool) {
	clipped := int64(len(data)) < m.File.Bytes
	report := recordinghealth.Inspect(data, clipped)
	eligible := extractionEligible(m, data, report)
	mismatch := !eligible && !clipped && m.File.SHA256 != "" && fmt.Sprintf("%x", sha256.Sum256(data)) != m.File.SHA256
	return report, eligible, mismatch
}

func checkedCapacity(m *storage.Manifest, report recordinghealth.Report, eligible bool) string {
	if !eligible {
		report.Limited = true
	}
	return capacityHTML(m, report)
}

// report must come from Inspect on this exact buffer. Inspect validates each
// frame through the end event and permits only 00/ff padding between candidates.
// Refuse even an ended candidate if a different part of the dump is uncertain.
func extractionEligible(m *storage.Manifest, data []byte, report recordinghealth.Report) bool {
	if m == nil || m.Version != 1 || m.FC.Variant != "BTFL" || m.FC.BlackboxDevice != msp.BlackboxDeviceFlash ||
		m.File.Name != storage.RawFlashFilename || m.File.Bytes != int64(len(data)) || len(data) > recordinghealth.InspectBytes ||
		report.Limited || report.Bytes != len(data) || len(report.Recordings) == 0 || report.Recordings[0].Offset != 0 {
		return false
	}
	for _, c := range report.Recordings {
		if c.State != "ended" || c.SHA256 == "" || c.Header.Fields == nil {
			return false
		}
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)) == m.File.SHA256
}

func (s *Server) handleExtract(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q) != 4 || len(q["session"]) != 1 || len(q["offset"]) != 1 ||
		len(q["sha256"]) != 1 || len(q["dump"]) != 1 {
		s.sendError(w, r, http.StatusBadRequest, "Invalid recording selection.")
		return
	}
	s.serveExtraction(w, r, q.Get("session"), q.Get("dump"), []string{q.Get("offset") + ":" + q.Get("sha256")}, false)
}

func (s *Server) handleExtractSelected(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if r.URL.RawQuery != "" || r.ParseForm() != nil {
		s.sendError(w, r, http.StatusBadRequest, "Invalid recording selection.")
		return
	}
	q := r.PostForm
	if len(q["csrf_token"]) != 1 || q.Get("csrf_token") != s.csrfToken {
		s.sendError(w, r, http.StatusForbidden, "This page expired. Reload before downloading.")
		return
	}
	if len(q) != 4 || len(q["session"]) != 1 || len(q["dump"]) != 1 || len(q["pick"]) == 0 {
		s.sendError(w, r, http.StatusBadRequest, "Select recordings from one saved dump.")
		return
	}
	s.serveExtraction(w, r, q.Get("session"), q.Get("dump"), q["pick"], true)
}

func (s *Server) serveExtraction(w http.ResponseWriter, r *http.Request, id, dump string, picks []string, archive bool) {
	w.Header().Set("Cache-Control", "no-store")
	if !validCaptureSession(id) {
		s.sendError(w, r, http.StatusNotFound, "Saved recording not found.")
		return
	}
	wanted := make(map[string]bool, len(picks))
	for _, pick := range picks {
		offset, digest, found := strings.Cut(pick, ":")
		n, err := strconv.Atoi(offset)
		if !found || err != nil || n < 0 || n >= recordinghealth.InspectBytes || strconv.Itoa(n) != offset ||
			len(digest) != 64 || wanted[pick] {
			s.sendError(w, r, http.StatusBadRequest, "Invalid or repeated recording selection.")
			return
		}
		wanted[pick] = true
	}
	// A slow download may retain one verified snapshot, but must not tie
	// up the decoder while the browser receives the bytes.
	select {
	case extractionDownload <- struct{}{}:
		defer func() { <-extractionDownload }()
	default:
		w.Header().Set("Retry-After", "5")
		s.sendError(w, r, http.StatusServiceUnavailable, "Another recording download is running. Try again shortly.")
		return
	}
	data, selected := s.prepareExtraction(w, r, id, dump, wanted)
	if len(selected) == 0 {
		return
	}
	// Only decoder-derived offsets and lengths index this verified snapshot.
	// Ignore Range so the attachment always contains complete recordings.
	if archive {
		writeExtractedZIP(w, id, data, selected)
		return
	}
	c := selected[0]
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, extractedName(id, c)))
	w.Header().Set("Content-Length", strconv.Itoa(c.Bytes))
	if r.Method != http.MethodHead {
		if _, err := io.Copy(newDownloadResponse(w), io.LimitReader(bytes.NewReader(data[c.Offset:]), int64(c.Bytes))); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
}

var extractionDownload = make(chan struct{}, 1)

func (s *Server) prepareExtraction(w http.ResponseWriter, r *http.Request, id, dump string, wanted map[string]bool) ([]byte, []recordinghealth.Recording) {
	select {
	case recordingScan <- struct{}{}:
		defer func() { <-recordingScan }()
	default:
		w.Header().Set("Retry-After", "5")
		s.sendError(w, r, http.StatusServiceUnavailable, "Another recording check is running. Try again shortly.")
		return nil, nil
	}
	m, err := readExtractionManifest(s.storagePath, id)
	if err != nil || m.File.Bytes > recordinghealth.InspectBytes || m.File.SHA256 != dump {
		s.sendError(w, r, http.StatusConflict, "Cannot confirm the selected dump against its saved manifest.")
		return nil, nil
	}
	data, ok := readHealthBytes(s.storagePath, id, m, 0, recordinghealth.InspectBytes)
	if r.Context().Err() != nil {
		return nil, nil
	}
	var selected []recordinghealth.Recording
	if ok {
		report := recordinghealth.Inspect(data, false)
		if extractionEligible(m, data, report) {
			for _, c := range report.Recordings {
				if wanted[strconv.Itoa(c.Offset)+":"+c.SHA256] {
					selected = append(selected, c)
				}
			}
		}
	}
	if len(selected) != len(wanted) {
		s.sendError(w, r, http.StatusConflict, "The selection could not be confirmed. Check the saved dump again.")
		return nil, nil
	}
	return data, selected
}

func writeExtractedZIP(w http.ResponseWriter, id string, data []byte, selected []recordinghealth.Recording) {
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="logfalcon-selected.zip"`)
	zw := zip.NewWriter(newDownloadResponse(w))
	for _, c := range selected {
		entry, err := zw.CreateHeader(&zip.FileHeader{Name: extractedName(id, c), Method: zip.Store})
		if err != nil {
			abortExport(err)
		}
		if _, err := entry.Write(data[c.Offset : c.Offset+c.Bytes]); err != nil {
			abortExport(err)
		}
	}
	if err := zw.Close(); err != nil {
		abortExport(err)
	}
}
