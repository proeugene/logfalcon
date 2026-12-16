package simulator

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/proeugene/logfalcon/internal/blackbox"
	collector "github.com/proeugene/logfalcon/internal/sync"
)

func TestPreviewBoundariesAndDownloads(t *testing.T) {
	s, err := newSimulation(time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	const host = "127.0.0.1:8327"
	const local = "http://" + host
	h, err := s.handler(host)
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body, authority, origin, header string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = authority
		r.Header.Set("Origin", origin)
		r.Header.Set("X-LogFalcon-Simulator", header)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, tc := range []struct {
		method, path, body, host, origin, header string
		code                                     int
	}{
		{"GET", "/sim", "", "attacker.invalid", "", "", 403},
		{"GET", "/status", "", host, "http://evil.invalid", "", 403},
		{"POST", "/sim/run", "copy", host, "", "run", 403},
		{"POST", "/sim/run", "copy", host, "http://evil.invalid", "run", 403},
		{"POST", "/sim/run", "copy", host, local, "", 403},
		{"POST", "/sim/run", "unknown", host, local, "run", 400},
		{"POST", "/sim/run", strings.Repeat("x", 33), host, local, "run", 400},
		{"POST", "/download-selected", "", host, local, "", 403},
		{"POST", "/recording/selected", "", host, local, "", 403},
		{"GET", "/diagnostics", "", host, "", "", 404},
		{"POST", "/settings", "", host, local, "", 405},
		{"POST", "/software", "", host, local, "", 405},
		{"POST", "/recording", "", host, local, "", 405},
		{"POST", "/library/favourite", "", host, local, "", 405},
		{"DELETE", "/sessions/test", "", host, local, "", 405},
		{"GET", "/settings", "", host, "", "", 404},
		{"GET", "/software/status", "", host, "", "", 404},
		{"GET", "/health", "", host, "", "", 404},
		{"GET", "/sim", "", host, "", "", 200},
		{"POST", "/sim/run", "copy", host, local, "run", 202},
		{"POST", "/sim/run", "empty", host, local, "run", 409},
	} {
		w := request(tc.method, tc.path, tc.body, tc.host, tc.origin, tc.header)
		if w.Code != tc.code {
			t.Errorf("%s %s code=%d want %d", tc.method, tc.path, w.Code, tc.code)
		}
	}
	s.done.Wait()
	get := func(path string) string {
		w := request("GET", path, "", host, "", "")
		if w.Code != 200 {
			t.Fatalf("GET %s code=%d", path, w.Code)
		}
		return w.Body.String()
	}
	saved := collector.GetStatus().SavedCopy
	if saved == nil || !strings.Contains(get("/sim/state"), `"state":"complete"`) || !strings.Contains(get("/status"), saved.SessionID) || !strings.Contains(get("/sessions/fragment?q=Demo"), saved.SessionID) {
		t.Fatal("missing completed recording")
	}
	library := get("/library")
	if !strings.Contains(library, "Flight library") || !strings.Contains(library, saved.SessionID) || strings.Contains(library, "action=\"/library/favourite\"") {
		t.Fatal("preview library missing its copy or exposing edits")
	}
	health := get("/recording/health?session=" + url.QueryEscape(saved.SessionID))
	if !strings.Contains(health, "Candidate 1 · ended") || !strings.Contains(health, "Observed span 1000 µs") {
		t.Fatal("simulated recording did not decode")
	}
	data := get("/download/" + saved.SessionID + "/raw_flash.bbl")
	if !bytes.Equal([]byte(data), newController("copy", 0).data) {
		t.Fatal("wrong download")
	}
	report, err := blackbox.Inspect(strings.NewReader(data))
	if err != nil || len(report.Recordings) != 1 || report.Recordings[0].Evidence != "end_marker_found" || report.Recordings[0].Sample == nil || *report.Recordings[0].Sample != (blackbox.Sample{Iteration: 2, TimeUS: 300}) {
		t.Fatalf("download inspection %v, err=%v", report, err)
	}
	dashboard := get("/")
	for _, page := range []string{dashboard, get("/recording?session=" + url.QueryEscape(saved.SessionID))} {
		for _, marker := range []string{"Synthetic recordings", `a[href="/settings"]`, `a[href="/software"]`, "[data-delete-session]", `form[action^="/recording"]`} {
			if !strings.Contains(page, marker) {
				t.Errorf("preview missing %q", marker)
			}
		}
	}
	token := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(dashboard)
	if len(token) != 2 || !strings.Contains(dashboard, "LogFalcon Simulator") {
		t.Fatal("expected isolated dashboard")
	}
	viewer := get("/recording/explorer?session=" + url.QueryEscape(saved.SessionID))
	form := url.Values{"csrf_token": {token[1]}, "session": {saved.SessionID}}
	for _, k := range []string{"dump", "pick"} {
		match := regexp.MustCompile(`name="` + k + `" value="([^"]+)"`).FindStringSubmatch(viewer)
		if len(match) != 2 {
			t.Fatalf("viewer missing %s", k)
		}
		form.Set(k, match[1])
	}
	if zip := request("POST", "/recording/selected", form.Encode(), host, local, ""); zip.Code != 200 || !strings.HasPrefix(zip.Body.String(), "PK") {
		t.Fatalf("selected recording ZIP code=%d", zip.Code)
	}
	body := url.Values{"csrf_token": {token[1]}, "session": {saved.SessionID}}.Encode()
	w := request("POST", "/download-selected", body, host, local, "")
	if w.Code != 200 || !strings.HasPrefix(w.Body.String(), "PK") {
		t.Fatalf("ZIP code=%d", w.Code)
	}
	if request("POST", "/sim/run", "viewer", host, local, "run").Code != 202 {
		t.Fatal("viewer scenario rejected")
	}
	s.done.Wait()
	copy := collector.GetStatus().SavedCopy
	if copy == nil {
		t.Fatal("viewer scenario did not save a copy")
	}
	viewer = get("/recording/explorer?session=" + url.QueryEscape(copy.SessionID))
	if !strings.Contains(viewer, "Estimated recording time remaining") || !strings.Contains(viewer, "Choose individual recordings (3)") {
		t.Fatal("expected three selectable recordings and a forecast")
	}
}

func TestLoopbackAndCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	r, w := io.Pipe()
	defer func() { _ = r.Close() }()
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, 0, "", w); _ = w.Close() }()
	var address, root string
	in := bufio.NewReader(r)
	if _, err := fmt.Fscanf(in, "LogFalcon simulator  %s\n", &address); err != nil {
		t.Fatal(err)
	}
	line, err := in.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	root = strings.TrimSpace(strings.TrimPrefix(line, "Temporary data  "))
	if !strings.HasPrefix(address, "http://127.0.0.1:") || !strings.HasSuffix(address, "/sim") {
		t.Fatal(address)
	}
	resp, err := http.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil || !bytes.Contains(data, []byte("Controller scenario")) {
		t.Fatalf("controls unavailable: %v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("temporary data remains: %v", err)
	}
}
