package storage

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/proeugene/logfalcon/internal/jsoncheck"
	"github.com/proeugene/logfalcon/internal/util"
)

const (
	ManifestFilename = "manifest.json"
	RawFlashFilename = "raw_flash.bbl"
)

// FCInfo mirrors fc.FCInfo to avoid circular imports.
type FCInfo struct {
	FlashTotalBytes uint32
	APIMajor        int
	APIMinor        int
	Variant         string // "BTFL" or "INAV"
	UID             string // hex string
	FirmwareVersion string
	BlackboxDevice  int
}

// Manifest describes a single download session persisted as manifest.json.
type Manifest struct {
	Version                int                `json:"version"`
	CreatedUTC             string             `json:"created_utc"`
	FC                     ManifestFC         `json:"fc"`
	File                   ManifestFile       `json:"file"`
	ControllerDataRetained bool               `json:"controller_data_retained,omitempty"`
	EraseAttempted         bool               `json:"erase_attempted"`
	EraseCompleted         bool               `json:"erase_completed"`
	Timing                 map[string]float64 `json:"timing,omitempty"`
	Recordings             []RecordingHeader  `json:"recordings,omitempty"`
}

// Reject ambiguous JSON before using its fields to report controller outcomes.
type checkedManifest struct{ Manifest }

func (m *checkedManifest) UnmarshalJSON(data []byte) error {
	if !jsoncheck.Manifest(data) || string(data) == "null" {
		return ErrUnpublishedSession
	}
	return json.Unmarshal(data, &m.Manifest)
}

// ManifestFC holds flight-controller metadata inside a manifest.
type ManifestFC struct {
	FlashTotalBytes FlashCapacity `json:"flash_total_bytes,omitempty"`
	Variant         string        `json:"variant"`
	UID             string        `json:"uid"`
	APIVersion      string        `json:"api_version"`
	FirmwareVersion string        `json:"firmware_version,omitempty"`
	BlackboxDevice  int           `json:"blackbox_device"`
}

// ManifestFile holds file metadata inside a manifest.
type ManifestFile struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// Session represents a single download session discovered on disk.
type Session struct {
	SessionID             string              `json:"session_id"`
	FCDir                 string              `json:"fc_dir"`
	SessionDir            string              `json:"session_dir"`
	Path                  string              `json:"path"`
	BBLPath               *string             `json:"bbl_path"`
	Manifest              *Manifest           `json:"manifest"`
	Annotation            RecordingAnnotation `json:"annotation"`
	Nickname              string              `json:"nickname,omitempty"`
	AnnotationUnavailable bool                `json:"annotation_unavailable,omitempty"`
}

// atomicJSONWrite writes data as indented JSON to a temporary file,
// fsyncs it to durable storage, then atomically renames over the target
// path so that a power loss never leaves a partially-written manifest.
func atomicJSONWrite(root *os.Root, name string, data any) error {
	b, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	token := make([]byte, 12)
	if _, err = rand.Read(token); err != nil {
		return err
	}
	tmp := ".manifest-" + hex.EncodeToString(token)
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	defer func() { _ = root.Remove(tmp); _ = f.Close() }()
	if _, err = f.Write(b); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = root.Rename(tmp, name); err != nil {
		return err
	}
	d, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}

func controllerDirectory(variant, uid string) string {
	if uid == "" {
		uid = "unknown"
	}
	return fmt.Sprintf("fc_%s_uid-%s", variant, uid[:min(len(uid), 8)])
}

