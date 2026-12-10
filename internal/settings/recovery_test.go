package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestInvalidUndoPreservesSettingsUntilRepair(t *testing.T) {
	for _, tc := range []struct{ name, data string }{
		{"null", "null"},
		{"conflicting data", `{"Hostapd":{"Exists":true,"Data":"Yg==","data":""},"Config":{"Exists":true,"Data":"YQ=="},"Hash":{"Exists":false,"Data":null}}`},
		{"duplicate hash", `{"Hostapd":{"Exists":true,"Data":"Yg=="},"Config":{"Exists":true,"Data":"YQ=="},"Hash":{"Exists":true,"Data":"Zg=="},"Hash":{"Exists":false,"Data":null}}`},
		{"empty", "{}"},
		{"no hostapd", `{"Config":{"Exists":true,"Data":"YQ=="},"Hash":{"Exists":false,"Data":null}}`},
		{"missing config data", `{"Hostapd":{"Exists":true,"Data":"Yg=="},"Config":{"Exists":true},"Hash":{"Exists":false,"Data":null}}`},
		{"missing hash", `{"Hostapd":{"Exists":true,"Data":"Yg=="},"Config":{"Exists":true,"Data":"YQ=="}}`},
		{"missing hash flag", `{"Hostapd":{"Exists":true,"Data":"Yg=="},"Config":{"Exists":true,"Data":"YQ=="},"Hash":{"Data":null}}`},
		{"null hostapd data", `{"Hostapd":{"Exists":true,"Data":null},"Config":{"Exists":true,"Data":"YQ=="},"Hash":{"Exists":false,"Data":null}}`},
		{"absent config", `{"Hostapd":{"Exists":true,"Data":"Yg=="},"Config":{"Exists":false,"Data":null},"Hash":{"Exists":false,"Data":null}}`},
		{"conflicting hash", `{"Hostapd":{"Exists":true,"Data":"Yg=="},"Config":{"Exists":true,"Data":"YQ=="},"Hash":{"Exists":false,"Data":"Yw=="}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := fixture(t)
			undo, hash := m.path("settings-undo.json"), m.path("boot-applied.sha256")
			if err := os.WriteFile(hash, []byte("prior marker"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(undo, []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			original := map[string][]byte{}
			for _, path := range []string{m.Hostapd, m.Config, hash, undo} {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				original[path] = data
			}
			m.Restart = func() error { t.Fatal("restart attempted with invalid undo"); return nil }
			for _, op := range []func() error{m.Recover, func() error { return m.Apply(Values{SSID: "Blocked"}) }, func() error { return m.ApplyBoot(m.path("missing-boot.txt")) }} {
				if err := op(); err == nil {
					t.Fatal("invalid journal accepted")
				}
				for path, want := range original {
					got, err := os.ReadFile(path)
					if err != nil || !bytes.Equal(got, want) {
						t.Fatalf("changed %s during failed recovery: %v", path, err)
					}
				}
			}
			repaired, err := json.Marshal(journal{Hostapd: backup{Data: original[m.Hostapd], Exists: true}, Config: backup{Data: original[m.Config], Exists: true}})
			if err != nil {
				t.Fatal(err)
			}
			if err := AtomicWrite(undo, repaired); err != nil {
				t.Fatal(err)
			}
			restarts := 0
			m.Restart = func() error { restarts++; return nil }
			if err := m.Recover(); err != nil || restarts != 1 {
				t.Fatalf("repaired journal failed: %v restarts=%d", err, restarts)
			}
			for _, path := range []string{undo, hash} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("expected absent %s after retry: %v", path, err)
				}
			}
			if err := m.Apply(Values{SSID: "Allowed"}); err != nil || restarts != 2 {
				t.Fatalf("new change still blocked: %v", err)
			}
		})
	}
}

func TestRecoveryPreservesExistingEmptyFiles(t *testing.T) {
	m := fixture(t)
	empty := backup{Exists: true, Data: []byte{}}
	b, err := json.Marshal(journal{empty, empty, empty})
	if err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(m.path("settings-undo.json"), b); err != nil {
		t.Fatal(err)
	}
	if err := m.Recover(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{m.Hostapd, m.Config, m.path("boot-applied.sha256")} {
		if data, err := os.ReadFile(path); err != nil || len(data) != 0 {
			t.Fatalf("empty file not preserved: %s %v", path, err)
		}
	}
}

func TestNonRegularUndoJournalBlocksChanges(t *testing.T) {
	for _, kind := range []string{"absolute", "relative"} {
		t.Run(kind, func(t *testing.T) {
			m := fixture(t)
			path := m.path("settings-undo.json")
			target := m.path("missing-journal")
			if kind == "relative" {
				target = filepath.Base(target)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
			m.Restart = func() error { return nil }
			for _, run := range []func() error{
				m.Recover,
				func() error { return m.Apply(Values{SSID: "Blocked"}) },
				func() error { return m.ApplyBoot(m.path("missing-boot.txt")) },
			} {
				if err := run(); err == nil {
					t.Fatal("a dangling journal symlink was treated as no pending recovery")
				}
			}
			if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("invalid journal was overwritten: %v", err)
			}
		})
	}
}
