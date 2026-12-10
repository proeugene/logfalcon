package web

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/proeugene/logfalcon/internal/recordinghealth"
	"github.com/proeugene/logfalcon/internal/storage"
)

const extractHeader = recordinghealth.Product + "H Data version:2\nH I interval:1\nH P interval:1\n" +
	"H Field I name:loopIteration,time\nH Field I signed:0,0\nH Field I predictor:0,0\nH Field I encoding:1,1\n" +
	"H Field P predictor:6,2\nH Field P encoding:9,0\n"
const extractFirst = extractHeader + "I\x00\x01I\x01\x09" + recordinghealth.EndEvent
const extractSecond = extractHeader + "I\x01\x02" + recordinghealth.EndEvent
const extractUID = "123456780000000000000000"

func extractGet(s *Server, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", target, nil)
	r.Header.Set("Range", "bytes=1-2")
	s.ServeHTTP(w, r)
	return w
}

func requireNoExtraction(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code < 400 || w.Header().Get("Content-Disposition") != "" || strings.Contains(w.Body.String(), recordinghealth.Product) {
		t.Fatalf("unexpected response %d %v", w.Code, w.Header())
	}
}

func TestExtractExactBytesAndZIP(t *testing.T) {
	s, root, id := annotationFixture(t)
	raw := extractFirst + "\x00\xff" + extractSecond + extractFirst + extractSecond + "\xff"
	m := healthFixture(t, root, id, raw, extractUID)
	cs := recordinghealth.Inspect([]byte(raw), false).Recordings
	link := extractionURL(id, cs[1], m.File.SHA256)
	w := extractGet(s, link)
	if w.Code != 200 || w.Body.String() != extractSecond || w.Header().Get("Content-Length") != strconv.Itoa(len(extractSecond)) ||
		w.Header().Get("Content-Disposition") != `attachment; filename="`+extractedName(id, cs[1])+`"` {
		t.Fatalf("incorrect extracted bytes or headers %d %v", w.Code, w.Header())
	}
	w = httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("HEAD", link, nil))
	if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != strconv.Itoa(len(extractSecond)) {
		t.Fatal("HEAD returned bytes or incorrect length")
	}
	pick := func(i int) string { return fmt.Sprintf("%d:%s", cs[i].Offset, cs[i].SHA256) }
	form := url.Values{"session": {id}, "csrf_token": {s.csrfToken}, "dump": {m.File.SHA256}, "pick": {pick(2), pick(1), pick(0)}}
	w = annotationRequest(s, "/recording/selected", form)
	z, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil || w.Code != 200 || len(z.File) != 3 || z.File[0].Name == z.File[2].Name {
		t.Fatalf("invalid ZIP %d %v", w.Code, err)
	}
	for i, f := range z.File {
		if f.Name != extractedName(id, cs[i]) || f.Method != zip.Store || strings.ContainsAny(f.Name, "/\\") {
			t.Fatalf("unexpected name, order or method %v", f.Name)
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil || string(data) != raw[cs[i].Offset:cs[i].Offset+cs[i].Bytes] {
			t.Fatalf("ZIP entry differs %v", err)
		}
	}
	for _, picks := range [][]string{nil, {pick(0), pick(0)}, {pick(1), "0:" + cs[1].SHA256}, {pick(2), "1:" + cs[0].SHA256}, {strings.Repeat("a", 17<<10)}} {
		form["pick"] = picks
		requireNoExtraction(t, annotationRequest(s, "/recording/selected", form))
	}
	form["pick"] = []string{pick(0)}
	form.Set("csrf_token", "wrong")
	if w := annotationRequest(s, "/recording/selected", form); w.Code != 403 {
		t.Fatal("bad CSRF accepted", w.Code)
	}
	form.Set("csrf_token", s.csrfToken)
	form.Add("dump", m.File.SHA256)
	requireNoExtraction(t, annotationRequest(s, "/recording/selected", form))
	got, err := os.ReadFile(filepath.Join(root, id, storage.RawFlashFilename))
	if err != nil || string(got) != raw {
		t.Fatal("source file changed")
	}
}

func TestExtractRejectsUncertainDumps(t *testing.T) {
	s, root, id := annotationFixture(t)
	c := recordinghealth.Inspect([]byte(extractFirst), false).Recordings[0]
	for _, raw := range []string{
		"junk" + extractFirst, extractFirst + "junk", extractFirst + extractHeader + "I\x00",
		extractFirst + extractHeader + "G" + recordinghealth.EndEvent,
		extractFirst + extractHeader + "I\x00\x01I\x03\x02" + recordinghealth.EndEvent,
		extractFirst + recordinghealth.Product, strings.Repeat(extractFirst, 33),
		extractFirst + strings.Repeat("\xff", recordinghealth.InspectBytes),
	} {
		m := healthFixture(t, root, id, raw, extractUID)
		if strings.HasPrefix(raw, "junk") {
			c.Offset = 4
		} else {
			c.Offset = 0
		}
		requireNoExtraction(t, extractGet(s, extractionURL(id, c, m.File.SHA256)))
	}
}

