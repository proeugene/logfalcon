package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"

	collector "github.com/proeugene/logfalcon/internal/sync"
)

const sensitive = "private-sentinel"

func checkReport(t *testing.T, r Report, code string) {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil || strings.Contains(string(b), sensitive) || r.Code != code || r.Summary == "" || r.Action == "" || r.Uncertainty == "" || len(r.Evidence) == 0 {
		t.Fatalf("unexpected report %+v err=%v", r, err)
	}
}

func TestStatusEvidence(t *testing.T) {
	s := collector.Status{State: "complete", TransferID: sensitive, Message: sensitive, Warning: sensitive, BytesCopied: 42, TotalBytes: 42, SavedCopy: &collector.SavedCopy{Bytes: 42, ControllerUID: sensitive, SessionID: sensitive, ControllerDataRetained: true}}
	checkReport(t, AnalyzeStatus(s), "complete")
	checkReport(t, AnalyzeStatus(collector.Status{State: "empty", TotalBytes: 1}), "incomplete_evidence")
	s.TransferID = ""
	checkReport(t, AnalyzeStatus(s), "incomplete_evidence")
	s.TransferID = sensitive
	s.BytesCopied--
	checkReport(t, AnalyzeStatus(s), "incomplete_evidence")
	s.BytesCopied++
	s.SavedCopy.EraseAttempted = true
	checkReport(t, AnalyzeStatus(s), "incomplete_evidence")
	s.SavedCopy.ControllerDataRetained = false
	s.State = "error"
	s.ReasonCode = "erase_unconfirmed"
	r := AnalyzeStatus(s)
	checkReport(t, r, "erase_unconfirmed")
	if r.Severity != "error" || !strings.Contains(strings.Join(r.Evidence, " "), "saved copy") {
		t.Fatal(r)
	}
	for code := range failures {
		s.State = "complete"
		s.ReasonCode = code
		if r := AnalyzeStatus(s); r.Severity != "error" || r.Code != code {
			t.Fatal(r)
		}
	}
	s.ReasonCode = sensitive
	checkReport(t, AnalyzeStatus(s), "unknown_failure")
	for state, code := range map[string]string{"idle": "waiting", "empty": "empty", "interrupted": "copy_interrupted", "unavailable": "status_unavailable", "syncing": "active", "complete": "incomplete_evidence", sensitive: "unknown_status"} {
		checkReport(t, AnalyzeStatus(collector.Status{State: state}), code)
	}
}

func TestConflictingControllerEvidence(t *testing.T) {
	s := collector.Status{State: "complete", TransferID: sensitive, BytesCopied: 42, TotalBytes: 42,
		SavedCopy: &collector.SavedCopy{Bytes: 42, SessionID: sensitive, EraseCompleted: true}}
	for _, flags := range [][3]bool{{false, true, false}, {false, true, true}, {true, false, true}, {true, true, true}} {
		s.SavedCopy.EraseAttempted, s.SavedCopy.EraseCompleted, s.SavedCopy.ControllerDataRetained = flags[0], flags[1], flags[2]
		r := AnalyzeStatus(s)
		checkReport(t, r, "incomplete_evidence")
		if !strings.Contains(strings.Join(r.Evidence, " "), "flags conflict") {
			t.Fatalf("flags %v: %+v", flags, r)
		}
	}
}

const success = `{"msg":"copy checkpoint","transfer_id":"a","checkpoint":"finished","result":0,"state":"complete"}`
const failed = `{"msg":"copy checkpoint","transfer_id":"b","checkpoint":"finished","result":2,"state":"error","reason_code":"storage_full"}`

