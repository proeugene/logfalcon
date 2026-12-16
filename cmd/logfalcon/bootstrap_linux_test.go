//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func bootstrapFixture(t *testing.T, legacy bool) bootstrapPaths {
	t.Helper()
	root := t.TempDir()
	paths := bootstrapPaths{
		application: root + "/config/logfalcon.toml", legacyHostapd: root + "/hostapd/hostapd.conf",
		runtime: root + "/runtime", state: root + "/update/state", inbox: root + "/update/inbox",
		install: root + "/opt/logfalcon", owner: os.Geteuid(), group: os.Getegid(), installerGroup: os.Getegid(),
	}
	for _, dir := range []string{filepath.Dir(paths.application), filepath.Dir(paths.legacyHostapd), paths.runtime, paths.state, paths.inbox, paths.install} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	writeBootstrapFixture(t, paths.application, `hotspot_ssid = "Pilot"
hotspot_password = "privatepassword"
debug_logging = false
web_port = 8080
erase_after_sync = false
storage_pressure_cleanup = false
flash_read_compression = false
storage_path = "/mnt/logfalcon-logs"
`)
	host := filepath.Join(filepath.Dir(paths.application), "hostapd.conf")
	if legacy {
		host = paths.legacyHostapd
	}
	writeBootstrapFixture(t, host, "ssid=Pilot\nwpa_passphrase=privatepassword\ncountry_code=DE\n")
	return paths
}

func writeBootstrapFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestBootstrapRejectsUnsafePreflightBeforeInstaller(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		prepare    func(*testing.T, bootstrapPaths)
	}{
		{"validating", "recovery pending", func(t *testing.T, p bootstrapPaths) {
			writeBootstrapFixture(t, p.state+"/status.json", `{"Phase":"validating"}`)
		}},
		{"activating", "recovery pending", func(t *testing.T, p bootstrapPaths) {
			writeBootstrapFixture(t, p.state+"/status.json", `{"Phase":"activating"}`)
		}},
		{"restarting", "recovery pending", func(t *testing.T, p bootstrapPaths) {
			writeBootstrapFixture(t, p.state+"/status.json", `{"Phase":"restarting"}`)
		}},
		{"awaiting reboot", "reboot confirmation pending", func(t *testing.T, p bootstrapPaths) {
			writeBootstrapFixture(t, p.state+"/status.json", `{"Phase":"success","RebootRequired":true}`)
		}},
		{"malformed", "state unreadable", func(t *testing.T, p bootstrapPaths) {
			writeBootstrapFixture(t, p.state+"/status.json", `{"Phase":`)
		}},
		{"duplicate fields", "state unreadable", func(t *testing.T, p bootstrapPaths) {
			writeBootstrapFixture(t, p.state+"/status.json", `{"Phase":"activating","phase":"idle"}`)
		}},
		{"dangling state", "state unreadable", func(t *testing.T, p bootstrapPaths) {
			if err := os.Symlink("missing", p.state+"/status.json"); err != nil {
				t.Fatal(err)
			}
		}},
		{"queued", "update queued", func(t *testing.T, p bootstrapPaths) {
			writeBootstrapFixture(t, p.inbox+"/request", "install\n")
		}},
		{"dangling queue", "update queued", func(t *testing.T, p bootstrapPaths) {
			if err := os.Symlink("missing", p.inbox+"/request"); err != nil {
				t.Fatal(err)
			}
		}},
		{"shutdown reserved", "shutdown pending", func(t *testing.T, p bootstrapPaths) {
			writeBootstrapFixture(t, p.runtime+"/shutdown.pending", "scheduled\n")
		}},
		{"linked transfer lock", "transfer lock unavailable", func(t *testing.T, p bootstrapPaths) {
			if err := os.Symlink(p.application, p.runtime+"/transfer.lock"); err != nil {
				t.Fatal(err)
			}
		}},
		{"hard-linked transfer lock", "transfer lock unavailable", func(t *testing.T, p bootstrapPaths) {
			if err := os.Link(p.application, p.runtime+"/transfer.lock"); err != nil {
				t.Fatal(err)
			}
		}},
		{"linked config", "configuration rejected", func(t *testing.T, p bootstrapPaths) {
			if err := os.Remove(p.application); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(p.legacyHostapd, p.application); err != nil {
				t.Fatal(err)
			}
		}},
		{"settings recovery", "settings recovery pending", func(t *testing.T, p bootstrapPaths) {
			writeBootstrapFixture(t, filepath.Dir(p.application)+"/settings-undo.json", "retained undo evidence")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := bootstrapFixture(t, true)
			before, err := os.ReadFile(p.application)
			if err != nil {
				t.Fatal(err)
			}
			tc.prepare(t, p)
			marker := filepath.Join(filepath.Dir(p.runtime), "installer-ran")
			err = p.run(exec.Command("touch", marker))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("bootstrap error = %v, want %q", err, tc.want)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatal("installer ran after rejected preflight", err)
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(p.application), "hostapd.conf")); !os.IsNotExist(err) {
				t.Fatal("legacy configuration migrated after rejected preflight", err)
			}
			if tc.name == "linked transfer lock" || tc.name == "hard-linked transfer lock" {
				after, err := os.ReadFile(p.application)
				info, statErr := os.Stat(p.application)
				if err != nil || statErr != nil || string(after) != string(before) || info.Mode().Perm() != 0600 {
					t.Fatalf("external file changed through transfer lock: %v, %v", err, statErr)
				}
			}
		})
	}
}

