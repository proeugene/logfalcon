package update

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Exercise recovery from the worker's actual signed-package journal. Neither
// missing evidence nor a failed restart may clear it or start activation again.
func TestRecoveryRetriesMissingBackupAndFailedRestart(t *testing.T) {
	i := installerFixture(t)
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	const binary = "/opt/logfalcon/logfalcon"
	const helper = "/opt/logfalcon/updater"
	paths := []string{binary, helper, "/etc/logfalcon/logfalcon.toml", "/etc/logfalcon/hostapd.conf"}
	original := map[string][]byte{}
	for _, path := range paths {
		original[path] = read(i.dest(path))
	}
	stateFile := filepath.Join(i.StateDir, "status.json")
	var journal []byte
	var backup string
	i.Healthy = func(Manifest) error {
		state := ReadState(i.StateDir)
		n := slices.Index(state.Files, binary)
		if len(state.RecoverySHA256) != sha256.Size*2 {
			t.Fatal("new activation journal lacks a backup inventory digest")
		}
		if state.Phase != "restarting" || n < 0 || bytes.Equal(read(i.dest(binary)), original[binary]) || !bytes.Equal(read(i.dest(helper)), original[helper]) {
			t.Fatal("expected the staged application and the previous recovery worker")
		}
		backup = filepath.Join(i.StateDir, fmt.Sprintf("previous-%d", n))
		if err := os.Rename(backup, backup+".unavailable"); err != nil {
			t.Fatal(err)
		}
		journal = read(stateFile)
		return errors.New("new application failed health check")
	}
	if err := i.Run(); err == nil || backup == "" {
		t.Fatalf("expected blocked rollback: %v", err)
	}
	i.Healthy = func(Manifest) error { t.Fatal("activation retried during rollback"); return nil }
	restarts := 0
	i.Restart = func() error {
		restarts++
		if restarts == 1 {
			return errors.New("restart unavailable")
		}
		return nil
	}
	checkPending := func() {
		t.Helper()
		if !bytes.Equal(journal, read(stateFile)) {
			t.Fatal("recovery lost the original activation journal")
		}
		for _, path := range paths[1:] {
			if !bytes.Equal(read(i.dest(path)), original[path]) {
				t.Fatalf("modified %s during recovery", path)
			}
		}
	}
	checkPending()
	if err := i.Run(); err == nil || restarts != 0 {
		t.Fatalf("restarted without backup: %v, restarts=%d", err, restarts)
	}
	checkPending()
	if err := os.Rename(backup+".unavailable", backup); err != nil {
		t.Fatal(err)
	}
	if err := i.Run(); err == nil || restarts != 1 {
		t.Fatalf("restart failure hidden: %v, restarts=%d", err, restarts)
	}
	checkPending()
	if !bytes.Equal(read(i.dest(binary)), original[binary]) {
		t.Fatal("restart preceded restoration")
	}
	if err := i.Run(); err != nil || restarts != 2 || ReadState(i.StateDir).Phase != "rolled-back" {
		t.Fatalf("recovery retry failed: %v state=%+v", err, ReadState(i.StateDir))
	}
	for _, path := range paths {
		if !bytes.Equal(read(i.dest(path)), original[path]) {
			t.Fatalf("recovery changed %s", path)
		}
	}
	if err := i.Run(); err != nil || restarts != 2 {
		t.Fatalf("completed recovery repeated: %v restarts=%d", err, restarts)
	}
}

func TestWorkerRequiresApprovedArchive(t *testing.T) {
	i := installerFixture(t)
	// Both bare legacy requests and unrelated digests must fail closed.
	for _, request := range []string{"install\n", fmt.Sprintf("%064x", 1)} {
		if err := os.WriteFile(filepath.Join(i.Inbox, "request"), []byte(request), 0600); err != nil {
			t.Fatal(err)
		}
		if err := i.Run(); err == nil || ReadState(i.StateDir).Phase != "failed" {
			t.Fatalf("worker accepted request %q", request)
		}
		if data, err := os.ReadFile(i.dest("/opt/logfalcon/logfalcon")); err != nil || string(data) != "previous binary" {
			t.Fatal("modified application without exact approval", err)
		}
	}
}

