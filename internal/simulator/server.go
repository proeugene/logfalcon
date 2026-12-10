package simulator

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/proeugene/logfalcon/internal/web"
)

//go:embed controls.html
var controls string
var page = template.Must(template.New("controls").Parse(controls))

func (s *simulation) handler(host string) (http.Handler, error) {
	configPath := filepath.Join(s.root, "sim.toml")
	hotspotPath := filepath.Join(s.root, "sim.conf")
	if err := os.WriteFile(configPath, []byte("setup_completed = true\n"), 0600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(hotspotPath, []byte("ssid="+s.cfg.HotspotSSID+"\n"), 0600); err != nil {
		return nil, err
	}
	dashboard := web.NewPreviewServer(s.cfg.StoragePath, s.cfg, configPath, hotspotPath)
	if dashboard == nil {
		return nil, errors.New("cannot initialize dashboard")
	}
	dashboard.Version = "simulator"
	mux := http.NewServeMux()
	mux.Handle("GET /", dashboard)
	mux.Handle("POST /download-selected", dashboard)
	mux.Handle("POST /recording/selected", dashboard)
	mux.HandleFunc("GET /sim", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = page.Execute(w, scenarios)
	})
	mux.HandleFunc("GET /sim/state", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		state := s.runState
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(state)
	})
	mux.HandleFunc("POST /sim/run", func(w http.ResponseWriter, r *http.Request) {
		// Require a same-origin script. Cross-site HTML forms cannot set this header.
		if r.Header.Get("X-LogFalcon-Simulator") != "run" {
			http.Error(w, "Open the simulator controls.", http.StatusForbidden)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32))
		if err != nil || !validScenario(string(body)) {
			http.Error(w, "Unknown scenario.", http.StatusBadRequest)
			return
		}
		if !s.start(string(body)) {
			http.Error(w, "A simulation is already running.", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		origin := r.Header.Get("Origin")
		if r.Host != host || ((r.Method == http.MethodPost || origin != "") && origin != "http://"+host) {
			http.Error(w, "Use the local simulator URL.", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	}), nil
}

// Serve exposes only the IPv4 loopback listener. Port zero selects a free port.
func Serve(ctx context.Context, port int, initial string, out io.Writer) error {
	if initial != "" && !validScenario(initial) {
		return errors.New("unknown scenario")
	}
	if port < 0 || port > 65535 {
		return errors.New("port must be between 0 and 65535")
	}
	s, err := newSimulation(25 * time.Millisecond)
	if err != nil {
		return err
	}
	defer s.close()
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()
	host := ln.Addr().String()
	handler, err := s.handler(host)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: handler, ReadTimeout: 5 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	if initial != "" {
		s.start(initial)
	}
	if _, err := fmt.Fprintf(out, "LogFalcon simulator  http://%s/sim\nTemporary data  %s\n", host, s.root); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			return err
		}
		return nil
	}
}
