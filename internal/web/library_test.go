package web

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/proeugene/logfalcon/internal/storage"
)

func libraryRequest(t *testing.T, s *Server, query string, code int) string {
	t.Helper()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/library"+query, nil))
	if w.Code != code {
		t.Fatalf("GET %q got %d, want %d: %.250s", query, w.Code, code, w.Body.String())
	}
	return w.Body.String()
}

func TestLibrarySearchFleetAndDuplicates(t *testing.T) {
	s, root := newTestServer(t)
	for i := range 27 {
		dir := filepath.Join(root, "fc_BTFL_uid-12345678", fmt.Sprintf("copy-%02d", i))
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		digest := fmt.Sprintf("%064x", i)
		if i <= 1 || i == 26 {
			digest = strings.Repeat("a", 64)
		}
		m := fmt.Sprintf(`{"version":1,"created_utc":"2026-06-%02dT10:00:00Z","fc":{"variant":"BTFL","uid":"12345678000000000000000%d","firmware_version":"4.5.1"},"file":{"name":"raw_flash.bbl","bytes":3,"sha256":"%s"},"recordings":[{"craft_name":"Quad <test>","start_time":"0000-01-01T00:00:00Z"}]}`, i+1, i%2, digest)
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(m), 0600); err != nil {
			t.Fatal(err)
		}
		if i != 26 {
			if err := os.WriteFile(filepath.Join(dir, "raw_flash.bbl"), []byte("bbl"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		query    string
		want     int
		contains string
	}{
		{"", 25, "Fleet · 2"}, {"?page=2", 2, "Page 2 of 2"}, {"?status=duplicate", 2, "Matching dump"},
		{"?status=missing", 1, "File missing or size mismatch"}, {"?date=2026-06-01&status=duplicate", 1, "copy-00"},
		{"?quad=BTFL%2F123456780000000000000000", 14, "Quad &lt;test&gt;"}, {"?firmware=Betaflight+4.5.1&q=qUaD&page=2", 2, "Flight start unknown"},
		{"?q=absent", 0, "No copies match"}, {"?q=%22%3E%3Cscript%3E", 0, "No copies match"},
	} {
		body := libraryRequest(t, s, tc.query, 200)
		if strings.Count(body, `<article class="panel lib-copy"`) != tc.want || !strings.Contains(body, tc.contains) || strings.Contains(body, "<test>") || strings.Contains(body, "ZgotmplZ") {
			t.Errorf("query %q: got %d rows, contains %q = %t", tc.query, strings.Count(body, "<article"), tc.contains, strings.Contains(body, tc.contains))
		}
	}
	for _, query := range []string{"?page=-1", "?page=0", "?q=1&q=2", "?status=unsafe", "?date=2026-02-31", "?q=" + strings.Repeat("x", 513)} {
		libraryRequest(t, s, query, 400)
	}
}

func TestLibraryFavouriteAndNoOpSaves(t *testing.T) {
	s, root, id := annotationFixture(t)
	const path = "/library/favourite"
	v := url.Values{"session": {id}, "favourite": {"true"}, "filters": {"q=park&page=2"}}
	if w := annotationRequest(s, path, v); w.Code != 403 {
		t.Fatal("missing CSRF accepted")
	}
	v.Set("csrf_token", s.csrfToken)
	if w := annotationRequest(s, path, v); w.Code != 303 || !strings.HasPrefix(w.Header().Get("Location"), "/library?page=2&q=park#") {
		t.Fatalf("favourite: %d %q", w.Code, w.Header().Get("Location"))
	}
	v.Set("title", "Park <script>")
	v.Set("notes", "Unchanged")
	v.Set("outing", "  Practice & racing <demo>  ")
	v.Set("nickname", "Tiny")
	for _, route := range []string{"/recording", "/recording/controller"} {
		if w := annotationRequest(s, route, v); w.Code != 303 {
			t.Fatalf("%s: %d", route, w.Code)
		}
	}
	for route, file := range map[string]string{path: id + "/pilot-notes.json", "/recording": id + "/pilot-notes.json", "/recording/controller": filepath.Dir(id) + "/pilot-controller.json"} {
		before, err := os.Stat(filepath.Join(root, file))
		if err != nil {
			t.Fatal(err)
		}
		if w := annotationRequest(s, route, v); w.Code != 303 {
			t.Fatalf("%s: %d", route, w.Code)
		}
		after, err := os.Stat(filepath.Join(root, file))
		if err != nil || !os.SameFile(before, after) {
			t.Errorf("%s rewrote unchanged metadata", route)
		}
	}
	reopened := NewServer(root, s.config)
	body := libraryRequest(t, reopened, "?status=favourite&q=unchanged&outing="+url.QueryEscape("Practice & racing <demo>"), 200)
	if !strings.Contains(body, "Flying session · Practice &amp; racing &lt;demo&gt;") || strings.Contains(body, "<demo>") {
		t.Fatal("flying session not preserved or escaped")
	}
	if wrong := libraryRequest(t, reopened, "?outing=Elsewhere", 200); !strings.Contains(wrong, "No copies match") {
		t.Fatal("other session leaked into results")
	}
	v.Set("outing", strings.Repeat("x", 81))
	if w := annotationRequest(s, "/recording", v); w.Code != 400 {
		t.Fatal("oversized session accepted")
	}
	if !strings.Contains(body, "Park &lt;script&gt;") || !strings.Contains(body, `aria-pressed="true"`) {
		t.Fatal("favourite lost across edit or restart")
	}
	v.Set("favourite", "false")
	if w := annotationRequest(s, path, v); w.Code != 303 {
		t.Fatal(w.Code)
	}
	a, err := storage.ReadRecordingAnnotation(root, id)
	if err != nil || a.Favourite || a.Outing != "Practice & racing <demo>" || a.Notes != "Unchanged" || a.Title != "Park <script>" {
		t.Fatalf("annotation: %+v %v", a, err)
	}
	v.Set("favourite", "maybe")
	if w := annotationRequest(s, path, v); w.Code != 400 {
		t.Fatal("accepted bad value")
	}
	v.Set("session", "../outside")
	if w := annotationRequest(s, path, v); w.Code != 404 {
		t.Fatal("accepted invalid session")
	}
	if body := libraryRequest(t, NewPreviewServer(root, s.config, "", ""), "", 200); strings.Contains(body, path) {
		t.Fatal("mutation in preview")
	}
}

func TestLibraryTruncatedScanIsVisible(t *testing.T) {
	s, root, id := annotationFixture(t)
	if err := os.WriteFile(filepath.Join(root, id, storage.ManifestFilename), []byte(strings.Repeat(" ", 128<<10)+"{}"), 0600); err != nil {
		t.Fatal(err)
	}
	body := libraryRequest(t, s, "", 200)
	if !strings.Contains(body, "Partial library.") || strings.Contains(body, "No saved copies yet.") {
		t.Fatal("incomplete library presented as empty")
	}
}

func TestLibraryUnavailableAndUnknownClock(t *testing.T) {
	s, root, id := annotationFixture(t)
	dir := filepath.Join(root, filepath.Dir(id), "undated")
	if err := os.Rename(filepath.Join(root, id), dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pilot-notes.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "manifest.json"), []byte(`{"fc":{"uid":"secret"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir+"-link"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "raw_flash.bbl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "manifest.json"), filepath.Join(dir, "raw_flash.bbl")); err != nil {
		t.Fatal(err)
	}
	body := libraryRequest(t, s, "?status=unknown-time", 200)
	for _, want := range []string{"Collection time unknown", "Pilot annotations unavailable", "File missing", "Unknown firmware"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Contains(body, "secret") || strings.Contains(body, "Download .BBL") {
		t.Error("symlink followed")
	}
}

func TestLibraryDoesNotPromoteUntrustedOutcomes(t *testing.T) {
	s, root, id := annotationFixture(t)
	path := filepath.Join(root, id, "manifest.json")
	valid := `{"version":1,"fc":{"variant":"BTFL","uid":"123456780000000000000000"},"file":{"name":"raw_flash.bbl","bytes":3,"sha256":"` + strings.Repeat("a", 64) + `"},"erase_attempted":true,"erase_completed":true}`
	for _, bad := range []string{
		"null", `{"erase_completed":true}`,
		strings.Replace(valid, "12345678", "22222222", 1),
		strings.Replace(valid, "raw_flash.bbl", "other", 1),
		strings.Replace(valid, "aaaa", "zzzz", 1),
		strings.Replace(valid, "true", "false", 1),
		strings.Replace(valid, `"version":1`, `"version":2`, 1),
		strings.Replace(valid, `"version":1`, `"version":1,"controller_data_retained":true`, 1),
		strings.Replace(valid, `"version":1`, `"version":1,"erase_completed":false`, 1),
	} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		body := libraryRequest(t, s, "?status=erased", 200)
		if strings.Contains(body, "<article") {
			t.Fatalf("untrusted erase outcome: %s", bad)
		}
	}
	if err := os.WriteFile(path, []byte(valid), 0600); err != nil {
		t.Fatal(err)
	}
	if body := libraryRequest(t, s, "?status=erased", 200); !strings.Contains(body, `<span class="badge erased">FC erased</span>`) {
		t.Fatal("valid outcome lost")
	}
}
