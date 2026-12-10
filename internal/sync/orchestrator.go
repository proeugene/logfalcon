// Package sync implements the 10-step blackbox flash sync state machine.
//
// Steps:
//  1. Open serial port → create MSP client
//  2. Identify FC (MSP handshake, verify supported variant)
//  3. Query flash state (dataflash summary)
//  4. Check Pi storage (free space, cleanup if needed)
//  5. Prepare output (session dir + stream writer)
//  6. Stream flash read → file (one request at a time, with retry)
//  7. Verify integrity (size + SHA-256)
//  8. Write manifest
//  9. Erase FC flash (poll until empty or timeout)
//  10. Signal result (LED + status)
package sync

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"time"

	goSerial "go.bug.st/serial"

	"github.com/proeugene/logfalcon/internal/config"
	"github.com/proeugene/logfalcon/internal/fc"
	"github.com/proeugene/logfalcon/internal/jsoncheck"
	"github.com/proeugene/logfalcon/internal/led"
	"github.com/proeugene/logfalcon/internal/msp"
	"github.com/proeugene/logfalcon/internal/storage"
	"github.com/proeugene/logfalcon/internal/util"
)

const (
	maxConsecutiveErrors = 5
	erasePollInterval    = 2 * time.Second
	maxFlashUsedSize     = 128 * 1024 * 1024 // 128 MB OOM safety cap
)

// SyncResult represents the outcome of a sync operation.
type SyncResult int

const (
	ResultSuccess SyncResult = iota
	ResultAlreadyEmpty
	ResultError
	ResultDryRun
)

// Orchestrator runs the full blackbox sync workflow.
type Orchestrator struct {
	Config *config.Config
	LED    *led.Controller
	DryRun bool
	// OpenPort is injectable for wire-level regression tests. Production uses serial.Open.
	OpenPort        func(string, *goSerial.Mode) (goSerial.Port, error)
	ReadUpdateState func(string) ([]byte, error)  // defaults to os.ReadFile
	FreeMB          func(string) (float64, error) // Optional simulator override. Production uses util.FreeMB.
	// OnSerialTimeout arms the single-copy process exit fallback. It must
	// return promptly, even when the serial driver is unresponsive.
	OnSerialTimeout func()
}

// Run opens the serial port and executes the 10-step sync workflow.
func (o *Orchestrator) Run(portPath string) (result SyncResult) {
	started := time.Now()
	result = ResultError
	if err := o.Config.Validate(); err != nil {
		slog.Error("invalid sync configuration", "error", err)
		return
	}
	lock, err := acquireTransferLock(filepath.Dir(o.Config.StatusPath))
	if err != nil {
		recordRejectedStart(o.Config.StatusPath)
		slog.Error("cannot acquire transfer lock", "error", err)
		return
	}
	defer func() { _ = lock.Close() }()
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) //nolint:errcheck
	if err := BeginTransfer(portPath); err != nil {
		recordRejectedStart(o.Config.StatusPath)
		slog.Error("cannot start without shared status", "error", err)
		return
	}
	logger := slog.Default()
	slog.SetDefault(logger.With("transfer_id", currentStatus.TransferID))
	defer slog.SetDefault(logger)
	slog.Info("copy checkpoint", "checkpoint", "started", "elapsed_sec", secondsSince(started))
	defer func() {
		s := GetStatus()
		slog.Info("copy checkpoint", "checkpoint", "finished", "elapsed_sec", secondsSince(started), "result", result, "state", s.State, "reason_code", s.ReasonCode)
	}()
	defer func() {
		if r := recover(); r != nil {
			result = ResultError
			slog.Error("panic during sync", "panic_type", fmt.Sprintf("%T", r))
			o.LED.SetState(led.Error)
			setFailure("copy_failed", "Unexpected sync error. Check the service log for details.")
		}
	}()

	result, err = o.run(portPath)
	if err == nil {
		err = StatusError()
	}
	if err != nil {
		slog.Error("sync error", "error", err)
		o.LED.SetState(led.Error)
		if StatusError() != nil {
			setFailure("status_unavailable", "Transfer status could not be saved; completion is not confirmed.")
		} else if GetStatus().ReasonCode == "" {
			setFailure("copy_failed", "Unexpected sync error. Check the service log for details.")
		}
		return ResultError
	}
	return result
}

