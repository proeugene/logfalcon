package diagnostics

import (
	"github.com/proeugene/logfalcon/internal/storage"
	collector "github.com/proeugene/logfalcon/internal/sync"
)

// Report contains only phrases and identifiers from this package. Never copy
// arbitrary text, IDs, paths, SSIDs, timestamps or journal lines into a report.
type Report struct {
	Source      string   `json:"source"`
	Code        string   `json:"code"`
	Severity    string   `json:"severity"`
	Summary     string   `json:"summary"`
	Evidence    []string `json:"evidence"`
	Action      string   `json:"action"`
	Uncertainty string   `json:"uncertainty"`
}

type guidance struct{ summary, action string }

var failures = map[string]guidance{
	"unsupported_controller":     {"The collector rejected this controller type.", "Check compatibility. Automatic iNav collection is disabled."},
	"unsupported_firmware":       {"The firmware failed the compatibility check.", "Check the supported firmware and API versions before retrying."},
	"fc_sd_card":                 {"The controller reports SD card recording.", "Read the controller’s SD card directly. LogFalcon collects internal flash."},
	"blackbox_not_flash":         {"Blackbox is not configured for internal flash.", "Check the Blackbox storage setting and locate the existing logs before changing it."},
	"flash_busy":                 {"The controller reported busy flash.", "Wait for recording and other flash operations to finish before reconnecting."},
	"flash_unsupported":          {"The internal flash check failed.", "Check the storage type and reported capacity in the controller configuration."},
	"controller_not_ready":       {"The controller did not complete the readiness checks.", "Check controller power and the USB data connection before reconnecting."},
	"serial_unavailable":         {"The collector could not use the serial connection.", "Check the USB data port and cable. Close other software using the controller."},
	"storage_full":               {"There was insufficient free space for the copy and storage reserve.", "Keep the controller data. Back up existing recordings and check free space before retrying."},
	"storage_failed":             {"The appliance could not complete a storage operation.", "Preserve the source and partial files. Check the Pi SD card, free space and filesystem before retrying."},
	"copy_failed":                {"The transfer failed before completion was confirmed.", "Keep the source data. Check the USB data cable, power and appliance storage before starting a fresh copy."},
	"verification_failed":        {"Saved-copy consistency could not be confirmed.", "Keep the controller data and partial file. Check the appliance storage before making a fresh copy."},
	"copy_interrupted":           {"The transfer stopped reporting progress or its process exited.", "Check whether a copy is still running. Preserve partial files and retry only when idle."},
	"start_failed":               {"The latest connection could not start a copy.", "Wait for other operations to finish and reconnect the controller."},
	"status_unavailable":         {"The shared transfer status could not be confirmed.", "Check the dashboard and saved recordings before disconnecting or attempting another copy."},
	"update_recovery":            {"Software recovery blocked collection.", "Check Software update. Wait for recovery to finish before reconnecting."},
	"erase_identity_unconfirmed": {"The copy was saved. Controller identity could not be confirmed, so erasure was skipped.", "Download and verify the saved copy. Check the connected controller’s ID before retrying."},
	"erase_skipped":              {"The collector could not confirm unchanged flash before erasure.", "Download the saved recording. Once logging has stopped, check for additional data and collect it."},
	"erase_unconfirmed":          {"The controller erase outcome is unknown.", "Preserve and check the saved recording. Inspect the controller’s storage before changing it or recording again."},
	"configuration_failed":       {"Configuration or startup validation failed.", "Check the boot settings and application configuration. Preserve existing settings and correct the reported fault."},
	"transfer_locked":            {"The transfer lock was unavailable.", "Check for a copy, update or pending shutdown before reconnecting."},
}

func finding(code, severity, summary, evidence, action string) Report {
	return Report{Source: "status", Code: code, Severity: severity, Summary: summary, Evidence: []string{evidence}, Action: action,
		Uncertainty: "A status report cannot establish the root cause or independently verify the recording."}
}

