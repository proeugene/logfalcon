package simulator

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/proeugene/logfalcon/internal/diagnostics"
)

func TestScenarioReports(t *testing.T) {
	s, err := newSimulation(0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	h, err := s.handler("127.0.0.1:8765")
	if err != nil {
		t.Fatal(err)
	}
	run := func(id, code string, count int) runState {
		t.Helper()
		if !s.start(id) {
			t.Fatal("start", id)
		}
		s.done.Wait()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:8765/sim/state", nil))
		var state runState
		if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
			t.Fatal(err)
		}
		if state.Scenario != id || state.Running || state.Diagnosis == nil || state.Diagnosis.Code != code || state.Diagnosis.Action == "" {
			t.Fatalf("unexpected %s result: %s", id, w.Body)
		}
		if count == 0 && state.Inspection != nil || count > 0 && (state.Inspection == nil || len(state.Inspection.Recordings) != count) {
			t.Fatalf("unexpected inspection: %s", w.Body)
		}
		return state
	}
	first := run("copy", "complete", 1)
	if sample := first.Inspection.Recordings[0].Span; sample == nil || sample.Count != 2 || sample.ElapsedUS != 1000 {
		t.Fatalf("sample span: %+v", sample)
	}
	run("disconnect", "copy_failed", 0)
	run("low-space", "storage_full", 0)
	next := run("append", "complete", 2)
	if next.Inspection.ReferenceSHA256 != first.Inspection.SHA256 || next.Inspection.Recordings[0].MatchInReference != 1 || next.Inspection.Recordings[1].MatchInReference != 0 {
		t.Fatal("wrong comparison after failure")
	}
	repeated := run("duplicate", "complete", 2)
	if repeated.Inspection.Recordings[1].DuplicateOf != 1 {
		t.Fatal("duplicate not detected")
	}
	partial := run("truncated", "complete", 1)
	if c := partial.Inspection.Recordings[0]; c.Evidence != "missing_end" || c.ExtractSHA256 != "" {
		t.Fatalf("ambiguous recording: %+v", c)
	}
	if err := os.WriteFile(filepath.Join(s.root, "shutdown.pending"), []byte("scheduled"), 0600); err != nil {
		t.Fatal(err)
	}
	blocked := run("copy", "start_failed", 0)
	if blocked.State != "error" {
		t.Fatal("reused prior completed status")
	}
}

// Ensure the offline rules can read the collector's actual structured events,
// with the prefix shape and JSON envelope used by diagnostics exports.
func TestJournalAnalysisOfSimulatedRuns(t *testing.T) {
	var log bytes.Buffer
	old := slog.Default()
	defer slog.SetDefault(old)
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)).With("boot_id", "test-boot"))
	for _, pair := range [][2]string{{"copy", "complete"}, {"low-space", "storage_full"}, {"retry", "complete"}, {"disconnect", "copy_failed"}} {
		_, _ = Once(pair[0])
		var journal strings.Builder
		for line := range strings.Lines(log.String()) {
			journal.WriteString("[ 10.002] pi logfalcon[123]: " + line)
		}
		data, err := json.Marshal(diagnostics.Snapshot{BootID: "test-boot", Logs: map[string]string{"services_boot_0": journal.String()}})
		if err != nil {
			t.Fatal(err)
		}
		report, err := diagnostics.Analyze(bytes.NewReader(data))
		if err != nil || report.Code != pair[1] {
			t.Fatalf("%s: %+v, err=%v", pair[0], report, err)
		}
	}
}