func (o *Orchestrator) run(portPath string) (SyncResult, error) {
	cfg := o.Config
	totalStarted := time.Now()
	setupDeadline := totalStarted.Add(maxPhaseDuration)
	timings := make(map[string]float64)
	checkpoint := func(name string) {
		slog.Info("copy checkpoint", "checkpoint", name, "elapsed_sec", secondsSince(totalStarted))
	}

	// Publish the new plug-in before checking recovery, so a blocked copy cannot
	// leave the previous controller's success on the LED or dashboard.
	if err := o.checkUpdateRecovery(); err != nil {
		setFailure("update_recovery", "Software update recovery must finish before copying. Check Software update, then reconnect the controller.")
		return ResultError, err
	}

	// --- Step 1: Open serial port ---
	slog.Info("step 1: opening serial port", "port", portPath, "baud", cfg.SerialBaud)
	port, reason, err := o.openReadyPort(portPath, totalStarted.Add(controllerReadinessWindow))
	if err != nil {
		o.LED.SetState(led.Error)
		setFailure(reason, "Could not establish a ready serial connection to the flight controller.")
		return ResultError, err
	}
	timings["readiness_sec"] = secondsSince(totalStarted)
	checkpoint("controller_ready")
	defer func() { _ = port.Close() }()
	// Bound the underlying blocking read so the MSP and overall deadlines can run.
	readPoll := time.Duration(cfg.SerialTimeout * float64(time.Second))
	if readPoll > 250*time.Millisecond {
		readPoll = 250 * time.Millisecond
	}
	if err := port.SetReadTimeout(readPoll); err != nil {
		setFailure("serial_unavailable", "Could not configure the serial read timeout.")
		return ResultError, err
	}

	timeout := time.Duration(cfg.SerialTimeout * float64(time.Second))
	client := msp.NewClient(port, timeout)
	setup := o.watchSerial(client, setupDeadline)
	defer setup.timer.Stop()

	// --- Step 2: Identify FC ---
	// Clear any FC identity from the previous session so the dashboard doesn't
	// show stale version info while the new handshake is in progress.
	slog.Info("step 2: identifying FC", "port", portPath)
	statusMu.Lock()
	currentStatus.FCVariant = ""
	currentStatus.FCFirmwareVersion = ""
	currentStatus.FCAPIVersion = ""
	currentStatus.Warning = ""
	statusMu.Unlock()
	SetStatus("identifying", 0, "Checking the flight controller over MSP.")
	identifyStarted := time.Now()

	fcInfo, result := o.identifyFC(client)
	if result != nil {
		return *result, nil
	}
	setFCIdentity(fcInfo) // publish FC identity + warning to dashboard
	timings["identify_sec"] = secondsSince(identifyStarted)
	checkpoint("identified")

	// --- Step 3: Query flash state ---
	slog.Info("step 3: querying flash state")
	SetStatus("querying", 0, "Reading blackbox flash usage from the FC.")
	queryStarted := time.Now()

	flash, result := o.queryFlashState(client)
	if result != nil {
		return *result, nil
	}
	usedSize := flash.UsedSize
	timings["query_sec"] = secondsSince(queryStarted)
	checkpoint("flash_ready")

	// --- Step 4: Check Pi storage ---
	slog.Info("step 4: checking Pi storage")
	sessionDir, writer, result := o.checkStorageAndPrepare(fcInfo, usedSize)
	if result != nil {
		return *result, nil
	}
	defer func() { _ = writer.KeepPartial(); writer.Release() }()
	ref, refErr := storage.LoadCaptureReference(cfg.StoragePath, fcInfo.UID)
	if refErr != nil {
		slog.Debug("capture reference unavailable", "error", refErr)
	} else if ref != nil && ref.Bytes < int64(usedSize) {
		writer.SetCapturePrefixLength(ref.Bytes)
	}

	// --- Step 6: Stream flash read ---
	slog.Info("step 6: reading flash", "bytes", usedSize, "dir", sessionDir)
	o.LED.SetState(led.Busy)
	SetStatus("syncing", 0, "Copying blackbox flash to the Pi SD card.")
	streamStarted := time.Now()
	checkpoint("copy_started")

	if !setup.timer.Stop() || !time.Now().Before(setupDeadline) {
		setFailure("copy_failed", "Controller or storage preparation timed out.")
		return ResultError, nil
	}
	copyDeadline := totalStarted.Add(copyBudget(usedSize))
	slog.Info("copy limits", "budget_sec", copyBudget(usedSize).Seconds(), "stall_sec", maxCopyStall.Seconds())
	result = o.readFlash(client, writer, usedSize, copyDeadline)
	if result != nil {
		return *result, nil
	}
	timings["stream_sec"] = secondsSince(streamStarted)
	checkpoint("copy_flushed")
	publishDeadline := earlier(copyDeadline, time.Now().Add(maxPhaseDuration))
	watchdog := o.watchSerial(client, publishDeadline)
	defer watchdog.timer.Stop()
	checkPublication := func() error {
		if !time.Now().Before(publishDeadline) {
			setFailure("copy_failed", "Copy deadline exceeded. Controller erase was skipped.")
			return errors.New("copy publication deadline exceeded")
		}
		return StatusError()
	}

	// --- Step 7: Verify integrity ---
	slog.Info("step 7: verifying integrity")
	o.LED.SetState(led.Busy)
	SetStatus("verifying", 0, "Verifying the copied file before erase.")
	verifyStarted := time.Now()

	fileSHA256, result := o.verifyIntegrity(writer, usedSize)
	if result != nil {
		return *result, nil
	}
	timings["verify_sec"] = secondsSince(verifyStarted)
	checkpoint("copy_verified")

	if err := checkPublication(); err != nil {
		return ResultError, err
	}
	// Publish only an exact-length, flushed and reread-verified copy.
	if err := writer.Commit(filepath.Join(sessionDir, storage.RawFlashFilename)); err != nil {
		setFailure("storage_failed", "Could not publish the saved log.")
		return ResultError, err
	}

	// --- Step 8: Write manifest ---
	slog.Info("step 8: writing manifest")
	timings["total_sec"] = secondsSince(totalStarted)
	storageInfo := fcInfoToStorage(fcInfo)
	storageInfo.FlashTotalBytes = flash.TotalSize
	headers := writer.RecordingHeaders()
	if err := storage.WriteManifest(cfg.StoragePath, sessionDir, storageInfo, fileSHA256, int64(usedSize),
		false, false, timings, headers); err != nil {
		slog.Warn("failed to write manifest", "error", err)
		o.LED.SetState(led.Error)
		setFailure("storage_failed", "Failed to write the session manifest.")
		return ResultError, nil
	}
	sessionID, err := filepath.Rel(cfg.StoragePath, sessionDir)
	if err != nil {
		return ResultError, err
	}
	saved := SavedCopy{SessionID: filepath.ToSlash(sessionID), ControllerUID: fcInfo.UID, Bytes: int64(usedSize)}
	if err := setSavedCopy(saved); err != nil {
		return ResultError, err
	}
	checkpoint("copy_published")
	if err := checkPublication(); err != nil {
		return ResultError, err
	}
	// Publish optional evidence after the normal outcome, while the session
	// is still locked. Its write cannot consume space needed to record erase.
	defer func() {
		check := storage.CaptureCheck{
			SessionID: saved.SessionID, SHA256: fileSHA256, Bytes: saved.Bytes, Recordings: headers,
			Comparison: storage.CompareCapture(ref, saved.Bytes, fileSHA256, writer.CapturePrefixSHA256(), headers, writer.CaptureIndexLimited()),
		}
		if err := storage.WriteCaptureCheck(cfg.StoragePath, check); err != nil {
			slog.Warn("capture check unavailable for saved copy", "error", err)
		}
	}()

	if o.DryRun || !cfg.EraseAfterSync {
		if err := storage.RecordRetained(cfg.StoragePath, sessionDir); err != nil {
			setFailure("storage_failed", "Saved copy exists, but retention outcome could not be recorded.")
			return ResultError, err
		}
		saved.ControllerDataRetained = true
		if err := setSavedCopy(saved); err != nil {
			return ResultError, err
		}
		o.LED.SetState(led.Done)
		if err := checkPublication(); err != nil {
			return ResultError, err
		}
		// Optional capture metadata can outlive the serial watchdog. Disarm
		// it before publishing a terminal result.
		if !watchdog.timer.Stop() || !time.Now().Before(publishDeadline) {
			setFailure("copy_failed", "Copy deadline exceeded. Controller erase was skipped.")
			return ResultError, nil
		}
		outcome := ResultSuccess
		message := "Copy complete. Erase was skipped by configuration."
		if o.DryRun {
			outcome = ResultDryRun
			message = "Copy complete. Dry run kept the FC flash untouched."
		}
		SetStatus("complete", 100, message)
		if err := StatusError(); err != nil {
			return ResultError, err
		}
		if err := storage.StoreCaptureReference(cfg.StoragePath, fcInfo.UID, saved.SessionID); err != nil {
			slog.Warn("could not advance capture reference", "error", err)
		}
		return outcome, nil
	}

	// --- Step 9: Erase FC flash ---
	// The original size covers only the bytes we copied. Logging may have
	// continued during a transfer, leaving new bytes outside the saved file.
	summary, err := client.GetDataflashSummary()
	if err != nil || !summary.Supported || !summary.Ready || summary.UsedSize != usedSize || summary.TotalSize != flash.TotalSize {
		setFailure("erase_skipped", "Copy saved. Could not confirm an unchanged flash size before erase. Wait for logging to stop and reconnect.")
		return ResultError, err
	}
	if err := confirmEraseIdentity(port, client, fcInfo.UID); err != nil {
		setFailure("erase_identity_unconfirmed", "Copy saved. Could not confirm the same controller is connected. Controller erase was skipped.")
		return ResultError, err
	}
	// The controller round trips may outlive the saved file or its metadata.
	if err := writer.CheckPublished(cfg.StoragePath, sessionDir, storageInfo); err != nil {
		setFailure("storage_failed", "The saved copy could not be confirmed. Controller erase was skipped.")
		return ResultError, err
	}
	slog.Info("step 9: erasing FC flash")
	o.LED.SetState(led.Busy)
	SetStatus("erasing", 0, "Erasing the FC flash now that the copy is verified.")
	if err := StatusError(); err != nil {
		return ResultError, err
	}
	eraseStarted := time.Now()

	// Persist the erase attempt before sending a destructive command.
	if err := storage.UpdateManifestErase(cfg.StoragePath, sessionDir, false, timings); err != nil {
		setFailure("storage_failed", "Could not record the erase decision; FC flash kept untouched.")
		return ResultError, err
	}
	saved.EraseAttempted = true
	if err := setSavedCopy(saved); err != nil {
		return ResultError, err
	}
	if err := storage.RetireCaptureReference(cfg.StoragePath, fcInfo.UID); err != nil {
		slog.Warn("could not retire capture reference", "error", err)
	}
	checkpoint("erase_started")
	eraseOK := o.waitForErase(watchdog, flash.TotalSize)
	timings["erase_sec"] = secondsSince(eraseStarted)
	timings["total_sec"] = secondsSince(totalStarted)
	if err := storage.UpdateManifestErase(cfg.StoragePath, sessionDir, eraseOK, timings); err != nil {
		setFailure("erase_unconfirmed", "Copy saved, but the erase result could not be recorded.")
		return ResultError, err
	}
	saved.EraseCompleted = eraseOK
	if err := setSavedCopy(saved); err != nil {
		return ResultError, err
	}

	if !eraseOK {
		slog.Warn("flash erase was not confirmed")
		o.LED.SetState(led.Error)
		setFailure("erase_unconfirmed", "Copy saved, but controller erasure was not confirmed.")
		return ResultError, nil
	}
	slog.Info("flash erase confirmed")
	checkpoint("erase_confirmed")

	// --- Step 10: Signal result ---
	slog.Info("step 10: sync complete")
	o.LED.SetState(led.Done)
	if err := StatusError(); err != nil {
		return ResultError, err
	}
	SetStatus("complete", 100, "Sync complete — safe to unplug and fly again.")
	return ResultSuccess, nil
}

