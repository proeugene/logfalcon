package web

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/proeugene/logfalcon/internal/msp"
	"github.com/proeugene/logfalcon/internal/recordinghealth"
	"github.com/proeugene/logfalcon/internal/storage"
)

func healthFixture(t *testing.T, root, id, raw, uid string) storage.Manifest {
	t.Helper()
	m := storage.Manifest{Version: 1, ControllerDataRetained: true, FC: storage.ManifestFC{Variant: "BTFL", UID: uid, BlackboxDevice: msp.BlackboxDeviceFlash}, File: storage.ManifestFile{Name: storage.RawFlashFilename, Bytes: int64(len(raw)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))}, Recordings: []storage.RecordingHeader{{Offset: 0}}}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for file, b := range map[string][]byte{storage.ManifestFilename: data, storage.RawFlashFilename: []byte(raw)} {
		if err := os.WriteFile(filepath.Join(dir, file), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func healthGet(s *Server, id string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", recordingHealthURL(id), nil))
	return w
}

func TestRecordingHealthReference(t *testing.T) {
	s, root, id := annotationFixture(t)
	ref := filepath.Dir(id) + "/prior"
	const uid = "123456780000000000000000"
	raw := recordinghealth.Product + "H Data version:3\nH Firmware revision:<script>untrusted</script>\nH looptime:125\nH Field I name:loopIteration,time,gyroADC[0],gyroUnfilt[1],motor[0],eRPM[0]\n"
	before := strings.Replace(raw, "125", "250", 1)
	healthFixture(t, root, ref, before, uid)
	m := healthFixture(t, root, id, raw, uid)
	check := storage.CaptureCheck{SessionID: id, Bytes: m.File.Bytes, SHA256: m.File.SHA256, Recordings: m.Recordings, Comparison: storage.CaptureComparison{Outcome: storage.CaptureChanged, ReferenceSessionID: ref, ReferenceBytes: int64(len(before))}}
	if err := storage.WriteCaptureCheck(root, check); err != nil {
		t.Fatal(err)
	}
	w := healthGet(s, id)
	body := w.Body.String()
	if w.Code != 200 || strings.Contains(body, "<script>untrusted") {
		t.Fatalf("status %d or unsafe header", w.Code)
	}
	for _, want := range []string{"Advisory only", "Candidate 1 · unsupported", "Observed span unknown", "Filtered gyro on X", "Unfiltered gyro on Y", "motor indices [0]", "eRPM indices [0]", "1 of 3 compared values changed", "file currently at", "replacement file may differ", "(reference 250)", "&lt;script&gt;untrusted", "Download original .bbl"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	d := httptest.NewRecorder()
	s.ServeHTTP(d, httptest.NewRequest("GET", "/download/"+id+"/"+storage.RawFlashFilename, nil))
	if d.Code != 200 || d.Body.String() != raw {
		t.Fatal("original changed")
	}
	healthFixture(t, root, ref, before, "123456780000000000000001")
	if body = healthGet(s, id).Body.String(); !strings.Contains(body, "Reference comparison unavailable") || strings.Contains(body, "(reference 250)") {
		t.Fatal("compared different full controller identities")
	}
}

func TestRecordingHealthBoundaries(t *testing.T) {
	s, root, id := annotationFixture(t)
	healthFixture(t, root, id, "no marker", "")
	if w := healthGet(s, id); w.Code != 200 || !strings.Contains(w.Body.String(), "No exact recording header") {
		t.Fatalf("unexpected unknown response %d", w.Code)
	}
	if w := healthGet(s, "../escape"); w.Code != 404 {
		t.Fatal(w.Code)
	}
	recordingScan <- struct{}{}
	busy := healthGet(s, id)
	<-recordingScan
	if busy.Code != 503 || busy.Header().Get("Retry-After") == "" {
		t.Fatal("parallel scan accepted")
	}
	file := filepath.Join(root, id, storage.RawFlashFilename)
	if err := os.Truncate(file, 1); err != nil {
		t.Fatal(err)
	}
	if w := healthGet(s, id); w.Code != 409 {
		t.Fatal(w.Code)
	}
	if err := os.WriteFile(file, []byte("no marker"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(file, file+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file+".old", file); err != nil {
		t.Fatal(err)
	}
	if w := healthGet(s, id); w.Code != 409 {
		t.Fatal(w.Code)
	}
}

func TestRecordingHealthDecodedPrefix(t *testing.T) {
	s, root, id := annotationFixture(t)
	const header = recordinghealth.Product + "H Data version:2\nH I interval:1\nH P interval:1\n" +
		"H Field I name:loopIteration,time\nH Field I signed:0,0\nH Field I predictor:0,0\nH Field I encoding:1,1\n" +
		"H Field P predictor:6,2\nH Field P encoding:9,0\n"
	const body = header + "I\x00\x01I\x01\x09"
	healthFixture(t, root, id, body+recordinghealth.EndEvent+body+"I\x03\x0a"+body+"I\x02", "")
	w := healthGet(s, id)
	for _, want := range []string{"Candidate 1 · ended", "Observed span 8 µs", "Longest observed interval 8 µs", "Candidate 2 · malformed", "Expected iteration 2 after 1, observed 3", "Candidate 3 · interrupted", "No motor fields.", "No eRPM fields."} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("missing %q in response, status %d", want, w.Code)
		}
	}
}

func TestRecordingHealthReferenceIdentity(t *testing.T) {
	s, root, id := annotationFixture(t)
	ref := filepath.Dir(id) + "/prior"
	const uid = "123456780000000000000000"
	const raw = recordinghealth.Product + "H Data version:2\nH looptime:125\n"
	m := healthFixture(t, root, id, raw, uid)
	prior := healthFixture(t, root, ref, raw, uid)
	check := storage.CaptureCheck{SessionID: id, Bytes: m.File.Bytes, SHA256: m.File.SHA256, Recordings: m.Recordings, Comparison: storage.CaptureComparison{Outcome: storage.CaptureIdentical, ReferenceSessionID: ref, ReferenceBytes: m.File.Bytes}}
	if err := storage.WriteCaptureCheck(root, check); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.healthReference(id, &m); got != ref {
		t.Fatal("missing identical reference")
	}
	for name, change := range map[string]func(*storage.Manifest){
		"not retained":          func(p *storage.Manifest) { p.ControllerDataRetained = false },
		"attempted":             func(p *storage.Manifest) { p.EraseAttempted = true },
		"completed":             func(p *storage.Manifest) { p.EraseCompleted = true },
		"same size replacement": func(p *storage.Manifest) { p.File.SHA256 = strings.Repeat("a", 64) },
		"unknown device":        func(p *storage.Manifest) { p.FC.BlackboxDevice = 0 },
	} {
		changed := prior
		change(&changed)
		data, err := json.Marshal(changed)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ref, storage.ManifestFilename), data, 0600); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.healthReference(id, &m); got != "" {
			t.Errorf("accepted %s", name)
		}
	}
	check.Comparison.Outcome = storage.CaptureChanged
	check.Comparison.ReferenceSHA256 = prior.File.SHA256
	if err := storage.WriteCaptureCheck(root, check); err != nil {
		t.Fatal(err)
	}
	prior.File.SHA256 = strings.Repeat("b", 64)
	if data, err := json.Marshal(prior); err != nil || os.WriteFile(filepath.Join(root, ref, storage.ManifestFilename), data, 0600) != nil {
		t.Fatal("failed to prepare replacement")
	}
	if got, _ := s.healthReference(id, &m); got != "" {
		t.Fatal("accepted replaced reference manifest")
	}
	check.Comparison.ReferenceSHA256 = ""
	if err := storage.WriteCaptureCheck(root, check); err != nil {
		t.Fatal(err)
	}
	prior.File.SHA256 = strings.Repeat("g", 64)
	data, err := json.Marshal(prior)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ref, storage.ManifestFilename), data, 0600); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.healthReference(id, &m); got != "" {
		t.Fatal("accepted invalid digest for changed reference")
	}
	for _, uid := range []string{"", strings.Repeat("0", 24), strings.Repeat("f", 24), "12345678zzzzzzzzzzzzzzzz"} {
		healthFixture(t, root, ref, raw, uid)
		m.FC.UID = uid
		if got, _ := s.healthReference(id, &m); got != "" {
			t.Fatalf("accepted unknown UID %q", uid)
		}
	}
}
