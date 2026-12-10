package sync

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStatusCrossProcess(t *testing.T) {
	if path := os.Getenv("LOGFALCON_TEST_STATUS"); path != "" {
		ConfigureStatus(path)
		if err := BeginTransfer("fake"); err != nil {
			t.Fatal(err)
		}
		SetStatus("complete", 100, "Copy saved. Erase disabled.")
		return
	}
	path := filepath.Join(t.TempDir(), "status.json")
	child := exec.Command(os.Args[0], "-test.run=^TestStatusCrossProcess$")
	child.Env = append(os.Environ(), "LOGFALCON_TEST_STATUS="+path)
	if out, err := child.CombinedOutput(); err != nil {
		t.Fatalf("child: %v %s", err, out)
	}
	s := ReadStatus(path)
	if s.State != "complete" || s.TransferID == "" || s.BootID == "" || s.UpdatedUTC.IsZero() {
		t.Fatalf("shared result not read: %+v", s)
	}
	// The writer has exited; a completed result must still remain visible.
}

func TestReadStatusRejectsDamagedCompletion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	ConfigureStatus(path)
	t.Cleanup(func() { ConfigureStatus("") })
	if err := BeginTransfer("fake"); err != nil {
		t.Fatal(err)
	}
	SetStatus("complete", 100, "Saved.")
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	missingIdentity, err := json.Marshal(Status{State: "complete", BootID: bootID()})
	if err != nil {
		t.Fatal(err)
	}
	for _, contents := range [][]byte{
		append(bytes.Clone(good), []byte("broken")...),
		append(bytes.Clone(good), bytes.Repeat([]byte(" "), 16384)...),
		missingIdentity,
		append([]byte(`{"STATE":"error",`), good[1:]...),
		append([]byte(`{"saved_copy":{"erase_attempted":null,"controller_data_retained":true},`), good[1:]...),
	} {
		if err := os.WriteFile(path, contents, 0644); err != nil {
			t.Fatal(err)
		}
		if got := ReadStatus(path); got.State != "unavailable" {
			t.Errorf("damaged completion returned %q", got.State)
		}
	}
}

func TestStatusNeverClaimsInterruptedCopyCompleted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	for _, tc := range []struct {
		status Status
		want   string
	}{
		{Status{State: "syncing", BootID: bootID(), PID: 0, UpdatedUTC: time.Now()}, "interrupted"},
		{Status{State: "complete", BootID: "another-boot"}, "waiting"},
	} {
		b, _ := json.Marshal(tc.status)
		if err := os.WriteFile(path, b, 0644); err != nil {
			t.Fatal(err)
		}
		if got := ReadStatus(path); got.State != tc.want {
			t.Fatal(got)
		}
	}
	if err := os.WriteFile(path, []byte("{"), 0644); err != nil {
		t.Fatal(err)
	}
	if ReadStatus(path).State != "unavailable" {
		t.Fatal("corrupt status appeared healthy")
	}
}

func TestNewTransferClearsSavedCopyAndFailure(t *testing.T) {
	ConfigureStatus(filepath.Join(t.TempDir(), "status.json"))
	t.Cleanup(func() { ConfigureStatus("") })
	if err := BeginTransfer("first"); err != nil {
		t.Fatal(err)
	}
	if err := setSavedCopy(SavedCopy{SessionID: "controller/session", Bytes: 123, EraseAttempted: true}); err != nil {
		t.Fatal(err)
	}
	setFailure("erase_unconfirmed", "Copy saved; erase unconfirmed.")
	if err := BeginTransfer("next"); err != nil {
		t.Fatal(err)
	}
	status := GetStatus()
	if status.SavedCopy != nil || status.ReasonCode != "" || status.BytesCopied != 0 || status.State != "identifying" {
		t.Fatalf("new transfer inherited old result: %+v", status)
	}
}

func TestStatusPublicationRejectsOversizedSavedCopy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	ConfigureStatus(path)
	t.Cleanup(func() { ConfigureStatus("") })
	if err := BeginTransfer("fake"); err != nil {
		t.Fatal(err)
	}
	if err := setSavedCopy(SavedCopy{ControllerUID: strings.Repeat("a", 16*1024)}); err == nil || StatusError() == nil {
		t.Fatal("oversized status was published without a latched error")
	}
	if status := ReadStatus(path); status.State != "identifying" || status.SavedCopy != nil {
		t.Fatalf("oversized status replaced the previous readable status: %+v", status)
	}
	setFailure("status_unavailable", "Transfer status could not be saved.")
	if status := ReadStatus(path); status.State != "error" || status.SavedCopy != nil || StatusError() == nil {
		t.Fatalf("failed update prevented a readable error status or cleared the latch: %+v", status)
	}
}

func TestRejectedStartInvalidatesOnlyPreviousSuccess(t *testing.T) {
	for _, state := range []string{"complete", "empty", "syncing"} {
		t.Run(state, func(t *testing.T) {
			o, p := transferFixture(t, 1, "")
			if err := BeginTransfer("first"); err != nil {
				t.Fatal(err)
			}
			SetStatus(state, 100, "prior connection")
			path := o.Config.StatusPath
			lock, err := acquireTransferLock(filepath.Dir(path))
			if err != nil {
				t.Fatal(err)
			}
			before := ReadStatus(path)
			result := o.Run("second")
			if err := lock.Close(); err != nil {
				t.Fatal(err)
			}
			if result != ResultError || p.apiRequests != 0 {
				t.Fatal("rejected connection reached controller")
			}
			got := ReadStatus(path)
			if state == "syncing" {
				if got.TransferID != before.TransferID || got.State != state {
					t.Fatalf("active copy lost: %+v", got)
				}
			} else if got.State != "error" || got.ReasonCode != "start_failed" || got.SavedCopy != nil {
				t.Fatalf("stale result: %+v", got)
			}
			if o.Run("third") != ResultSuccess || ReadStatus(path).State != "complete" {
				t.Fatal("fresh success hidden by earlier rejection")
			}
		})
	}
}

func TestDelayedConfigRejectionPreservesNewerResult(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	ConfigureStatus(path)
	defer ConfigureStatus("")
	if err := BeginTransfer("prior"); err != nil {
		t.Fatal(err)
	}
	SetStatus("complete", 100, "previous")
	reject := ConfigRejectionHandler(path)
	if reject == nil {
		t.Fatal("missing handler for previous result")
	}
	if err := BeginTransfer("concurrent"); err != nil {
		t.Fatal(err)
	}
	SetStatus("empty", 100, "recent")
	reject()
	if got := ReadStatus(path); got.State != "empty" || got.Message != "recent" {
		t.Fatalf("newer result was hidden: %+v", got)
	}
	recordRejectedStart(path)
	reject()
	if got := ReadStatus(path); got.ReasonCode != "start_failed" {
		t.Fatalf("newer rejection was lost: %+v", got)
	}
}