// A matching flash size alone cannot distinguish two controllers. Only a
// fresh full UID can confirm the identity observed before the copy.
func confirmEraseIdentity(port goSerial.Port, client *msp.Client, original string) error {
	if original == "" || original == "unknown" {
		return errors.New("original controller UID unavailable")
	}
	// Discard unread serial data as well as the frames GetUID clears in memory.
	if err := port.ResetInputBuffer(); err != nil {
		return fmt.Errorf("clear input before controller UID recheck: %w", err)
	}
	uid, err := client.GetUID()
	if err != nil {
		return fmt.Errorf("recheck controller UID: %w", err)
	}
	if uid != original {
		return errors.New("controller UID changed during copy")
	}
	return nil
}

// Called with the transfer lock held and before any serial access.
func (o *Orchestrator) checkUpdateRecovery() error {
	readState := o.ReadUpdateState
	if readState == nil {
		readState = os.ReadFile
	}
	b, err := readState("/var/lib/logfalcon-update/state/status.json")
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read update state: %w", err)
	}
	if !jsoncheck.Unique(b) {
		return errors.New("invalid or ambiguous update state")
	}
	var u struct{ Phase string }
	if err := json.Unmarshal(b, &u); err != nil {
		return fmt.Errorf("decode update state: %w", err)
	}
	switch u.Phase {
	case "idle", "validating", "success", "rolled-back", "failed":
		return nil
	default:
		return errors.New("update activation or recovery pending")
	}
}

