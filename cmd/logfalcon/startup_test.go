package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/proeugene/logfalcon/internal/config"
	lfsync "github.com/proeugene/logfalcon/internal/sync"
)

func TestRejectedSerialConfiguration(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "logfalcon")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build collector: %v\n%s", err, out)
	}
	for _, tc := range []struct {
		name, state, invalid string
		web                  bool
	}{
		{"previous success", "complete", "unknown_config_key = 1", false},
		{"previous empty", "empty", "serial_baud = 0", false},
		{"invalid environment", "complete", "", false},
		{"active collector", "syncing", "[broken", false},
		{"web startup", "complete", "unknown_config_key = 1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "status.json")
			lfsync.ConfigureStatus(path)
			defer lfsync.ConfigureStatus("")
			if err := lfsync.BeginTransfer("previous"); err != nil {
				t.Fatal(err)
			}
			lfsync.SetStatus(tc.state, 100, "previous")
			before := lfsync.GetStatus()
			if before.State != tc.state {
				t.Fatalf("bad fixture: %+v", before)
			}

			// Give the untrusted path a plausible result too, so a second
			// invalidation directed by the rejected TOML would be observable.
			other := filepath.Join(t.TempDir(), "other.json")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(other, data, 0600); err != nil {
				t.Fatal(err)
			}
			cfg := filepath.Join(dir, "bad.toml")
			if err := os.WriteFile(cfg, fmt.Appendf(nil, "status_path = %q\n%s\n", other, tc.invalid), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"--port", filepath.Join(dir, "fake-serial"), "--config", cfg}
			if tc.web {
				args = append(args, "--web")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, args...)
			cmd.Env = append(os.Environ(), "LOGFALCON_STARTUP_STATUS_PATH="+path)
			if tc.invalid == "" {
				cmd.Env = append(cmd.Env, "LOGFALCON_WEB_PORT=invalid")
			}
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(out), "configuration rejected") || strings.Contains(string(out), "starting sync") {
				t.Fatalf("collector did not reject configuration before transfer: %v\n%s", err, out)
			}
			if got := lfsync.ReadStatus(other); got != before {
				t.Fatalf("rejected TOML redirected status update: %+v", got)
			}
			entries, err := os.ReadDir(filepath.Dir(other))
			if err != nil || len(entries) != 1 {
				t.Fatalf("unexpected writes beside untrusted path: %v %v", entries, err)
			}
			got := lfsync.GetStatus()
			if tc.web || before.Active() {
				if got != before {
					t.Fatalf("existing status changed: %+v", got)
				}
				return
			}
			if got.State != "error" || got.ReasonCode != "configuration_failed" || got.SavedCopy != nil {
				t.Fatalf("previous result still visible after rejection: %+v", got)
			}
			if err := lfsync.BeginTransfer("next"); err != nil {
				t.Fatal(err)
			}
			lfsync.SetStatus("complete", 100, "new result")
			if got := lfsync.GetStatus(); got.State != "complete" || got.TransferID == before.TransferID {
				t.Fatalf("later result hidden by previous rejection: %+v", got)
			}
		})
	}
}

func TestStartupStatusPathIsIndependentOfConfiguration(t *testing.T) {
	const key = "LOGFALCON_STARTUP_STATUS_PATH"
	t.Setenv(key, "relative/path")
	if got := startupStatusPath(); got != config.Default().StatusPath {
		t.Fatalf("relative startup path redirected rejection to %q", got)
	}
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	if got := startupStatusPath(); got != "/run/logfalcon/status.json" {
		t.Fatalf("installed startup path = %q", got)
	}
	dir := t.TempDir()
	t.Setenv(key, filepath.Join(dir, "startup.json"))
	path := filepath.Join(dir, "valid.toml")
	custom := filepath.Join(dir, "configured.json")
	if err := os.WriteFile(path, fmt.Appendf(nil, "status_path = %q\n", custom), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil || cfg.StatusPath != custom {
		t.Fatalf("startup path overrode valid TOML: %+v, %v", cfg, err)
	}
}
