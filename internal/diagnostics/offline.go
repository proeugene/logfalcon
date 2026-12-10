package diagnostics

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"

	"github.com/proeugene/logfalcon/internal/jsoncheck"
	collector "github.com/proeugene/logfalcon/internal/sync"
)

const maxInput = 2 << 20 // matches Export

var errInput = errors.New("expected one diagnostic export or transfer status as JSON")

// Analyze reads a single offline snapshot, status file or dashboard /status
// response. No raw parser errors are returned because they can contain input.
func Analyze(src io.Reader) (Report, error) {
	raw, err := io.ReadAll(io.LimitReader(src, maxInput+1))
	if err != nil {
		return Report{}, errors.New("could not read diagnostic input")
	}
	if len(raw) > maxInput {
		return Report{}, errors.New("diagnostic input exceeds 2 MiB")
	}
	var doc struct {
		State     json.RawMessage `json:"state"`
		Logs      json.RawMessage `json:"logs"`
		Boot      string          `json:"boot_id"`
		Lifecycle *struct {
			Incomplete bool `json:"previous_run_incomplete"`
		} `json:"lifecycle"`
		Warnings []string `json:"warnings"`
	}
	if !jsoncheck.Status(raw) || json.Unmarshal(raw, &doc) != nil || (doc.State == nil) == (doc.Logs == nil) {
		return Report{}, errInput
	}
	if doc.State != nil {
		var status collector.Status
		if len(raw) > 64<<10 || json.Unmarshal(raw, &status) != nil || status.State == "" {
			return Report{}, errInput
		}
		r := AnalyzeStatus(status)
		r.Source = "status_file"
		r.Uncertainty = "This file describes a past observation. Check the live dashboard for changes. " + r.Uncertainty
		if r.Code == "active" {
			r.Action = "Check the live dashboard before disconnecting or starting another copy."
		}
		return r, nil
	}
	var logs struct {
		Services string `json:"services_boot_0"`
		Kernel   string `json:"kernel_boot_0"`
	}
	if bytes.Equal(doc.Logs, []byte("null")) || json.Unmarshal(doc.Logs, &logs) != nil || len(logs.Services) > 256<<10 || len(logs.Kernel) > 256<<10 {
		return Report{}, errInput
	}
	r := latestTransfer(logs.Services, doc.Boot)
	r.Source = "snapshot"
	r.Uncertainty = "This historical export can lag events or omit journal entries. It cannot establish the current state or prove a root cause."
	if doc.Lifecycle != nil && doc.Lifecycle.Incomplete {
		r.Evidence = append(r.Evidence, "The previous service lifecycle lacked a clean stop marker. Its cause is unknown.")
	}
	for _, w := range doc.Warnings {
		if strings.HasPrefix(w, "Journal section unavailable") || strings.Contains(w, "truncated to 256 KiB") {
			r.Evidence = append(r.Evidence, "The exporter reported incomplete journal coverage.")
			break
		}
	}
	kernel := strings.ToLower(logs.Kernel)
	if strings.Contains(kernel, "ttyacm") {
		r.Evidence = append(r.Evidence, "The kernel mentioned a USB serial port. This does not identify the controller.")
	}
	if strings.Contains(kernel, "usb disconnect") {
		r.Evidence = append(r.Evidence, "A USB device disconnected during the exported boot. This can happen after a normal unplug.")
	}
	if strings.Contains(kernel, "device descriptor read/") || strings.Contains(kernel, "unable to enumerate usb device") {
		r.Evidence = append(r.Evidence, "The kernel reported a USB detection problem. The device is unknown.")
		r.Action += " Check the data cable and USB port if a connection was expected."
		if r.Severity == "info" {
			r.Severity = "warning"
		}
	}
	if strings.Contains(kernel, "under-voltage detected") || strings.Contains(kernel, "undervoltage detected") {
		r.Evidence = append(r.Evidence, "The exported boot includes a kernel undervoltage warning.")
		r.Action += " Check the power supply and cable."
		if r.Severity == "info" {
			r.Severity = "warning"
		}
	}
	if strings.Contains(kernel, "i/o error, dev mmcblk") || strings.Contains(kernel, "ext4-fs error") {
		r.Evidence = append(r.Evidence, "The exported boot includes a storage I/O or filesystem error.")
		r.Action += " Preserve a backup and check the SD card before further writes."
		if r.Severity == "info" {
			r.Severity = "warning"
		}
	}
	return r, nil
}

// Journal output is short-monotonic text with a structured slog message
// after the unit prefix. Follow journal order, never wall-clock timestamps.
type event struct {
	Message string                `json:"msg"`
	Boot    string                `json:"boot_id"`
	ID      string                `json:"transfer_id"`
	Step    string                `json:"checkpoint"`
	State   string                `json:"state"`
	Reason  string                `json:"reason_code"`
	Result  *collector.SyncResult `json:"result"`
}