// identifyFC performs the MSP handshake and returns FC info.
// Returns (fcInfo, nil) on success or (nil, result) on failure.
func (o *Orchestrator) identifyFC(client *msp.Client) (*fc.FCInfo, *SyncResult) {
	fcInfo, err := fc.Detect(client)
	if err != nil {
		slog.Error("FC detection failed", "error", err)
		o.LED.SetState(led.Error)
		reason := "controller_not_ready"
		var unsupported *fc.NotSupportedError
		var oldFirmware *fc.VersionTooOldError
		var sdCard *fc.SDCardError
		var detection *fc.DetectionError
		switch {
		case errors.As(err, &unsupported):
			reason = "unsupported_controller"
		case errors.As(err, &oldFirmware):
			reason = "unsupported_firmware"
		case errors.As(err, &sdCard):
			reason = "fc_sd_card"
		case errors.As(err, &detection) && detection.ReasonCode != "":
			reason = detection.ReasonCode
		}
		setFailure(reason, err.Error())
		r := ResultError
		return nil, &r
	}

	// Tell the MSP client which variant we're talking to so it
	// can adjust response parsing (e.g. iNav vs Betaflight format).
	variant := fcInfo.Variant
	if len(variant) > 4 {
		variant = variant[:4]
	}
	client.FCVariant = variant

	slog.Info("FC identified", "variant", fcInfo.Variant, "uid", fcInfo.UID)
	return fcInfo, nil
}