// MakeSessionDir creates a timestamped session directory under its controller.
func MakeSessionDir(root string, info *FCInfo) (string, error) {
	name := controllerDirectory(info.Variant, info.UID)
	if filepath.Base(name) != name || strings.ContainsAny(name, `/\:`) {
		return "", fmt.Errorf("invalid controller directory")
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer func() { _ = r.Close() }()
	if err = r.Mkdir(name, 0755); err != nil && !os.IsExist(err) {
		return "", err
	}
	st, err := r.Lstat(name)
	if err != nil || !st.IsDir() {
		return "", fmt.Errorf("controller directory must be real")
	}
	fcRoot, err := r.OpenRoot(name)
	if err != nil {
		return "", err
	}
	defer func() { _ = fcRoot.Close() }()
	token := make([]byte, 12)
	if _, err = rand.Read(token); err != nil {
		return "", err
	}
	sessionName := time.Now().UTC().Format("2006-01-02_150405") + "-" + hex.EncodeToString(token)
	if err = fcRoot.Mkdir(sessionName, 0755); err != nil {
		return "", err
	}
	for _, handle := range []*os.Root{fcRoot, r} {
		d, err := handle.Open(".")
		if err != nil {
			return "", err
		}
		err = d.Sync()
		_ = d.Close()
		if err != nil {
			return "", err
		}
	}
	sessionDir := filepath.Join(root, name, sessionName)
	return sessionDir, nil
}

// WriteManifest writes manifest.json to the session directory.
func WriteManifest(storagePath, dir string, info *FCInfo, sha256hex string, usedSize int64,
	eraseCompleted, eraseAttempted bool, timing map[string]float64, recordings ...[]RecordingHeader) error {

	m := Manifest{
		Version:    1,
		CreatedUTC: time.Now().UTC().Format(time.RFC3339),
		FC: ManifestFC{
			FlashTotalBytes: FlashCapacity(info.FlashTotalBytes),
			Variant:         info.Variant,
			FirmwareVersion: info.FirmwareVersion,
			UID:             info.UID,
			APIVersion:      fmt.Sprintf("%d.%d", info.APIMajor, info.APIMinor),
			BlackboxDevice:  info.BlackboxDevice,
		},
		File: ManifestFile{
			Name:   RawFlashFilename,
			SHA256: sha256hex,
			Bytes:  usedSize,
		},
		EraseAttempted: eraseAttempted,
		EraseCompleted: eraseCompleted,
		Timing:         timing,
	}
	if len(recordings) > 0 {
		// Preserve the original manifest footprint. Channel evidence belongs
		// to the independently published, advisory capture check.
		m.Recordings = make([]RecordingHeader, len(recordings[0]))
		for i, r := range recordings[0] {
			r.Gyro = nil
			m.Recordings[i] = r
		}
	}
	session, err := openSessionPath(storagePath, dir)
	if err != nil {
		return err
	}
	defer func() { _ = session.Close() }()
	return atomicJSONWrite(session, ManifestFilename, m)
}

// UpdateManifestErase updates erase fields in an existing manifest.
func UpdateManifestErase(storagePath, dir string, eraseCompleted bool, timing map[string]float64) error {
	session, err := openSessionPath(storagePath, dir)
	if err != nil {
		return err
	}
	defer func() { _ = session.Close() }()
	var m checkedManifest
	if err := readCaptureJSON(session, ManifestFilename, 1<<20, &m); err != nil {
		return fmt.Errorf("read manifest: %w", err)
	}
	m.ControllerDataRetained = false
	m.EraseAttempted = true
	m.EraseCompleted = eraseCompleted
	if timing != nil {
		m.Timing = timing
	}
	return atomicJSONWrite(session, ManifestFilename, m)
}

// CountSessions uses the same definition as ListSessions (a readable manifest,
// even when raw data or notes are unavailable). No ordering or file checks are
// needed. Only one directory batch and one decoded manifest are live at once.
func CountSessions(path string) (int, error) {
	root, err := os.OpenRoot(path)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer func() { _ = root.Close() }()
	count := 0
	err = visitDirectories(root, func(fc string) {
		controller, err := root.OpenRoot(fc)
		if err != nil {
			return
		}
		defer func() { _ = controller.Close() }()
		_ = visitDirectories(controller, func(dir string) {
			if _, err := ReadManifest(path, fc+"/"+dir); err == nil {
				count++
			}
		})
	})
	return count, err
}

func visitDirectories(root *os.Root, visit func(string)) error {
	d, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	for {
		entries, err := d.ReadDir(64)
		for _, entry := range entries {
			if entry.IsDir() {
				visit(entry.Name())
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// ListSessions returns all sessions for cleanup and the legacy JSON API.
func ListSessions(root string) ([]*Session, error) {
	rows, _, err := ListSessionsPage(root, "", false, 0)
	return rows, err
}

// ListSessionsPage orders directory names first and opens metadata only until
// the page and one lookahead are filled. The exclusive anchor need not still
// exist. It is compared as data and never opened as a path.
func ListSessionsPage(root, anchor string, newer bool, limit int) ([]*Session, bool, error) {
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read root dir: %w", err)
	}
	type candidate struct{ fc, name string }
	var candidates []candidate
	for _, fc := range entries {
		if !fc.IsDir() {
			continue
		}
		dirs, err := os.ReadDir(filepath.Join(root, fc.Name()))
		if err != nil {
			continue
		}
		for _, d := range dirs {
			if d.IsDir() {
				candidates = append(candidates, candidate{fc.Name(), d.Name()})
			}
		}
	}
	// Newest timestamp first, then controller name for deterministic ties.
	less := func(a, b candidate) bool { return a.name > b.name || a.name == b.name && a.fc < b.fc }
	sort.Slice(candidates, func(i, j int) bool { return less(candidates[i], candidates[j]) })
	if newer {
		slices.Reverse(candidates)
	}
	fc, name, _ := strings.Cut(anchor, "/")
	boundary := candidate{fc, name}
	var rows []*Session
	more := false
	for _, c := range candidates {
		if anchor != "" && ((newer && !less(c, boundary)) || (!newer && !less(boundary, c))) {
			continue
		}
		row := loadSession(root, c.fc, c.name)
		if row == nil {
			continue
		}
		if limit > 0 && len(rows) == limit {
			more = true
			break
		}
		rows = append(rows, row)
	}
	if newer {
		slices.Reverse(rows)
	}
	return rows, more, nil
}

func loadSession(root, fcDirName, sessDirName string) *Session {
	id := fcDirName + "/" + sessDirName
	sessDirPath := filepath.Join(root, fcDirName, sessDirName)
	session, err := SessionRoot(root, id)
	if err != nil {
		return nil
	}
	var m checkedManifest
	err = readCaptureJSON(session, ManifestFilename, 1<<20, &m)
	_ = session.Close()
	if err != nil {
		return nil
	}
	bblPath := filepath.Join(sessDirPath, RawFlashFilename)
	var bblPtr *string
	if f, err := OpenSessionFile(root, id, RawFlashFilename); err == nil {
		if st, err := f.Stat(); err == nil && st.Size() == m.File.Bytes {
			bblPtr = &bblPath
		}
		_ = f.Close()
	}

	notes, notesErr := ReadRecordingAnnotation(root, id)
	controller, controllerErr := ReadControllerAnnotation(root, id)
	if notesErr != nil {
		notes = RecordingAnnotation{}
	}
	if controllerErr != nil {
		controller = ControllerAnnotation{}
	}
	return &Session{
		Annotation:            notes,
		Nickname:              controller.Nickname,
		AnnotationUnavailable: notesErr != nil || controllerErr != nil,
		SessionID:             id,
		FCDir:                 fcDirName,
		SessionDir:            sessDirName,
		Path:                  sessDirPath,
		BBLPath:               bblPtr,
		Manifest:              &m.Manifest,
	}
}

func (m *Manifest) publishedFor(fc string) bool {
	return m.Version == 1 && m.File.Bytes > 0 && m.File.Name == RawFlashFilename && lowerHex(m.File.SHA256, sha256.Size) && fc == controllerDirectory(m.FC.Variant, m.FC.UID)
}

// CleanupOldestSessions deletes oldest eligible sessions only when their
// estimated recoverable space can cover the reserve. Returns deleted IDs.
func CleanupOldestSessions(root string, requiredFreeBytes int64) ([]string, error) {
	return cleanupOldestSessions(root, requiredFreeBytes, util.FreeBytes)
}

func cleanupOldestSessions(root string, requiredFreeBytes int64, freeBytes func(string) (int64, error)) ([]string, error) {
	if requiredFreeBytes <= 0 {
		return nil, nil
	}
	readFree := func() (int64, error) {
		free, err := freeBytes(root)
		if err != nil {
			return 0, fmt.Errorf("check free space: %w", err)
		}
		if free < 0 {
			return 0, fmt.Errorf("invalid available storage space")
		}
		return free, nil
	}
	free, err := readFree()
	if err != nil || free >= requiredFreeBytes {
		return nil, err
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	device := uint64(info.Sys().(*syscall.Stat_t).Dev)
	sessions, err := ListSessions(root)
	if err != nil {
		return nil, err
	}
	type candidate struct {
		id    string
		bytes int64
	}
	var candidates []candidate
	var remaining int64
	for _, session := range slices.Backward(sessions) {
		if session.BBLPath == nil || !session.Manifest.publishedFor(session.FCDir) {
			continue
		}
		err := withReclaimableSession(root, session.SessionID, device, func(_, _ *os.Root, bytes int64) error {
			if remaining > math.MaxInt64-bytes {
				return fmt.Errorf("cleanup estimate exceeds supported range")
			}
			remaining += bytes
			candidates = append(candidates, candidate{session.SessionID, bytes})
			return nil
		})
		if err != nil && !cleanupCandidateUnavailable(err) {
			return nil, fmt.Errorf("assess session %s: %w", session.SessionID, err)
		}
	}

	free, err = readFree()
	if err != nil {
		return nil, err
	}
	var deleted []string
	for _, c := range candidates {
		if free >= requiredFreeBytes || remaining < requiredFreeBytes-free {
			break
		}
		remaining -= c.bytes
		// Recheck eligibility under the same locks used to remove the session.
		attemptedRemoval := false
		err := withReclaimableSession(root, c.id, device, func(root, session *os.Root, bytes int64) error {
			if c.bytes != bytes {
				return ErrUnpublishedSession
			}
			attemptedRemoval = true
			return removeSession(root, session, c.id)
		})
		if !attemptedRemoval && cleanupCandidateUnavailable(err) {
			continue
		}
		if err != nil {
			return deleted, fmt.Errorf("remove session %s: %w", c.id, err)
		}
		deleted = append(deleted, c.id)
		after, err := readFree()
		if err != nil {
			return deleted, err
		}
		// A snapshot, an untracked reader, or concurrent pressure can prevent
		// deletion from freeing the expected blocks. Stop before losing more.
		if after < requiredFreeBytes && after-free < c.bytes {
			return deleted, fmt.Errorf("removed session %s without the expected increase in free space", c.id)
		}
		free = after
	}
	return deleted, nil
}

func cleanupCandidateUnavailable(err error) bool {
	return errors.Is(err, ErrUnpublishedSession) || errors.Is(err, ErrSessionBusy) || errors.Is(err, os.ErrNotExist)
}

// RecordRetained records an explicit non-destructive outcome. Old manifests
// without this field remain "No erase recorded", rather than implying proof.
func RecordRetained(storagePath, dir string) error {
	session, err := openSessionPath(storagePath, dir)
	if err != nil {
		return err
	}
	defer func() { _ = session.Close() }()
	var m checkedManifest
	if err := readCaptureJSON(session, ManifestFilename, 1<<20, &m); err != nil {
		return err
	}
	if m.EraseAttempted || m.EraseCompleted {
		return fmt.Errorf("cannot record retention after an erase attempt")
	}
	m.ControllerDataRetained = true
	return atomicJSONWrite(session, ManifestFilename, m)
}

// FlashCapacity is the controller's pre-copy total in bytes. Zero is unknown.
// Invalid optional metadata must not prevent reading a legacy manifest.
type FlashCapacity uint32

func (c *FlashCapacity) UnmarshalJSON(data []byte) error {
	var total uint32
	if err := json.Unmarshal(data, &total); err != nil {
		total = 0
	}
	*c = FlashCapacity(total)
	return nil
}