func failure(code string) Report {
	if g, ok := failures[code]; ok {
		return finding(code, "error", g.summary, "Collector evidence matches "+code+".", g.action)
	}
	return finding("unknown_failure", "error", "The transfer outcome is unconfirmed.", "A failure or an unrecognized reason was reported.", "Keep the source data. Check the latest dashboard status and saved recordings before retrying.")
}

// AnalyzeStatus interprets a supplied status without reading process state,
// checking the clock or consulting the appliance. The caller owns freshness.
func AnalyzeStatus(s collector.Status) Report {
	saved := s.SavedCopy
	var r Report
	switch {
	case s.ReasonCode != "":
		r = failure(s.ReasonCode)
	case s.State == "interrupted":
		r = failure("copy_interrupted")
	case s.State == "unavailable":
		r = failure("status_unavailable")
	case s.State == "error":
		r = failure("")
	case s.Active():
		r = finding("active", "info", "The status reports a transfer in progress.", "The collector reported an active stage.", "Keep the controller connected and check the dashboard for the final outcome.")
	case s.State == "waiting" || s.State == "idle":
		r = finding("waiting", "info", "No active copy was reported.", "The status is idle or waiting.", "If a transfer was expected, check the USB data port and cable.")
	case s.State == "empty" && (s.TotalBytes != 0 || s.BytesCopied != 0 || saved != nil):
		r = finding("incomplete_evidence", "warning", "The empty status conflicts with copy evidence.", "The same status also contains transfer counts or a saved copy.", "Check the latest status and saved recordings before changing controller storage.")
	case s.State == "empty":
		r = finding("empty", "info", "The controller reported empty flash.", "The status reports no data to copy.", "If recordings were expected, check the Blackbox storage destination.")
	case s.State == "complete" && consistentCompletion(s):
		r = finding("complete", "info", "The collector reported a completed copy.", "The saved length matches both transfer counters.", "Download the recording and check it in a compatible viewer before relying on it.")
	case s.State == "complete":
		r = finding("incomplete_evidence", "warning", "The completion record lacks consistent saved-copy evidence.", "A completion state alone cannot confirm the saved bytes and controller outcome.", "Check the saved recording and manifest before changing controller storage.")
	default:
		r = finding("unknown_status", "warning", "No recognized transfer state was supplied.", "The status is missing or unfamiliar.", "Obtain a fresh status from the appliance.")
	}
	if s.TotalBytes > 0 && s.BytesCopied < s.TotalBytes {
		r.Evidence = append(r.Evidence, "The reported byte count is short of the expected length.")
	}
	if saved != nil && saved.Bytes > 0 {
		r.Evidence = append(r.Evidence, "The status references a saved copy.")
		switch storage.InterpretOutcome(saved.EraseAttempted, saved.EraseCompleted, saved.ControllerDataRetained) {
		case storage.OutcomeUnknown:
			r.Evidence = append(r.Evidence, "The controller outcome flags conflict. Check the controller directly.")
		case storage.OutcomeEraseUnconfirmed:
			r.Evidence = append(r.Evidence, "An erase attempt was recorded without confirmation.")
			if !s.Active() {
				r.Action = failures["erase_unconfirmed"].action
			}
		case storage.OutcomeRetained:
			r.Evidence = append(r.Evidence, "The controller data was reported retained.")
		case storage.OutcomeErased:
			r.Evidence = append(r.Evidence, "Controller erasure was reported complete.")
		}
	}
	if s.Warning != "" {
		r.Evidence = append(r.Evidence, "The collector also recorded a compatibility warning.")
	}
	return r
}

func consistentCompletion(s collector.Status) bool {
	c := s.SavedCopy
	if s.TransferID == "" || c == nil || c.SessionID == "" || c.Bytes <= 0 || int64(s.BytesCopied) != c.Bytes || s.TotalBytes != s.BytesCopied {
		return false
	}
	outcome := storage.InterpretOutcome(c.EraseAttempted, c.EraseCompleted, c.ControllerDataRetained)
	return outcome == storage.OutcomeRetained || outcome == storage.OutcomeErased
}