func TestBootstrapHoldsLocksThroughInstallerAndPreservesLegacyConfig(t *testing.T) {
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock command unavailable")
	}
	p := bootstrapFixture(t, true)
	before, err := os.ReadFile(p.application)
	if err != nil {
		t.Fatal(err)
	}
	host, err := os.ReadFile(p.legacyHostapd)
	if err != nil {
		t.Fatal(err)
	}
	transferPath, uploadPath := p.runtime+"/transfer.lock", p.inbox+"/upload.lock"
	writeBootstrapFixture(t, transferPath, "existing inode contents")
	held, err := os.Open(transferPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if err := p.run(exec.Command("true")); err == nil || !strings.Contains(err.Error(), "transfer lock unavailable") {
		t.Fatalf("bootstrap ignored transfer lock contention: %v", err)
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", "-c", `if flock -n "$1" true || flock -n "$2" true; then exit 72; fi`, "--", transferPath, uploadPath)
	if err := p.run(cmd); err != nil {
		t.Fatalf("installer could claim either lock: %v", err)
	}
	for path, want := range map[string]string{
		p.application: string(before), p.legacyHostapd: string(host),
		filepath.Dir(p.application) + "/hostapd.conf": string(host),
		transferPath: "existing inode contents",
	} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("preservation failed for %q: %v", path, err)
		}
	}
	for _, name := range []string{transferPath, uploadPath} {
		if err := exec.Command("flock", "-n", name, "true").Run(); err != nil {
			t.Fatalf("bootstrap did not release %s: %v", name, err)
		}
	}
}

func TestBootstrapSecuresOnlyLegacyInstallDirectory(t *testing.T) {
	p := bootstrapFixture(t, false)
	if err := os.Chmod(p.install, 0777); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		if err := os.Chown(p.install, 65534, 65534); err != nil {
			t.Fatal(err)
		}
	}
	child := p.install + "/existing-file"
	writeBootstrapFixture(t, child, "preserved")
	beforeChild, err := os.Stat(child)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", `test "$(stat -c '%u:%g %a' "$1")" = "$2"`, "--", p.install,
		strconv.Itoa(os.Geteuid())+":"+strconv.Itoa(os.Getegid())+" 755")
	if err := p.run(cmd); err != nil {
		t.Fatalf("installer started without a secured directory: %v", err)
	}
	afterChild, err := os.Stat(child)
	if err != nil || !os.SameFile(beforeChild, afterChild) || beforeChild.Mode() != afterChild.Mode() ||
		*beforeChild.Sys().(*syscall.Stat_t) != *afterChild.Sys().(*syscall.Stat_t) {
		t.Fatalf("bootstrap changed an unrelated entry: %v", err)
	}
}

func TestBootstrapRejectsUnsafeInstallDirectory(t *testing.T) {
	for _, tc := range []string{"symlink", "regular file", "writable parent"} {
		t.Run(tc, func(t *testing.T) {
			p := bootstrapFixture(t, false)
			if tc == "writable parent" {
				if err := os.Chmod(filepath.Dir(p.install), 0777); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Remove(p.install); err != nil {
					t.Fatal(err)
				}
				if tc == "symlink" {
					if err := os.Symlink(filepath.Dir(p.application), p.install); err != nil {
						t.Fatal(err)
					}
				} else {
					writeBootstrapFixture(t, p.install, "regular file")
				}
			}
			marker := filepath.Join(filepath.Dir(p.runtime), "installer-ran")
			err := p.run(exec.Command("touch", marker))
			if err == nil || !strings.Contains(err.Error(), "unsafe installation directory") {
				t.Fatalf("unsafe installation directory was accepted: %v", err)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("installer ran after unsafe destination: %v", err)
			}
		})
	}
}