// queryFlashState reads the dataflash summary and validates state.
func (o *Orchestrator) queryFlashState(client *msp.Client) (*msp.DataflashSummary, *SyncResult) {
	summary, err := client.GetDataflashSummary()
	if err != nil {
		slog.Error("failed to get flash summary", "error", err)
		o.LED.SetState(led.Error)
		setFailure("controller_not_ready", "Could not read the FC flash summary.")
		r := ResultError
		return nil, &r
	}

	slog.Info("flash summary",
		"supported", summary.Supported, "ready", summary.Ready, "used", summary.UsedSize, "total", summary.TotalSize)

	if !summary.Supported {
		slog.Warn("FC flash not supported")
		o.LED.SetState(led.Error)
		setFailure("flash_unsupported", "This FC does not expose supported flash storage.")
		r := ResultError
		return nil, &r
	}

	if !summary.Ready {
		slog.Warn("FC flash not ready")
		o.LED.SetState(led.Error)
		setFailure("flash_busy", "The FC flash is busy right now. Try again in a moment.")
		r := ResultError
		return nil, &r
	}

	if summary.UsedSize > summary.TotalSize || summary.TotalSize == 0 || summary.UsedSize > maxFlashUsedSize {
		slog.Warn("FC flash size is invalid or exceeds safety limit", "usedSize", summary.UsedSize, "totalSize", summary.TotalSize, "limit", maxFlashUsedSize)
		o.LED.SetState(led.Error)
		setFailure("flash_unsupported", "FC flash size is invalid or exceeds the safe limit (128 MB).")
		r := ResultError
		return nil, &r
	}

	if summary.UsedSize == 0 {
		slog.Info("flash is empty — nothing to sync")
		o.LED.SetState(led.Done)
		SetStatus("empty", 0, "Flash already empty — nothing to sync.")
		r := ResultAlreadyEmpty
		return nil, &r
	}

	return summary, nil
}

