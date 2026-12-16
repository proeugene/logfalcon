package simulator

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/proeugene/logfalcon/internal/msp"
	"github.com/proeugene/logfalcon/internal/storage"
	collector "github.com/proeugene/logfalcon/internal/sync"
)

func TestCollectorScenarios(t *testing.T) {
	for _, tc := range []struct {
		id, state, reason string
		bad               int
	}{
		{"copy", "complete", "", 0},
		{"viewer", "complete", "", 0},
		{"retry", "complete", "", 1},
		{"append", "complete", "", 0},
		{"duplicate", "complete", "", 0},
		{"truncated", "complete", "", 0},
		{"low-space", "error", "storage_full", 0},
		{"empty", "empty", "", 0},
		{"inav", "error", "unsupported_controller", 0},
		{"busy", "error", "flash_busy", 0},
		{"sd-card", "error", "fc_sd_card", 0},
		{"disconnect", "error", "copy_failed", 0},
		{"wrong-address", "error", "copy_failed", 5},
	} {
		t.Run(tc.id, func(t *testing.T) {
			s, err := newSimulation(0)
			if err != nil {
				t.Fatal(err)
			}
			defer s.close()
			result, bad := s.collect(tc.id)
			status := collector.ReadStatus(s.cfg.StatusPath)
			if status.State != tc.state || status.ReasonCode != tc.reason || bad != tc.bad || (result == collector.ResultError) != (tc.state == "error") {
				t.Fatalf("result=%d bad=%d status=%+v", result, bad, status)
			}
			sessions, err := storage.ListSessions(s.cfg.StoragePath)
			if err != nil {
				t.Fatal(err)
			}
			if tc.state == "complete" {
				saved := status.SavedCopy
				if len(sessions) != 1 || saved == nil || saved.EraseAttempted || !saved.ControllerDataRetained {
					t.Fatalf("unexpected saved copy %+v", saved)
				}
				data, err := os.ReadFile(*sessions[0].BBLPath)
				if err != nil || !bytes.Equal(data, newController(tc.id, 0).data) {
					t.Fatalf("wrong saved bytes, err=%v", err)
				}
			} else if status.SavedCopy != nil || len(sessions) != 0 {
				t.Fatal("unexpected published recording")
			}
			if tc.reason == "copy_failed" {
				matches, err := filepath.Glob(filepath.Join(s.cfg.StoragePath, "*", "*", "*.partial"))
				if err != nil || len(matches) != 1 {
					t.Fatalf("partial files %v, err=%v", matches, err)
				}
				data, err := os.ReadFile(matches[0])
				if err != nil || !bytes.Equal(data, newController("copy", 0).data[:recordingSize/2]) {
					t.Fatalf("wrong retained prefix, err=%v", err)
				}
			}
		})
	}
}

func TestRepeatAndAppend(t *testing.T) {
	s, err := newSimulation(0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	for _, tc := range []struct{ id, comparison string }{
		{"copy", storage.CaptureUnavailable},
		{"copy", storage.CaptureIdentical},
		{"append", storage.CaptureAppended},
	} {
		if result, _ := s.collect(tc.id); result != collector.ResultSuccess {
			t.Fatal(collector.GetStatus())
		}
		check, err := storage.ReadCaptureCheck(s.cfg.StoragePath, collector.GetStatus().SavedCopy.SessionID)
		if err != nil || check.Comparison.Outcome != tc.comparison {
			t.Fatalf("%s check=%+v err=%v", tc.id, check, err)
		}
	}
}

func TestControllerRefusesEraseAndBadReads(t *testing.T) {
	c := newController("copy", 0)
	if _, err := c.Write(msp.EncodeV2(msp.MSPDataflashErase, nil)); err == nil {
		t.Fatal("accepted erase")
	}
	for _, payload := range [][]byte{nil, make([]byte, 6), {255, 255, 255, 255, 1, 0}} {
		if _, err := c.flashRead(payload); err == nil {
			t.Fatalf("accepted %x", payload)
		}
	}
}

func TestOnce(t *testing.T) {
	if status, err := Once("copy"); err != nil || status.State != "complete" {
		t.Fatalf("%+v %v", status, err)
	}
	if status, err := Once("disconnect"); err == nil || status.State != "error" {
		t.Fatalf("%+v %v", status, err)
	}
	if _, err := Once("unknown"); err == nil {
		t.Fatal("accepted unknown scenario")
	}
}
