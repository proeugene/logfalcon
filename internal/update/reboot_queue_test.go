package update

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPendingRebootTakesPriorityOverQueuedRequest(t *testing.T) {
	dir := t.TempDir()
	boot := "first"
	healthy := false
	i := Installer{
		Root: dir, Inbox: dir, StateDir: dir, RuntimeDir: dir,
		BootID: func() string { return boot },
		Healthy: func(Manifest) error {
			if !healthy {
				return errors.New("still starting")
			}
			return nil
		},
	}
	initial := State{Phase: "success", Version: "v1.0.0", Commit: "known", ActivatedBootID: boot, RebootRequired: true}
	if err := i.save(initial); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		boot                      string
		healthy, wantErr, pending bool
	}{
		{"first", true, false, true}, {"", true, false, true}, {"second", false, true, true}, {"second", true, false, false},
	} {
		boot, healthy = tc.boot, tc.healthy
		request := filepath.Join(dir, "request")
		if err := os.WriteFile(request, []byte("old request"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := i.Run(); (err != nil) != tc.wantErr {
			t.Fatalf("boot %q: %v", boot, err)
		}
		if _, err := os.Lstat(request); !os.IsNotExist(err) {
			t.Fatal("stale queue entry remains")
		}
		s := ReadState(dir)
		if s.Phase != "success" || s.Version != initial.Version || s.Commit != initial.Commit || s.RebootRequired != tc.pending {
			t.Fatalf("boot %q lost update state: %+v", boot, s)
		}
	}
}

func TestUnknownActivationBootCannotStrandReminder(t *testing.T) {
	i := installerFixture(t)
	i.BootID = func() string { return "" }
	if err := i.Run(); err == nil {
		t.Fatal("activated without boot identity")
	}
	b, err := os.ReadFile(i.dest("/opt/logfalcon/logfalcon"))
	if err != nil || string(b) != "previous binary" || ReadState(i.StateDir).Phase != "failed" {
		t.Fatalf("unknown boot changed installation: %v", err)
	}
}
