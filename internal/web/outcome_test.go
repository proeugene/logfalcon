package web

import (
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/proeugene/logfalcon/internal/recordinghealth"
	"github.com/proeugene/logfalcon/internal/storage"
	lfSync "github.com/proeugene/logfalcon/internal/sync"
)

func TestControllerOutcomeAcrossViews(t *testing.T) {
	s, root := newTestServer(t)
	const id = "fc_BTFL_uid-12345678/2026-10-02_120000"
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	data := []byte("bbl")
	if err := os.WriteFile(filepath.Join(dir, storage.RawFlashFilename), data, 0600); err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf(`{"version":1,"fc":{"variant":"BTFL","uid":"123456780000000000000001","flash_total_bytes":100},"file":{"name":"raw_flash.bbl","bytes":3,"sha256":"%x"}`, sha256.Sum256(data))
	views := func(t *testing.T, manifest string) map[string]string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, storage.ManifestFilename), []byte(manifest), 0600); err != nil {
			t.Fatal(err)
		}
		rec, err := s.recordingsPage(httptest.NewRequest("GET", "/", nil))
		if err != nil {
			t.Fatal(err)
		}
		return map[string]string{"Recordings": rec, "Library": libraryRequest(t, s, "", 200)}
	}
	for _, tc := range []struct {
		name                           string
		attempted, completed, retained bool
		badge, transfer                string
	}{
		{"legacy", false, false, false, "No erase recorded", "Controller retention is unconfirmed."},
		{"retained", false, false, true, "Controller data retained", "Data retained on controller."},
		{"attempt", true, false, false, "Erase unconfirmed", "Controller erasure is unconfirmed."},
		{"erased", true, true, false, "FC erased", "Controller flash erased."},
		{"completed without attempt", false, true, false, "Outcome unknown", "Controller outcome unknown."},
		{"retained and completed", false, true, true, "Outcome unknown", "Controller outcome unknown."},
		{"retained and attempted", true, false, true, "Outcome unknown", "Controller outcome unknown."},
		{"retained and erased", true, true, true, "Outcome unknown", "Controller outcome unknown."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fields := fmt.Sprintf(`,"erase_attempted":%t,"erase_completed":%t,"controller_data_retained":%t`, tc.attempted, tc.completed, tc.retained)
			if tc.name == "legacy" {
				fields = ""
			}
			for name, body := range views(t, base+fields+"}") {
				if !strings.Contains(body, ">"+tc.badge+"</span>") || !strings.Contains(body, "/download/"+id+"/raw_flash.bbl") {
					t.Errorf("%s missing %q badge or original download", name, tc.badge)
				}
			}
			m, err := storage.ReadManifest(root, id)
			if err != nil {
				t.Fatal(err)
			}
			html := checkedCapacity(id, m, recordinghealth.Report{}, true)
			if strings.Contains(html, "Erase completed") != (tc.badge == "FC erased") || (tc.badge == "Outcome unknown" && !strings.Contains(html, "Controller outcome unknown")) {
				t.Errorf("capacity: %s", html)
			}
			p := presentTransfer(lfSync.Status{State: "complete", SavedCopy: &lfSync.SavedCopy{SessionID: id, Bytes: int64(len(data)), EraseAttempted: tc.attempted, EraseCompleted: tc.completed, ControllerDataRetained: tc.retained}})
			if !strings.Contains(p.Body, tc.transfer) {
				t.Errorf("transfer: %s", p.Body)
			}
		})
	}
	t.Run("identity mismatch", func(t *testing.T) {
		invalid := strings.Replace(base, "12345678", "87654321", 1) + `,"erase_attempted":true,"erase_completed":true}`
		for name, body := range views(t, invalid) {
			if !strings.Contains(body, ">Outcome unknown</span>") || !strings.Contains(body, "/download/"+id+"/raw_flash.bbl") {
				t.Errorf("%s trusted a different controller or hid the original", name)
			}
		}
		m, err := storage.ReadManifest(root, id)
		if err != nil {
			t.Fatal(err)
		}
		if html := checkedCapacity(id, m, recordinghealth.Report{}, true); !strings.Contains(html, "Controller outcome unknown") {
			t.Errorf("capacity: %s", html)
		}
	})
	for _, fields := range []string{
		`,"erase_attempted":null,"controller_data_retained":true`,
		`,"erase_attempted":true,"erase_completed":false,"erase_completed":true`,
		`,"controller_data_retained":false,"CONTROLLER_DATA_RETAINED":true`,
	} {
		for name, body := range views(t, base+fields+"}") {
			if strings.Contains(body, ">FC erased</span>") || strings.Contains(body, ">Controller data retained</span>") {
				t.Errorf("%s trusted ambiguous fields %s", name, fields)
			}
		}
		if _, err := storage.ReadManifest(root, id); err == nil {
			t.Errorf("accepted ambiguous manifest %s", fields)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("GET", "/download/"+id+"/raw_flash.bbl", nil))
		if w.Code != 200 || w.Body.String() != string(data) {
			t.Errorf("original download changed with ambiguous outcome flags: %d %q", w.Code, w.Body.String())
		}
	}
}
