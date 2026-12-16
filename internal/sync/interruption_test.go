package sync

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/proeugene/logfalcon/internal/storage"
)

const interruptedExit = 86

// Exit inside the child without running deferred cleanup. These checkpoints
// follow real file syncs, directory operations and shared-status publication.
type exitAtCheckpoint string

func (at exitAtCheckpoint) Write(b []byte) (int, error) {
	var event struct{ Checkpoint string }
	if json.Unmarshal(b, &event) == nil && event.Checkpoint == string(at) {
		os.Exit(interruptedExit)
	}
	return len(b), nil
}

func TestInterruptedCollectorRestart(t *testing.T) {
	const size = 65537
	if at := os.Getenv("LOGFALCON_TEST_EXIT_AT"); at != "" {
		o, p := transferFixture(t, size, "")
		o.Config.StoragePath = os.Getenv("LOGFALCON_TEST_STORAGE")
		o.Config.StatusPath = os.Getenv("LOGFALCON_TEST_STATUS_FILE")
		o.Config.EraseAfterSync = true
		o.ReadUpdateState = func(string) ([]byte, error) { return nil, os.ErrNotExist }
		ConfigureStatus(o.Config.StatusPath)
		slog.SetDefault(slog.New(slog.NewJSONHandler(exitAtCheckpoint(at), nil)))
		p.onErase = func() {
			if at == "erase_dispatched" {
				os.Exit(interruptedExit)
			}
			t.Fatal("unexpected erase before interruption")
		}
		o.Run("simulated")
		t.Fatal("collector continued past interruption point")
	}

	for _, at := range []string{"copy_flushed", "copy_published", "erase_dispatched"} {
		t.Run(at, func(t *testing.T) {
			o, p := transferFixture(t, size, "")
			o.ReadUpdateState = func(string) ([]byte, error) { return nil, os.ErrNotExist }
			root := o.Config.StoragePath
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestInterruptedCollectorRestart$")
			cmd.Env = append(os.Environ(), "TMPDIR="+t.TempDir(), "LOGFALCON_TEST_EXIT_AT="+at,
				"LOGFALCON_TEST_STORAGE="+root, "LOGFALCON_TEST_STATUS_FILE="+o.Config.StatusPath)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != interruptedExit {
				t.Fatalf("unexpected child exit: %v %s", err, out)
			}
			previous := ReadStatus(o.Config.StatusPath)
			if previous.State != "interrupted" || previous.ReasonCode != "copy_interrupted" || previous.TransferID == "" {
				t.Fatalf("lost interruption: %+v", previous)
			}
			sessions, err := storage.ListSessions(root)
			if err != nil {
				t.Fatal(err)
			}
			var evidence string
			if at == "copy_flushed" {
				if previous.SavedCopy != nil || len(sessions) != 0 {
					t.Fatal("unpublished copy advertised as saved")
				}
				paths, err := filepath.Glob(filepath.Join(root, "*", "*", storage.RawFlashFilename+".partial"))
				if err != nil || len(paths) != 1 {
					t.Fatalf("missing partial: %v %v", paths, err)
				}
				evidence = paths[0]
			} else {
				saved := previous.SavedCopy
				if len(sessions) != 1 || sessions[0].BBLPath == nil || saved == nil || saved.SessionID != sessions[0].SessionID {
					t.Fatalf("lost saved copy: %+v", previous)
				}
				evidence = *sessions[0].BBLPath
				m := sessions[0].Manifest
				if m.File.Bytes != size || m.File.SHA256 != fmt.Sprintf("%x", sha256.Sum256(p.data)) {
					t.Fatal("lost manifest evidence")
				}
				if m.EraseAttempted != (at == "erase_dispatched") || saved.EraseAttempted != m.EraseAttempted ||
					m.EraseCompleted || saved.EraseCompleted || m.ControllerDataRetained || saved.ControllerDataRetained {
					t.Fatalf("unconfirmed outcome misreported: manifest=%+v status=%+v", m, saved)
				}
			}
			checkEvidence := func() {
				t.Helper()
				if data, err := os.ReadFile(evidence); err != nil || !bytes.Equal(data, p.data) {
					t.Fatalf("interrupted bytes changed: %v", err)
				}
			}
			checkEvidence()
			// Reconnect using the same runtime directory and fake controller.
			// The kernel must release both locks, and a retry starts a new session.
			if o.Run("simulated") != ResultSuccess || p.eraseCount != 0 {
				t.Fatalf("retry failed or erased: %+v", GetStatus())
			}
			next := GetStatus()
			if next.TransferID == previous.TransferID || next.State != "complete" || next.SavedCopy == nil || !next.SavedCopy.ControllerDataRetained ||
				next.SavedCopy.EraseAttempted || next.SavedCopy.EraseCompleted || previous.SavedCopy != nil && next.SavedCopy.SessionID == previous.SavedCopy.SessionID {
				t.Fatalf("retry reused stale evidence: %+v", next)
			}
			after, err := storage.ListSessions(root)
			if err != nil || len(after) != len(sessions)+1 {
				t.Fatalf("retry replaced an old session: %v %v", after, err)
			}
			checkEvidence()
		})
	}
}
