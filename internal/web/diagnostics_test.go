package web

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/proeugene/logfalcon/internal/config"
	"github.com/proeugene/logfalcon/internal/diagnostics"
	collector "github.com/proeugene/logfalcon/internal/sync"
	"github.com/proeugene/logfalcon/internal/util"
)

func TestDiagnosticsPrivacyAndReadings(t *testing.T) {
	root := t.TempDir()
	old := util.ThermalZonePath
	t.Cleanup(func() { util.ThermalZonePath = old })
	util.ThermalZonePath = filepath.Join(root, "temp")
	cfg := config.Default()
	cfg.StatusPath = filepath.Join(root, "status")
	const private = "private-sentinel"
	cfg.HotspotPassword = private
	s := NewServer(root, cfg)
	initial := s.readSupportReport()
	if initial.Transfer.Code != "waiting" || !strings.Contains(initial.Thermal, "Unknown") {
		t.Fatal(initial)
	}
	status := collector.Status{BootID: diagnostics.BootID(), TransferID: private, State: "error", ReasonCode: "erase_unconfirmed", Message: private, Warning: private, BytesCopied: 123, TotalBytes: 123, SavedCopy: &collector.SavedCopy{Bytes: 123, ControllerUID: private, SessionID: private, EraseAttempted: true}}
	raw, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.StatusPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(util.ThermalZonePath, []byte("81000"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/diagnostics", "/diagnostics/report"} {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path, nil))
		body := w.Body.String()
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(body, private) || strings.Contains(body, s.csrfToken) || !strings.Contains(body, "81.0 °C") || !strings.Contains(body, "123 bytes copied") || !strings.Contains(body, "erase outcome is unknown") {
			t.Fatalf("unexpected response for %s", path)
		}
		if path == "/diagnostics/report" {
			var got supportReport
			if !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") || len(body) > 8192 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Transfer.Code != "erase_unconfirmed" {
				t.Fatal("invalid support download")
			}
		}
	}
	preview := NewPreviewServer(root, cfg, "", "")
	for _, path := range []string{"/diagnostics", "/diagnostics/report"} {
		w := httptest.NewRecorder()
		preview.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path, nil))
		if w.Code != 404 {
			t.Fatal("diagnostics registered in preview")
		}
	}
}

func TestDiagnosticsBootEvidence(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "LOGFALCON-DIAGNOSTICS")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "latest.json")
	valid := `{"boot_id":"private-sentinel","lifecycle":{"previous_run_incomplete":true},"logs":{"kernel_boot_0":"private-sentinel ttyACM0 USB disconnect Under-voltage detected! unable to enumerate USB device","services_boot_0":"{\"msg\":\"insufficient Pi storage\"}"}}`
	for _, body := range []string{`{"state":"error"}`, `{"logs":{},"logs":{}}`, "{", valid + strings.Repeat(" ", 2<<20), valid} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		evidence := bootEvidence(root)
		if body != valid {
			if evidence != nil {
				t.Fatal("accepted malformed, oversized or non-export file")
			}
			continue
		}
		if evidence == nil || evidence.Code != "storage_full" {
			t.Fatal(evidence)
		}
		page := renderDiagnostics("test", supportReport{History: evidence})
		for _, text := range []string{"Historical boot export", "undervoltage", "USB serial", "disconnected", "USB detection", "clean stop marker"} {
			if !strings.Contains(page, text) || strings.Contains(page, "private-sentinel") {
				t.Fatalf("missing or unsafe finding %q", text)
			}
		}
	}
	target := filepath.Join(root, "other")
	if err := os.Rename(path, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../other", path); err != nil {
		t.Fatal(err)
	}
	if bootEvidence(root) != nil {
		t.Fatal("accepted symlinked snapshot")
	}
}
