package web

import (
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/proeugene/logfalcon/internal/config"
)

// Keep the fixture and benchmark identical when comparing appliance builds.
func BenchmarkHotspot(b *testing.B) {
	root := b.TempDir()
	cfg := config.Default()
	cfg.StatusPath = filepath.Join(root, "status.json")
	s := NewServer(root, cfg)
	for i := range 1000 {
		dir := filepath.Join(root, "fc_BTFL_uid-01234567", fmt.Sprintf("20261209_160000_%06d", i))
		if err := os.MkdirAll(dir, 0700); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"version":1,"fc":{"variant":"BTFL","uid":"0123456789abcdef01234567"},"file":{"name":"raw_flash.bbl","bytes":1234}}`), 0600); err != nil {
			b.Fatal(err)
		}
	}
	for _, path := range []string{"/status", "/sessions/fragment", "/health", "/library"} {
		b.Run(path, func(b *testing.B) {
			r := httptest.NewRequest("GET", "http://localhost"+path, nil)
			r.Header.Set("Accept-Encoding", "gzip")
			b.ReportAllocs()
			for b.Loop() {
				if path == "/health" {
					s.invalidateSessionsCache()
				}
				w := httptest.NewRecorder()
				s.ServeHTTP(w, r)
				if w.Code != 200 {
					b.Fatal(w.Code)
				}
				b.ReportMetric(float64(w.Body.Len()), "wire-bytes")
			}
		})
	}
	// Simulate repeated dashboard refreshes while another client checks health.
	// For the cold case, force the cache eviction formerly done by each fragment.
	for _, cold := range []bool{true, false} {
		b.Run(fmt.Sprintf("health-after-fragment/cold=%t", cold), func(b *testing.B) {
			fragment := httptest.NewRequest("GET", "http://localhost/sessions/fragment", nil)
			health := httptest.NewRequest("GET", "http://localhost/health", nil)
			fragment.Header.Set("Accept-Encoding", "gzip")
			health.Header.Set("Accept-Encoding", "gzip")
			b.ReportAllocs()
			for b.Loop() {
				page := httptest.NewRecorder()
				s.ServeHTTP(page, fragment)
				if cold {
					s.invalidateSessionsCache()
				}
				probe := httptest.NewRecorder()
				s.ServeHTTP(probe, health)
				if page.Code != 200 || probe.Code != 200 {
					b.Fatalf("fragment: %d, health: %d", page.Code, probe.Code)
				}
				b.ReportMetric(float64(page.Body.Len()+probe.Body.Len()), "wire-bytes")
			}
		})
	}
}