func TestLatestTransfer(t *testing.T) {
	for _, tc := range []struct{ lines, code string }{
		{success, "complete"},
		{success + "\n" + `[  1.0] logfalcon hostapd[123]: ` + failed, "complete"},
		{success + "\n" + `[  1.0] logfalcon logfalcon[123]: {"msg":"starting web server","version":"a","version":"a"}`, "complete"},
		{success + "\n" + `{"msg":"starting sync","version":"a","version":"a"}`, "unconfirmed"},
		{success + "\n" + failed + "\n" + success, "storage_full"},
		{success + "\n" + strings.Replace(failed, "storage_full", "erase_identity_unconfirmed", 1), "erase_identity_unconfirmed"},
		{failed + "\n" + `{"msg":"starting sync"}` + "\n" + success, "complete"},
		{success + "\n" + `{"msg":"copy checkpoint","transfer_id":"b","checkpoint":"copy_started"}`, "unconfirmed"},
		{success + "\n" + `{"msg":"copy checkpoint","transfer_id":"b","checkpoint":"finished","result":2,"state":"complete"}`, "unknown_failure"},
		{success + "\n" + `{"msg":"cannot start without shared status"}`, "status_unavailable"},
		{success + "\n" + `{"msg":"sync failed"}`, "copy_failed"},
		{success + "\n" + `{"msg":"copy checkpoint",`, "unconfirmed"},
		{`{"msg":"copy checkpoint","transfer_id":"a","checkpoint":"finished","result":1,"state":"empty"}`, "empty"},
		{`{"msg":"copy checkpoint","transfer_id":"a","checkpoint":"finished","result":0,"state":"complete","boot_id":"older"}`, "no_evidence"},
		{`{"msg":"configuration rejected; no transfer started"}`, "configuration_failed"},
		{"unstructured text with password=" + sensitive, "no_evidence"},
	} {
		data, err := json.Marshal(Snapshot{BootID: "current", Logs: map[string]string{"services_boot_0": tc.lines, "services_boot_-1": success}})
		if err != nil {
			t.Fatal(err)
		}
		r, err := Analyze(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		checkReport(t, r, tc.code)
		if r.Source != "snapshot" || !strings.Contains(r.Uncertainty, "historical") {
			t.Fatal(r)
		}
	}
}

func TestAnalyzeActualExport(t *testing.T) {
	root := t.TempDir()
	o := Options{BootDir: root, StateDir: t.TempDir(), Version: sensitive, Journal: func(ctx context.Context, args ...string) ([]byte, error) {
		s := strings.Join(args, " ")
		switch {
		case strings.Contains(s, "--boot=-1"):
			return []byte(success), nil
		case strings.Contains(s, "--dmesg"):
			return []byte("Under-voltage detected!\nI/O error, dev mmcblk0"), nil
		case strings.Contains(s, "--boot=0"):
			return []byte("[  1.0] host logfalcon[123]: " + success + "\n[  2.0] host logfalcon[123]: " + `{"msg":"flash response rejected","transfer_id":"b","error":"private-sentinel"}` + "\n[  3.0] host logfalcon[123]: " + failed), nil
		default:
			return nil, errors.New(sensitive)
		}
	}}
	if err := Export(o); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, "LOGFALCON-DIAGNOSTICS", "latest.json"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := Analyze(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	checkReport(t, r, "storage_full")
	for _, text := range []string{"rejected", "undervoltage", "filesystem", "incomplete journal"} {
		if !strings.Contains(strings.Join(r.Evidence, " "), text) {
			t.Fatal(r)
		}
	}
	again, err := Analyze(bytes.NewReader(b))
	if err != nil || !reflect.DeepEqual(again, r) {
		t.Fatal("non-deterministic report")
	}
}

func TestBoundedOfflineInput(t *testing.T) {
	for _, raw := range []string{"", "{}", `{"state":"error","ſtate":"empty"}`, `{"state":"error","STATE":"complete"}`, `{"state":"complete","saved_copy":{"erase_attempted":true,"erase_completed":true,"controller_data_retained":null}}`, `{"logs":null}`, `{"logs":{},"state":"error"}`, `{"state":"complete"}{}`, `{"state":"error","pid":"private-sentinel"}`, strings.Repeat("x", maxInput+1), strings.Repeat("[", 17) + strings.Repeat("]", 17)} {
		if _, err := Analyze(strings.NewReader(raw)); err == nil || strings.Contains(err.Error(), sensitive) {
			t.Fatal("invalid input accepted or disclosed")
		}
	}
	if _, err := Analyze(iotest.ErrReader(errors.New(sensitive))); err == nil || strings.Contains(err.Error(), sensitive) {
		t.Fatal(err)
	}
	r, err := Analyze(strings.NewReader(`{"state":"syncing","message":"private-sentinel","bytes_copied":7,"total_bytes":10}`))
	if err != nil || r.Source != "status_file" || !strings.Contains(r.Uncertainty, "past observation") {
		t.Fatal(r, err)
	}
	checkReport(t, r, "active")
}

func TestLegacyAndInterruptedJournal(t *testing.T) {
	for _, tc := range []struct{ log, code string }{
		{success + "\n" + `[  1.0] logfalcon config-apply.sh[123]: {"msg":"boot settings failed"}`, "configuration_failed"},
		{success + "\n" + `[  1.0] logfalcon logfalcon-web[123]: ERROR configuration rejected; no transfer started error=private-sentinel`, "configuration_failed"},
		{success + "\n[  2.2] logfalcon logfalcon[42]: 2026/12/03 10:12:15 ERROR configuration rejected; no transfer started error=private-sentinel", "configuration_failed"},
		{success + "\n" + `{"msg":"status publication failed","transfer_id":"b"}`, "status_unavailable"},
		{success + "\n" + `{"msg":"copy checkpoint","transfer_id":"b","checkpoint":"erase_started"}`, "erase_unconfirmed"},
		{failed + "\n" + `{"msg":"copy checkpoint","transfer_id":"b","checkpoint":"started"}` + "\n" + strings.Replace(success, `"a"`, `"b"`, 1), "storage_full"},
		{failed + "\n" + `{"msg":"starting sync"}` + "\n" + success + "\n" + `{"msg":"sync error","transfer_id":"b"}`, "complete"},
	} {
		checkReport(t, latestTransfer(tc.log, ""), tc.code)
	}
}