var collectorPrefix = regexp.MustCompile(`(^|[[:space:]])(logfalcon|logfalcon-web|logfalcon-config-apply|config-apply\.sh)(\[[0-9]+\])?:$`)

var legacyConfigFailure = regexp.MustCompile(`(^|[[:space:]])(logfalcon|logfalcon-web|logfalcon-config-apply|config-apply\.sh)(\[[0-9]+\])?: ([0-9/]+ [0-9:.]+ )?ERROR configuration rejected; no transfer started([[:space:]]|$)`)

func latestTransfer(section, boot string) Report {
	r := finding("no_evidence", "warning", "No transfer outcome was identified.", "No usable collector outcome was found for the exported boot.", "Check the live dashboard or obtain a newer diagnostic export.")
	var id string
	seen := make(map[string]bool)
	var retry, published, erasing bool
	reset := func(next string) {
		if id != "" && id != next {
			seen[id] = true
		}
		id, retry, published, erasing = next, false, false, false
		r = unfinished()
	}
	for line := range strings.SplitSeq(section, "\n") {
		if legacyConfigFailure.MatchString(line) {
			reset("")
			r = failure("configuration_failed")
			continue
		}
		before, after, ok := strings.Cut(line, "{")
		if !ok {
			continue
		}
		prefix := strings.TrimSpace(before)
		if prefix != "" && !collectorPrefix.MatchString(prefix) {
			continue
		}
		var e event
		raw := []byte("{" + after)
		if !jsoncheck.JournalEvent(raw) || json.Unmarshal(raw, &e) != nil {
			if r.Severity == "info" {
				r = unfinished()
			}
			continue
		}
		if (boot != "" && e.Boot != "" && e.Boot != boot) || seen[e.ID] {
			continue
		}
		if e.Message == "starting sync" {
			reset("")
			continue
		}
		if e.ID != "" && e.ID != id {
			// A tail may start midway through a transfer. A stray completion
			// alone must never replace a more recent recorded failure.
			if r.Severity == "error" && e.Step == "finished" && e.State == "complete" && e.Reason == "" {
				continue
			}
			reset(e.ID)
		}
		switch e.Message {
		case "configuration rejected; no transfer started", "invalid sync configuration", "boot settings failed", "device identity failed":
			reset("")
			r = failure("configuration_failed")
		case "cannot acquire transfer lock":
			reset("")
			r = failure("transfer_locked")
		case "cannot start without shared status", "status publication failed":
			r = failure("status_unavailable")
		case "sync failed", "sync error", "panic during sync", "panic during flash read", "flash request write failed":
			if r.Severity != "error" {
				r = failure("copy_failed")
			}
		case "flash response rejected":
			retry = true
		case "insufficient Pi storage":
			r = failure("storage_full")
		case "failed to write manifest", "saving flash data failed":
			r = failure("storage_failed")
		case "flash erase did not complete within timeout":
			r = failure("erase_unconfirmed")
		case "copy checkpoint":
			switch e.Step {
			case "copy_published":
				published = true
			case "erase_started":
				erasing = true
			case "erase_confirmed":
				erasing = false
			case "finished":
				if e.Reason != "" || e.State == "error" || (e.Result != nil && *e.Result == collector.ResultError) {
					if e.Reason != "" || r.Severity != "error" {
						r = failure(e.Reason)
					}
				} else if r.Severity != "error" && e.ID != "" {
					r = outcome(e)
				}
			}
		}
	}
	if erasing {
		if r.Severity != "error" {
			r = failure("erase_unconfirmed")
		}
		r.Evidence = append(r.Evidence, "The erase stage was entered without a confirmation checkpoint.")
		r.Action = failures["erase_unconfirmed"].action
	}
	if retry {
		r.Evidence = append(r.Evidence, "The collector rejected at least one flash reply for this transfer.")
	}
	if published {
		r.Evidence = append(r.Evidence, "The collector logged publication of a saved copy. This does not confirm erasure.")
	}
	return r
}

func unfinished() Report {
	return finding("unconfirmed", "warning", "The latest transfer has no confirmed outcome.", "A transfer was logged without a usable final result.", "Check the current dashboard and saved recordings before disconnecting or retrying.")
}

func outcome(e event) Report {
	if e.Result != nil {
		switch {
		case e.State == "complete" && (*e.Result == collector.ResultSuccess || *e.Result == collector.ResultDryRun):
			return finding("complete", "info", "The collector reported completion during the exported boot.", "The final checkpoint recorded a successful copy result.", "Check the saved recording and manifest. The journal cannot validate the recording contents.")
		case e.State == "empty" && *e.Result == collector.ResultAlreadyEmpty:
			return AnalyzeStatus(collector.Status{State: "empty"})
		}
	}
	return unfinished()
}
