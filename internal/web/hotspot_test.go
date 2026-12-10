package web

import (
	"compress/gzip"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	lfSync "github.com/proeugene/logfalcon/internal/sync"
)

func TestIndependentCompressedResponses(t *testing.T) {
	s, _ := newTestServer(t)
	for i, tt := range []struct {
		encoding string
		gzip     bool
	}{
		{"br, gzip", true}, {"gzip;q=0", false}, {"gzip-old", false}, {"GZip; q=0.5", true},
		{"gzip;q=0.000", false}, {"gzip", true}, {"gzip;q=invalid", false}, {"*;q=.5", true},
		{"*, gzip;q=0", false}, {"*;q=0, gzip", true}, {"br, *;q=0", false},
	} {
		r := httptest.NewRequest("GET", "/status", nil)
		r.Header.Set("Accept-Encoding", tt.encoding)
		w := httptest.NewRecorder()
		body := strings.Repeat(fmt.Sprintf("response %d", i), 1000)
		s.sendBody(w, r, 200, "text/plain", []byte(body))
		if w.Header().Get("Vary") != "Accept-Encoding" {
			t.Fatal("missing vary")
		}
		compressed := w.Header().Get("Content-Encoding") == "gzip"
		if compressed != tt.gzip {
			t.Fatal(tt.encoding)
		}
		var reader io.Reader = w.Body
		if compressed {
			z, err := gzip.NewReader(reader)
			if err != nil {
				t.Fatal(err)
			}
			reader = z
			defer func() { _ = z.Close() }()
		}
		if got, err := io.ReadAll(reader); err != nil || string(got) != body {
			t.Fatal("response crossed requests", err)
		}
	}
}

func TestHealthCountsReadableCopiesWithoutFillingSessionCache(t *testing.T) {
	s, root := newTestServer(t)
	for i := range 70 {
		dir := filepath.Join(root, "fc_a", fmt.Sprint(i))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		manifest := "{}"
		if i == 10 {
			manifest = "{"
		}
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "fc_a"), filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", "/health", nil))
	if !strings.Contains(w.Body.String(), `"session_count":69`) || s.sessionsCache.data != nil {
		t.Fatal(w.Body.String())
	}
	if err := os.Remove(filepath.Join(root, "fc_a", "11", "manifest.json")); err != nil {
		t.Fatal(err)
	}
	s.invalidateSessionsCache()
	if n := s.sessionCount(lfSync.Status{}); n != 68 || n != len(s.getSessions(lfSync.Status{})) {
		t.Fatal(n)
	}
}

func TestLibraryActivityExcludesHotspotProbe(t *testing.T) {
	s, _ := newTestServer(t)
	for _, path := range []string{"/library", "/library/favourite", "/recording/health", "/library/test/success.html"} {
		s.lastActivity = time.Time{}
		method := "GET"
		if path == "/library/favourite" {
			method = "POST"
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		if s.lastActivity.IsZero() != (path == "/library/test/success.html") || s.activeRequests != 0 {
			t.Fatal(path)
		}
		if path == "/library/test/success.html" && !strings.Contains(w.Body.String(), "<TITLE>Success</TITLE>") {
			t.Fatal(w.Body.String())
		}
	}
}

type pausedGzipResponse struct {
	*httptest.ResponseRecorder
	writing chan struct{}
	release chan struct{}
}

func (w *pausedGzipResponse) Write(p []byte) (int, error) {
	close(w.writing)
	<-w.release
	return w.ResponseRecorder.Write(p)
}

func TestGzipEncoderReleasedBeforeNetworkWrite(t *testing.T) {
	s, _ := newTestServer(t)
	w := &pausedGzipResponse{
		ResponseRecorder: httptest.NewRecorder(),
		writing:          make(chan struct{}),
		release:          make(chan struct{}),
	}
	done := make(chan struct{})
	request := httptest.NewRequest("GET", "http://localhost/status", nil)
	request.Header.Set("Accept-Encoding", "gzip")
	go func() {
		defer close(done)
		s.sendBody(w, request, 200, "text/plain", []byte("paused response"))
	}()
	defer func() {
		close(w.release)
		<-done
	}()
	select {
	case <-w.writing:
	case <-time.After(time.Second):
		t.Fatal("first response did not reach the writer")
	}
	second := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		s.sendBody(rec, request, 200, "text/plain", []byte("independent response"))
		second <- rec
	}()
	select {
	case rec := <-second:
		if rec.Code != 200 || rec.Header().Get("Content-Encoding") != "gzip" {
			t.Fatal("second response did not send gzip", rec.Code, rec.Header())
		}
	case <-time.After(time.Second):
		t.Fatal("slow writer held the gzip encoder")
	}
}