// checkStorageAndPrepare validates free space, cleans up if needed, and creates
// the session directory and stream writer (Steps 4–5).
func (o *Orchestrator) checkStorageAndPrepare(fcInfo *fc.FCInfo, usedSize uint32) (string, *storage.StreamWriter, *SyncResult) {
	cfg := o.Config
	storagePath := cfg.StoragePath
	if err := os.MkdirAll(storagePath, 0o755); err != nil {
		slog.Error("failed to create storage dir", "error", err)
		o.LED.SetState(led.Error)
		setFailure("storage_failed", "Could not create the storage directory.")
		r := ResultError
		return "", nil, &r
	}

	requiredBytes := int64(usedSize) + int64(cfg.MinFreeSpaceMB)*1024*1024
	requiredMB := float64(requiredBytes) / (1024 * 1024)
	freeMB := o.FreeMB
	if freeMB == nil {
		freeMB = util.FreeMB
	}
	availableMB, err := freeMB(storagePath)
	if err != nil {
		slog.Error("failed to check free space", "error", err)
		o.LED.SetState(led.Error)
		setFailure("storage_failed", "Could not check available storage space.")
		r := ResultError
		return "", nil, &r
	}
	slog.Info("storage check", "requiredMB", requiredMB, "availableMB", availableMB)

	if availableMB < requiredMB && cfg.StoragePressureCleanup {
		SetStatus("querying", 0, "Storage is tight, cleaning up the oldest sessions first.")
		if StatusError() != nil {
			r := ResultError
			return "", nil, &r
		}
		deleted, err := storage.CleanupOldestSessions(storagePath, requiredBytes)
		if len(deleted) > 0 {
			slog.Info("removed sessions during storage cleanup", "deleted_sessions", len(deleted))
		}
		if err != nil {
			slog.Error("storage cleanup failed", "error", err)
			o.LED.SetState(led.Error)
			setFailure("storage_failed", "Could not safely reclaim or verify free space after storage cleanup.")
			r := ResultError
			return "", nil, &r
		}
		availableMB, err = freeMB(storagePath)
		if err != nil {
			slog.Error("failed to check free space after cleanup", "error", err)
			o.LED.SetState(led.Error)
			setFailure("storage_failed", "Could not check available storage space after cleanup.")
			r := ResultError
			return "", nil, &r
		}
		slog.Info("storage after cleanup", "availableMB", availableMB)
	}

	if availableMB < requiredMB {
		slog.Error("insufficient Pi storage", "availableMB", availableMB, "requiredMB", requiredMB)
		o.LED.SetState(led.Error)
		setFailure("storage_full", "Not enough free space on the Pi SD card to copy this log safely.")
		r := ResultError
		return "", nil, &r
	}

	// --- Step 5: Prepare output ---
	slog.Info("step 5: preparing output directory")
	storageInfo := fcInfoToStorage(fcInfo)
	sessionDir, err := storage.MakeSessionDir(storagePath, storageInfo)
	if err != nil {
		slog.Error("failed to create session dir", "error", err)
		o.LED.SetState(led.Error)
		setFailure("storage_failed", "Could not create the output directory.")
		r := ResultError
		return "", nil, &r
	}

	writer, err := storage.NewSessionWriter(storagePath, sessionDir)
	if err != nil {
		slog.Error("failed to create stream writer", "error", err)
		o.LED.SetState(led.Error)
		setFailure("storage_failed", "Could not open the output file for writing.")
		r := ResultError
		return "", nil, &r
	}

	return sessionDir, writer, nil
}