func TestExtractRefusesStaleOrAmbiguousSelection(t *testing.T) {
	s, root, id := annotationFixture(t)
	raw := extractFirst + extractSecond
	m := healthFixture(t, root, id, raw, extractUID)
	c := recordinghealth.Inspect([]byte(raw), false).Recordings[0]
	link := extractionURL(id, c, m.File.SHA256)
	for _, target := range []string{
		link + "&offset=0", link + "&session=x", link + "&size=5", link + "&bad=%zz",
		strings.Replace(link, "offset=0", "offset=1", 1), strings.Replace(link, "offset=0", "offset=-1", 1),
		strings.Replace(link, c.SHA256, strings.Repeat("0", 64), 1), extractionURL("../bad", c, m.File.SHA256),
	} {
		requireNoExtraction(t, extractGet(s, target))
	}
	recordingScan <- struct{}{}
	w := extractGet(s, link)
	<-recordingScan
	if w.Code != 503 || w.Header().Get("Retry-After") == "" {
		t.Fatal("scan overlapped")
	}
	dir := filepath.Join(root, id)
	file := filepath.Join(dir, storage.RawFlashFilename)
	for _, changed := range []string{raw[:len(raw)-1], strings.Replace(raw, "I\x01\x02", "I\x01\x03", 1)} {
		if err := os.WriteFile(file, []byte(changed), 0600); err != nil {
			t.Fatal(err)
		}
		requireNoExtraction(t, extractGet(s, link))
	}
	// A new valid manifest and dump still invalidate an old link, even when
	// the first recording remains byte-identical at the same offset.
	healthFixture(t, root, id, extractFirst+extractFirst, extractUID)
	requireNoExtraction(t, extractGet(s, link))
	healthFixture(t, root, id, raw, extractUID)
	manifest := filepath.Join(dir, storage.ManifestFilename)
	b, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, append([]byte(`{"Version":2,`), b[1:]...), 0600); err != nil {
		t.Fatal(err)
	}
	requireNoExtraction(t, extractGet(s, link))
	healthFixture(t, root, id, raw, extractUID)
	for _, path := range []string{file, manifest} {
		if err := os.Rename(path, path+".old"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path+".old", path); err != nil {
			t.Fatal(err)
		}
		requireNoExtraction(t, extractGet(s, link))
		if err := os.Rename(path+".old", path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExtractRequiresSupportedManifest(t *testing.T) {
	s, root, id := annotationFixture(t)
	m := healthFixture(t, root, id, extractFirst, extractUID)
	link := extractionURL(id, recordinghealth.Inspect([]byte(extractFirst), false).Recordings[0], m.File.SHA256)
	path := filepath.Join(root, id, storage.ManifestFilename)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{
		{`"version":1`, `"version":2`},
		{`"variant":"BTFL"`, `"variant":"INAV"`},
		{`"blackbox_device":1`, `"blackbox_device":2`},
		{storage.RawFlashFilename, "../other.bbl"},
		{m.File.SHA256, ""},
		{"}", "}" + strings.Repeat(" ", 1<<20)},
	} {
		invalid := strings.Replace(string(raw), change[0], change[1], 1)
		if invalid == string(raw) {
			t.Fatalf("fixture did not contain %q", change[0])
		}
		if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		requireNoExtraction(t, extractGet(s, link))
	}
}

type checkingDownload struct {
	*httptest.ResponseRecorder
	check func()
}

func (w *checkingDownload) Write(p []byte) (int, error) {
	if check := w.check; check != nil {
		w.check = nil
		check()
	}
	return w.ResponseRecorder.Write(p)
}

func TestExtractionReleasesScannerBeforeStreaming(t *testing.T) {
	s, root, id := annotationFixture(t)
	m := healthFixture(t, root, id, extractFirst, extractUID)
	c := recordinghealth.Inspect([]byte(extractFirst), false).Recordings[0]
	link := extractionURL(id, c, m.File.SHA256)
	for _, archive := range []bool{false, true} {
		r := httptest.NewRequest("GET", link, nil)
		if archive {
			form := url.Values{"session": {id}, "csrf_token": {s.csrfToken}, "dump": {m.File.SHA256}, "pick": {"0:" + c.SHA256}}
			r = httptest.NewRequest("POST", "/recording/selected", strings.NewReader(form.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		w := &checkingDownload{httptest.NewRecorder(), func() {
			if got := extractGet(s, recordingHealthURL(id)); got.Code != 200 {
				t.Errorf("streaming blocked health check: %d", got.Code)
			}
			if got := extractGet(s, link); got.Code != 503 || got.Header().Get("Retry-After") == "" {
				t.Errorf("second snapshot should be busy: %d", got.Code)
			}
		}}
		s.ServeHTTP(w, r)
		if w.check != nil || w.Code != 200 || extractGet(s, link).Code != 200 {
			t.Fatal("download did not stream or release its slot")
		}
	}
}
