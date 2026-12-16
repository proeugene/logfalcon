package web

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/proeugene/logfalcon/internal/storage"
)

func TestRecordingPages(t *testing.T) {
	s, root := newTestServer(t)
	add := func(id, data string) {
		dir := filepath.Join(root, id)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 51; i++ {
		add(fmt.Sprintf("fc_a/%03d", i), "{}")
	}
	add("fc_b/027", "{}")
	add("fc_a/049bad", "{")
	get := func(path string, n int) string {
		t.Helper()
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		body := w.Body.String()
		if w.Code != 200 || strings.Count(body, `class="session-card"`) != n {
			t.Fatalf("%s: HTTP %d, cards %d", path, w.Code, strings.Count(body, `class="session-card"`))
		}
		return body
	}
	const base = "/sessions/fragment"
	anchor := func(id string) string { return base64.RawURLEncoding.EncodeToString([]byte(id)) }
	first := get(base, 25)
	if !strings.Contains(first, "older="+anchor("fc_b/027")) || strings.Contains(first, "newer=") {
		t.Fatal("unexpected first page")
	}
	add("fc_b/051", "{}")
	if err := os.Remove(filepath.Join(root, "fc_b/027/manifest.json")); err != nil {
		t.Fatal(err)
	}
	second := get(base+"?older="+anchor("fc_b/027"), 25)
	if !strings.Contains(second, "newer="+anchor("fc_a/026")) || !strings.Contains(second, "older="+anchor("fc_a/002")) {
		t.Fatal("unstable page after insert and deletion")
	}
	get(base+"?older="+anchor("fc_a/002"), 2)
	get(base+"?newer="+anchor("fc_a/026"), 25)
	get(base+"?limit=100", 52)
	get(base+"?limit=99999999", 25)
	get(base+"?older="+anchor("fc_a/000"), 0)
}

func BenchmarkRecordingPage(b *testing.B) {
	for _, count := range []int{10, 1000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			root := b.TempDir()
			s := &Server{storagePath: root}
			for i := 1; i <= count; i++ {
				dir := filepath.Join(root, "BTFL_12345678", fmt.Sprintf("20261111_120000_%06d", i))
				if err := os.MkdirAll(dir, 0700); err != nil {
					b.Fatal(err)
				}
				raw := []byte(fmt.Sprintf("synthetic recording %d", i))
				manifest := storage.Manifest{Version: 1, CreatedUTC: "2026-11-11T14:00:00Z", ControllerDataRetained: true, FC: storage.ManifestFC{UID: "1234567890abcdef12345678", Variant: "BTFL", APIVersion: "1.48"}, File: storage.ManifestFile{Name: storage.RawFlashFilename, Bytes: int64(len(raw)), SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}}
				data, err := json.Marshal(manifest)
				if err != nil {
					b.Fatal(err)
				}
				for name, body := range map[string][]byte{storage.ManifestFilename: data, storage.RawFlashFilename: raw} {
					if err := os.WriteFile(filepath.Join(dir, name), body, 0600); err != nil {
						b.Fatal(err)
					}
				}
			}
			r := httptest.NewRequest("GET", "/sessions/fragment", nil)
			b.ReportAllocs()
			for b.Loop() {
				w := httptest.NewRecorder()
				s.handleSessionsFragment(w, r)
				if w.Code != 200 {
					b.Fatalf("status %d", w.Code)
				}
				b.ReportMetric(float64(w.Body.Len()), "HTML-bytes")
			}
		})
	}
}