// readFlash keeps one request outstanding, accepting short valid responses but
// never zero, oversized or out-of-order data as successful completion.
func (o *Orchestrator) readFlash(client *msp.Client, writer *storage.StreamWriter, usedSize uint32, deadline time.Time) (result *SyncResult) {
	fail := func(code, message string) *SyncResult {
		o.LED.SetState(led.Error)
		setFailure(code, message)
		r := ResultError
		return &r
	}
	defer func() {
		if r := recover(); r != nil {
			slog.Error("panic during flash read", "panic_type", fmt.Sprintf("%T", r))
			result = fail("copy_failed", "Unexpected error while copying flash data.")
		}
		if result != nil {
			_ = writer.KeepPartial()
		}
	}()
	var address uint32
	start := time.Now()
	var metrics readMetrics
	defer metrics.log(start)
	watchdog := o.watchSerial(client, earlier(deadline, start.Add(maxCopyStall)))
	defer watchdog.timer.Stop()
	expired := func() *SyncResult {
		return fail("copy_failed", "Copy stalled or exceeded its time limit. FC flash kept untouched.")
	}
	for address < usedSize {
		if StatusError() != nil {
			return fail("status_unavailable", "Shared status failed; FC flash kept untouched.")
		}
		if !time.Now().Before(watchdog.deadline) {
			return expired()
		}
		size := uint32(o.Config.FlashChunkSize)
		if remaining := usedSize - address; remaining < size {
			size = remaining
		}
		var data []byte
		accepted := false
		for attempt := 1; attempt <= maxConsecutiveErrors; attempt++ {
			if !time.Now().Before(watchdog.deadline) {
				return expired()
			}
			metrics.attempts++
			if attempt > 1 {
				metrics.retries++
			}
			requestStarted := time.Now()
			client.FlushFrames(msp.MSPDataflashRead)
			if err := client.SendFlashReadRequest(address, uint16(size), o.Config.FlashReadCompression); err != nil {
				metrics.record(requestStarted, 0, size, false)
				slog.Error("flash request write failed", "offset", address, "error", err)
				return fail("copy_failed", "Could not send flash request; FC flash kept untouched.")
			}
			replyAddress, reply, err := client.ReceiveFlashReadResponse()
			valid := err == nil && replyAddress == address && len(reply) > 0 && uint32(len(reply)) <= size
			metrics.record(requestStarted, len(reply), size, valid)
			if !time.Now().Before(watchdog.deadline) {
				return expired()
			}
			if valid {
				data, accepted = reply, true
				break
			}
			slog.Warn("flash response rejected", "offset", address, "attempt", attempt, "reply_offset", replyAddress, "reply_bytes", len(reply), "error", err)
		}
		if !accepted {
			return fail("copy_failed", "FC read failed; incomplete copy retained as .partial and FC flash kept untouched.")
		}
		if n, err := writer.Write(data); err != nil || n != len(data) {
			if err == nil {
				err = io.ErrShortWrite
			}
			slog.Error("saving flash data failed", "error", err)
			return fail("storage_failed", "Storage write failed; FC flash kept untouched.")
		}
		if !watchdog.advance(earlier(deadline, time.Now().Add(maxCopyStall))) {
			return expired()
		}
		address += uint32(len(data))
		progress := int(uint64(address) * 100 / uint64(usedSize))
		elapsed := max(time.Since(start), time.Nanosecond).Seconds()
		speed := float64(address) / elapsed
		eta := int(float64(usedSize-address) / speed)
		SetStatusSync("syncing", progress, "Copying blackbox flash to the Pi SD card.", address, usedSize, speed, eta)
		if address%(uint32(o.Config.FlashChunkSize)*64) < uint32(o.Config.FlashChunkSize) {
			slog.Debug("flash read progress", "copied", address, "total", usedSize, "percent", progress)
		}
	}
	flushStarted := time.Now()
	err := writer.Close()
	metrics.flush = time.Since(flushStarted)
	if err != nil {
		slog.Error("finalizing saved data failed", "error", err)
		return fail("storage_failed", "Could not flush saved data; FC flash kept untouched.")
	}
	if !watchdog.timer.Stop() || !time.Now().Before(watchdog.deadline) {
		return expired()
	}
	if StatusError() != nil {
		return fail("status_unavailable", "Shared status failed; FC flash kept untouched.")
	}
	slog.Info("flash read complete", "bytes_written", writer.BytesWritten())
	return nil
}

