package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/proeugene/logfalcon/internal/diagnostics"
	lfSync "github.com/proeugene/logfalcon/internal/sync"
)

func TestDashboardHostAllowsApplianceAddresses(t *testing.T) {
	for _, host := range []string{"log.falcon", "logfalcon", "LogFalcon.Local.", "192.168.4.1", "192.168.12.14:8081", "127.0.0.1:8080", "[::1]", "[fd00::10]:8080", "localhost:8080", "field-pi", "FIELD-PI.LOCAL:8888"} {
		if !allowDashboardHost(host, "field-pi") {
			t.Errorf("rejected dashboard host %q", host)
		}
	}
	if !allowDashboardHost("custom.lab.example:8888", "custom.lab.example") {
		t.Error("rejected the configured machine hostname")
	}
	for _, host := range []string{"", "other.example", "log.falcon.other.example", "other.logfalcon.local", "localhost:65536", "localhost:", "localhost:0", "localhost:+80", "localhost@other.example", "[localhost]:80", "::1"} {
		if allowDashboardHost(host, "field-pi") {
			t.Errorf("accepted dashboard host %q", host)
		}
	}
}

func TestDashboardHostAndFramePolicy(t *testing.T) {
	s, root := newTestServer(t)
	request := func(s *Server, method, target string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, target, nil)
		r.Header.Set("X-Forwarded-Host", "log.falcon")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}

	page := request(s, "GET", "http://log.falcon/")
	if page.Code != http.StatusOK || page.Header().Get("X-Frame-Options") != "DENY" ||
		page.Header().Get("Content-Security-Policy") != "frame-ancestors 'none'" {
		t.Fatal("dashboard page permits framing", page.Code, page.Header())
	}
	configPath := filepath.Join(t.TempDir(), "sim.toml")
	if err := os.WriteFile(configPath, []byte("setup_completed = true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	preview := NewPreviewServer(root, s.config, configPath, "")
	frame := request(preview, "GET", "http://127.0.0.1:8080/")
	if frame.Code != http.StatusOK || frame.Header().Get("X-Frame-Options") != "SAMEORIGIN" ||
		frame.Header().Get("Content-Security-Policy") != "frame-ancestors 'self'" {
		t.Fatal("simulator frame policy is incompatible with local controls", frame.Code, frame.Header())
	}
	for _, req := range [][2]string{
		{"GET", "/"}, {"GET", "/status"}, {"GET", "/health"}, {"GET", "/events"},
		{"GET", "/library"}, {"GET", "/settings"}, {"POST", "/software"}, {"POST", "/generate_204"},
	} {
		w := request(s, req[0], "http://other.example"+req[1])
		if w.Code != http.StatusMisdirectedRequest || strings.Contains(w.Body.String(), s.csrfToken) {
			t.Fatalf("%s %s exposed the dashboard to a different host: %d", req[0], req[1], w.Code)
		}
	}
	for path, probe := range captivePortalPaths {
		w := request(s, "GET", "http://captive.example"+path)
		if w.Code != probe.status || w.Body.String() != probe.body || w.Header().Get("Content-Type") != probe.ctype {
			t.Fatalf("probe %s changed: %d, %q, %q", path, w.Code, w.Body.String(), w.Header().Get("Content-Type"))
		}
	}
	head := request(s, "HEAD", "http://captive.example/generate_204")
	if head.Code != http.StatusNoContent || head.Body.Len() != 0 {
		t.Fatal("probe HEAD changed", head.Code, head.Body.Len())
	}
}

type firstEventRecorder struct {
	*httptest.ResponseRecorder
	flushed chan struct{}
}

func (w *firstEventRecorder) Flush() {
	w.ResponseRecorder.Flush()
	select {
	case w.flushed <- struct{}{}:
	default:
	}
}

func TestEventStreamsBoundedAndReleased(t *testing.T) {
	s, _ := newTestServer(t)
	open := func() (*firstEventRecorder, context.CancelFunc, <-chan struct{}) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		w := &firstEventRecorder{ResponseRecorder: httptest.NewRecorder(), flushed: make(chan struct{}, 1)}
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.ServeHTTP(w, httptest.NewRequest("GET", "http://log.falcon/events", nil).WithContext(ctx))
		}()
		t.Cleanup(func() {
			cancel()
			<-done
		})
		select {
		case <-w.flushed:
		case <-done:
			t.Fatalf("stream exited before flushing a status: %d", w.Code)
		case <-time.After(time.Second):
			t.Fatal("stream did not flush promptly")
		}
		return w, cancel, done
	}

	first, stopFirst, firstDone := open()
	for range sseMaxClients - 1 {
		open()
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", "http://log.falcon/events", nil).WithContext(ctx))
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Fatal("extra stream did not receive admission feedback", w.Code, w.Header())
	}
	head := httptest.NewRecorder()
	s.ServeHTTP(head, httptest.NewRequest("HEAD", "http://log.falcon/events", nil).WithContext(ctx))
	if head.Code != http.StatusOK || head.Body.Len() != 0 {
		t.Fatal("HEAD on events consumed a stream slot", head.Code, head.Body.Len())
	}
	stopFirst()
	<-firstDone
	if first.Header().Get("Content-Type") != "text/event-stream" ||
		!strings.HasPrefix(first.Body.String(), "data: {") || !strings.HasSuffix(first.Body.String(), "\n\n") {
		t.Fatal("first event was not sent immediately")
	}
	open()
}

func TestSessionFragmentPreservesCachesAndPublishedCopyRefreshesThem(t *testing.T) {
	s, storageRoot := newTestServer(t)
	request := func(path string) string {
		t.Helper()
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("GET", "http://log.falcon"+path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s returned %d: %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	request("/health")
	request("/sessions")
	listAt, countAt := s.sessionsCache.ts, s.sessionsCache.countedAt
	const sessionID = "fc_0123456789abcdef/20261209_220000"
	dir := filepath.Join(storageRoot, sessionID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"version":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	if fragment := request("/sessions/fragment"); !strings.Contains(fragment, sessionID) {
		t.Fatal("fragment did not show the current session", fragment)
	}
	if s.sessionsCache.ts != listAt || s.sessionsCache.countedAt != countAt {
		t.Fatal("fragment invalidated caches")
	}

	status := lfSync.Status{
		TransferID: "copy-1", BootID: diagnostics.BootID(), PID: os.Getpid(),
		State: "complete", UpdatedUTC: time.Now(),
		SavedCopy: &lfSync.SavedCopy{SessionID: sessionID, Bytes: 1234},
	}
	raw, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.config.StatusPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if health := request("/health"); !strings.Contains(health, `"session_count":1`) {
		t.Fatal("newly published copy not counted", health)
	}
	if sessions := request("/sessions"); !strings.Contains(sessions, sessionID) {
		t.Fatal("newly published copy not listed", sessions)
	}
	listAt, countAt = s.sessionsCache.ts, s.sessionsCache.countedAt
	request("/sessions/fragment")
	request("/health")
	request("/sessions")
	if s.sessionsCache.ts != listAt || s.sessionsCache.countedAt != countAt {
		t.Fatal("previously observed transfer invalidated caches again")
	}
}
