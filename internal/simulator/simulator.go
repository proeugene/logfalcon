package simulator

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/proeugene/logfalcon/internal/blackbox"
	"github.com/proeugene/logfalcon/internal/config"
	"github.com/proeugene/logfalcon/internal/diagnostics"
	"github.com/proeugene/logfalcon/internal/led"
	"github.com/proeugene/logfalcon/internal/storage"
	collector "github.com/proeugene/logfalcon/internal/sync"
	"go.bug.st/serial"
)

// The real collector has a process-wide status destination. Only one
// simulator may own it at a time, even with separate temporary roots.
var owner sync.Mutex

type simulation struct {
	root  string
	cfg   *config.Config
	delay time.Duration

	mu sync.Mutex
	runState
	done      sync.WaitGroup
	closing   bool
	reference *blackbox.Report // Owned by the single collection goroutine.
}

type runState struct {
	State      string              `json:"state"`
	Sequence   uint64              `json:"sequence"`
	Diagnosis  *diagnostics.Report `json:"diagnosis,omitempty"`
	Inspection *blackbox.Report    `json:"inspection,omitempty"`
	Scenario   string              `json:"scenario"`
	Running    bool                `json:"running"`
	BadReplies int                 `json:"bad_replies"`
}

func newSimulation(delay time.Duration) (*simulation, error) {
	if !owner.TryLock() {
		return nil, errors.New("simulator already running in this process")
	}
	root, err := os.MkdirTemp("", "logfalcon-sim-")
	if err != nil {
		owner.Unlock()
		return nil, err
	}
	cfg := config.Default()
	cfg.StatusPath = filepath.Join(root, "status.json")
	cfg.StoragePath = filepath.Join(root, "recordings")
	cfg.HotspotSSID = "LogFalcon Simulator"
	cfg.HotspotPassword = "unused-in-simulation"
	cfg.SetupCompleted = true
	cfg.EraseAfterSync = false
	cfg.StoragePressureCleanup = false
	cfg.LEDBackend = "none"
	cfg.SerialTimeout = 1
	s := &simulation{root: root, cfg: cfg, delay: delay, runState: runState{State: "idle"}}
	collector.ConfigureStatus(cfg.StatusPath)
	if err := os.Mkdir(cfg.StoragePath, 0700); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func (s *simulation) close() {
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	s.done.Wait()
	collector.ConfigureStatus("")
	_ = os.RemoveAll(s.root)
	owner.Unlock()
}

func (s *simulation) collect(id string) (collector.SyncResult, int) {
	peer := newController(id, s.delay)
	o := collector.Orchestrator{
		Config: s.cfg, LED: led.New("none", 0),
		OpenPort:        func(string, *serial.Mode) (serial.Port, error) { return peer, nil },
		ReadUpdateState: func(string) ([]byte, error) { return nil, os.ErrNotExist },
	}
	if id == "low-space" {
		o.FreeMB = func(string) (float64, error) { return 0, nil }
	}
	result := o.Run("simulated")
	return result, peer.injections
}

// Inspect the actual published file once, outside the polling path. An
// inspection failure cannot change the collector result or authorize an erase.
func (s *simulation) inspect(saved *collector.SavedCopy) *blackbox.Report {
	if saved == nil {
		return nil
	}
	f, err := storage.OpenSessionFile(s.cfg.StoragePath, saved.SessionID, storage.RawFlashFilename)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	report, err := blackbox.Inspect(f)
	if err != nil || report.Bytes != saved.Bytes {
		return nil
	}
	if s.reference != nil {
		report.Compare(*s.reference)
	}
	s.reference = &report
	return &report
}

func (s *simulation) start(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.Running || !validScenario(id) {
		return false
	}
	s.runState = runState{State: "running", Sequence: s.Sequence + 1, Scenario: id, Running: true}
	s.done.Add(1)
	go func() {
		defer s.done.Done()
		previous := collector.GetStatus().TransferID
		result, n := s.collect(id)
		status := collector.GetStatus()
		// A failure before BeginTransfer may leave a previous successful status
		// on disk. Never attach that file or its diagnosis to the new scenario.
		if status.TransferID == previous || (result == collector.ResultError && status.State != "error" && status.State != "interrupted") {
			status = collector.Status{State: "error", ReasonCode: "status_unavailable"}
		}
		diagnosis := diagnostics.AnalyzeStatus(status)
		var inspection *blackbox.Report
		if result == collector.ResultSuccess && status.State == "complete" {
			inspection = s.inspect(status.SavedCopy)
		}
		s.mu.Lock()
		s.State = status.State
		s.Inspection = inspection
		s.Diagnosis = &diagnosis
		s.Running = false
		s.BadReplies = n
		s.mu.Unlock()
	}()
	return true
}

// Once runs without browser pacing or a listening socket. A simulated failure
// still returns the collector's status so automation can inspect its reason.
func Once(id string) (collector.Status, error) {
	if !validScenario(id) {
		return collector.Status{}, errors.New("unknown scenario")
	}
	s, err := newSimulation(0)
	if err != nil {
		return collector.Status{}, err
	}
	defer s.close()
	result, _ := s.collect(id)
	status := collector.GetStatus()
	if result == collector.ResultError {
		return status, errors.New("collection failed")
	}
	return status, nil
}

// Scenarios lists the accepted command-line identifiers in menu order.
func Scenarios() []string {
	var ids []string
	for _, s := range scenarios {
		ids = append(ids, s.ID)
	}
	return ids
}