// verifyIntegrity checks file size and SHA-256 (Step 7).
func (o *Orchestrator) verifyIntegrity(writer *storage.StreamWriter, usedSize uint32) (string, *SyncResult) {
	if writer.BytesWritten() != int64(usedSize) {
		slog.Warn("size mismatch", "written", writer.BytesWritten(), "expected", usedSize)
		o.LED.SetState(led.Error)
		setFailure("verification_failed", "The copied file size did not match the FC flash size.")
		r := ResultError
		return "", &r
	}

	match, fileSHA256, err := writer.VerifyAgainstFile()
	if err != nil {
		slog.Error("SHA-256 verification error", "error", err)
		o.LED.SetState(led.Error)
		setFailure("verification_failed", "Could not verify the copied file integrity.")
		r := ResultError
		return "", &r
	}
	if !match {
		slog.Error("SHA-256 verification failed — NOT erasing FC flash")
		o.LED.SetState(led.Error)
		setFailure("verification_failed", "Verification failed, so the FC flash was left untouched.")
		r := ResultError
		return "", &r
	}

	slog.Info("integrity OK", "sha256", fileSHA256)
	return fileSHA256, nil
}

// waitForErase sends the erase command and polls until flash is empty or timeout.
func (o *Orchestrator) waitForErase(watchdog *serialWatchdog, totalSize uint32) bool {
	// Keep the publication deadline in force through dispatch. Only an
	// on-time command can use the separate erase budget for confirmation.
	client := watchdog.client
	deadline := time.Now().Add(time.Duration(o.Config.EraseTimeoutSec) * time.Second)
	if totalSize == 0 || StatusError() != nil || !watchdog.advance(earlier(watchdog.deadline, deadline)) {
		return false
	}
	if err := client.EraseFlash(); err != nil {
		slog.Error("failed to send erase command", "error", err)
		return false
	}

	if !watchdog.advance(deadline) {
		return false
	}
	for time.Now().Before(deadline) {
		summary, err := client.GetDataflashSummary()
		if err != nil {
			slog.Warn("error polling flash summary during erase", "error", err)
		} else if summary.Supported && summary.Ready && summary.TotalSize == totalSize && summary.UsedSize == 0 && time.Now().Before(deadline) {
			return watchdog.timer.Stop() && time.Now().Before(deadline)
		}
		pause := time.Until(deadline)
		if pause <= 0 {
			break
		}
		if pause > erasePollInterval {
			pause = erasePollInterval
		}
		time.Sleep(pause)
	}
	return false
}

// fcInfoToStorage converts fc.FCInfo to storage.FCInfo to avoid circular imports.
func fcInfoToStorage(info *fc.FCInfo) *storage.FCInfo {
	return &storage.FCInfo{
		APIMajor:        info.APIMajor,
		APIMinor:        info.APIMinor,
		Variant:         info.Variant,
		FirmwareVersion: info.FirmwareVersion,
		UID:             info.UID,
		BlackboxDevice:  info.BlackboxDevice,
	}
}

// secondsSince returns elapsed seconds since t, rounded to milliseconds.
func secondsSince(t time.Time) float64 {
	d := time.Since(t).Seconds()
	return float64(int(d*1000)) / 1000
}

// Ensure msp.Client satisfies fc.MSPClient at compile time.
var _ fc.MSPClient = (*msp.Client)(nil)

// Ensure common error types are usable with errors.As.
var (
	_ error = (*fc.DetectionError)(nil)
	_ error = (*fc.NotSupportedError)(nil)
	_ error = (*fc.SDCardError)(nil)
	_ error = (*msp.Error)(nil)
	_ error = (*msp.TimeoutError)(nil)
)