func TestDuplicateUpdateStateBlocksActivation(t *testing.T) {
	i := installerFixture(t)
	raw := []byte(`{"Phase":"activating","phase":"success"}`)
	path := filepath.Join(i.StateDir, "status.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if state := ReadState(i.StateDir); state.Phase != "failed" {
		t.Fatal("accepted duplicate phase", state)
	}
	if err := i.Run(); err == nil {
		t.Fatal("worker ignored unreadable state")
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, raw) {
		t.Fatal("overwrote recovery evidence", err)
	}
}

// Reproduce both historical layouts, which stored indexed copies without a digest.
func legacyInventory(t *testing.T, i Installer, oldPolicyOnly bool) State {
	t.Helper()
	s := State{Phase: "activating", Files: []string{obsoletePolicyPath, "/opt/logfalcon/updater", KeyDir + "/one.pub", KeyDir + "/two.pub"}}
	for _, p := range Destinations {
		if oldPolicyOnly && p == canonicalPolicy {
			continue
		}
		s.Files = append(s.Files, p)
	}
	slices.Sort(s.Files)
	for n, p := range s.Files {
		backup := filepath.Join(i.StateDir, fmt.Sprintf("previous-%d", n))
		b, err := os.ReadFile(i.dest(p))
		if os.IsNotExist(err) {
			backup += ".absent"
		} else if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(backup, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestRecoveryPreflightsAllEvidence(t *testing.T) {
	for _, fault := range []string{"old-policy-only", "missing", "conflict", "unexpected-path", "duplicate", "omit-first", "omit-first-modern", "omit-key", "rename-key", "changed-backup", "stale-extra"} {
		t.Run(fault, func(t *testing.T) {
			i := installerFixture(t)
			s := legacyInventory(t, i, fault == "old-policy-only")
			const app = "/opt/logfalcon/logfalcon"
			binary := filepath.Join(i.StateDir, fmt.Sprintf("previous-%d", slices.Index(s.Files, app)))
			if err := os.WriteFile(i.dest(app), []byte("staged binary"), 0755); err != nil {
				t.Fatal(err)
			}
			if fault == "omit-first-modern" || fault == "rename-key" || fault == "changed-backup" || fault == "stale-extra" {
				h := sha256.New()
				for n, p := range s.Files {
					data, err := os.ReadFile(filepath.Join(i.StateDir, fmt.Sprintf("previous-%d", n)))
					if err != nil && !os.IsNotExist(err) {
						t.Fatal(err)
					}
					recordBackup(h, p, os.IsNotExist(err), data)
				}
				s.RecoverySHA256 = hex.EncodeToString(h.Sum(nil))
			}
			var err error
			switch fault {
			case "missing":
				err = os.Remove(binary)
			case "conflict":
				err = os.WriteFile(binary+".absent", nil, 0600)
			case "unexpected-path":
				s.Files[len(s.Files)-1] = "/var/lib/unrelated"
			case "duplicate":
				s.Files[1] = s.Files[0]
			case "omit-first", "omit-first-modern":
				s.Files = s.Files[1:]
			case "omit-key":
				s.Files = s.Files[:len(s.Files)-1]
			case "rename-key":
				s.Files[len(s.Files)-1] = KeyDir + "/zzz.pub"
			case "changed-backup":
				err = os.WriteFile(binary, []byte("different binary"), 0600)
			case "stale-extra":
				err = os.WriteFile(filepath.Join(i.StateDir, fmt.Sprintf("previous-%d", len(s.Files))), []byte("unused"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := i.save(s); err != nil {
				t.Fatal(err)
			}
			err = i.Run()
			if fault == "old-policy-only" || fault == "stale-extra" {
				if err != nil || ReadState(i.StateDir).Phase != "rolled-back" {
					t.Fatal("valid recovery blocked", err)
				}
				return
			}
			if err == nil || ReadState(i.StateDir).Phase != "activating" {
				t.Fatal("invalid recovery evidence cleared", err)
			}
			if data, err := os.ReadFile(i.dest(app)); err != nil || string(data) != "staged binary" {
				t.Fatal("partially restored invalid journal", err)
			}
		})
	}
}
