package storage

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func testFCInfo() *FCInfo {
	return &FCInfo{
		APIMajor:       1,
		APIMinor:       46,
		Variant:        "BTFL",
		UID:            "abc1234567890def",
		BlackboxDevice: 1,
	}
}

func TestMakeSessionDir(t *testing.T) {
	root := t.TempDir()
	info := testFCInfo()

	dir, err := MakeSessionDir(root, info)
	if err != nil {
		t.Fatalf("MakeSessionDir: %v", err)
	}

	// Verify the path is under root.
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		t.Fatalf("Rel: %v", err)
	}

	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 2 {
		t.Fatalf("expected 2 path components, got %d: %v", len(parts), parts)
	}

	// FC directory: fc_BTFL_uid-abc12345
	if !strings.HasPrefix(parts[0], "fc_BTFL_uid-abc12345") {
		t.Errorf("fc dir = %q, want prefix fc_BTFL_uid-abc12345", parts[0])
	}

	// Session directory: YYYY-MM-DD_HHMMSS
	today := time.Now().UTC().Format("2006-01-02")
	if !strings.HasPrefix(parts[1], today) {
		t.Errorf("session dir = %q, want prefix %s", parts[1], today)
	}

	// Verify the directory exists.
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if !fi.IsDir() {
		t.Fatal("expected directory")
	}
}

func TestWriteManifest(t *testing.T) {
	root := t.TempDir()
	info := testFCInfo()

	dir, err := MakeSessionDir(root, info)
	if err != nil {
		t.Fatalf("MakeSessionDir: %v", err)
	}

	timing := map[string]float64{"download_s": 12.5, "erase_s": 3.2}
	err = WriteManifest(root, dir, info, "deadbeef01234567", 1024*1024, false, false, timing)
	if err != nil {
		t.Fatalf("WriteManifest: %v", err)
	}

	// Read back.
	data, err := os.ReadFile(filepath.Join(dir, ManifestFilename))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	if m.Version != 1 {
		t.Errorf("version = %d, want 1", m.Version)
	}
	if m.FC.Variant != "BTFL" {
		t.Errorf("variant = %q, want BTFL", m.FC.Variant)
	}
	if m.FC.UID != "abc1234567890def" {
		t.Errorf("uid = %q, want abc1234567890def", m.FC.UID)
	}
	if m.FC.APIVersion != "1.46" {
		t.Errorf("api_version = %q, want 1.46", m.FC.APIVersion)
	}
	if m.FC.BlackboxDevice != 1 {
		t.Errorf("blackbox_device = %d, want 1", m.FC.BlackboxDevice)
	}
	if m.File.Name != RawFlashFilename {
		t.Errorf("file name = %q, want %s", m.File.Name, RawFlashFilename)
	}
	if m.File.SHA256 != "deadbeef01234567" {
		t.Errorf("sha256 = %q, want deadbeef01234567", m.File.SHA256)
	}
	if m.File.Bytes != 1024*1024 {
		t.Errorf("bytes = %d, want %d", m.File.Bytes, 1024*1024)
	}
	if m.EraseAttempted {
		t.Error("erase_attempted should be false")
	}
	if m.EraseCompleted {
		t.Error("erase_completed should be false")
	}
	if m.Timing["download_s"] != 12.5 {
		t.Errorf("timing download_s = %v, want 12.5", m.Timing["download_s"])
	}
}

func TestUpdateManifestErase(t *testing.T) {
	root := t.TempDir()
	info := testFCInfo()

	dir, err := MakeSessionDir(root, info)
	if err != nil {
		t.Fatalf("MakeSessionDir: %v", err)
	}

	// Write initial manifest.
	err = WriteManifest(root, dir, info, "aabbccdd", 512, false, false, nil)
	if err != nil {
		t.Fatalf("WriteManifest: %v", err)
	}

	// Update erase fields.
	timing := map[string]float64{"erase_s": 5.1}
	err = UpdateManifestErase(root, dir, true, timing)
	if err != nil {
		t.Fatalf("UpdateManifestErase: %v", err)
	}

	// Read back.
	data, err := os.ReadFile(filepath.Join(dir, ManifestFilename))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	if !m.EraseAttempted {
		t.Error("erase_attempted should be true")
	}
	if !m.EraseCompleted {
		t.Error("erase_completed should be true")
	}
	if m.Timing["erase_s"] != 5.1 {
		t.Errorf("timing erase_s = %v, want 5.1", m.Timing["erase_s"])
	}
	// Original fields should be preserved.
	if m.File.SHA256 != "aabbccdd" {
		t.Errorf("sha256 = %q, want aabbccdd", m.File.SHA256)
	}
}

func TestListSessions(t *testing.T) {
	root := t.TempDir()
	info := testFCInfo()

	// Build deterministic session dirs manually.
	uidShort := info.UID[:8]
	fcDirName := "fc_" + info.Variant + "_uid-" + uidShort
	fcDir := filepath.Join(root, fcDirName)
	timestamps := []string{"2024-06-01_100000", "2024-06-02_120000", "2024-06-03_140000"}
	for i, ts := range timestamps {
		d := filepath.Join(fcDir, ts)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		err := WriteManifest(root, d, info, "hash"+string(rune('0'+i)), int64(i*100), false, false, nil)
		if err != nil {
			t.Fatalf("WriteManifest: %v", err)
		}
	}

	sessions, err := ListSessions(root)
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}

	if len(sessions) != 3 {
		t.Fatalf("got %d sessions, want 3", len(sessions))
	}

	// Newest first.
	if !strings.Contains(sessions[0].SessionDir, "2024-06-03") {
		t.Errorf("first session = %q, want newest (2024-06-03)", sessions[0].SessionDir)
	}
	if !strings.Contains(sessions[2].SessionDir, "2024-06-01") {
		t.Errorf("last session = %q, want oldest (2024-06-01)", sessions[2].SessionDir)
	}

	// BBLPath should be nil (no .bbl file created).
	for _, s := range sessions {
		if s.BBLPath != nil {
			t.Errorf("session %s: bbl_path should be nil, got %v", s.SessionID, *s.BBLPath)
		}
	}
}

func TestListSessionsEmpty(t *testing.T) {
	root := t.TempDir()
	sessions, err := ListSessions(root)
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 0 {
		t.Errorf("got %d sessions, want 0", len(sessions))
	}
}

func TestCleanupNotNeeded(t *testing.T) {
	root := t.TempDir()
	info := testFCInfo()

	// Create a session.
	dir, err := MakeSessionDir(root, info)
	if err != nil {
		t.Fatalf("MakeSessionDir: %v", err)
	}
	err = WriteManifest(root, dir, info, "abcd", 256, false, false, nil)
	if err != nil {
		t.Fatalf("WriteManifest: %v", err)
	}

	// Request 1 byte free — should already be satisfied, nothing deleted.
	deleted, err := CleanupOldestSessions(root, 1)
	if err != nil {
		t.Fatalf("CleanupOldestSessions: %v", err)
	}
	if len(deleted) != 0 {
		t.Errorf("deleted %v, expected nothing", deleted)
	}

	// Session should still exist.
	sessions, err := ListSessions(root)
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 1 {
		t.Errorf("got %d sessions, want 1", len(sessions))
	}
}

func makeCleanupFixture(t *testing.T) (root, controller string, data []byte, save func(name string) string) {
	t.Helper()
	root = t.TempDir()
	info := testFCInfo()
	dir, err := MakeSessionDir(root, info)
	if err != nil {
		t.Fatal(err)
	}
	controller = filepath.Dir(dir)
	data = bytes.Repeat([]byte{42}, 8192)
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	save = func(name string) string {
		t.Helper()
		dir := filepath.Join(controller, name)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, RawFlashFilename), data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := WriteManifest(root, dir, info, hash, int64(len(data)), false, false, nil); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	return root, controller, data, save
}

func TestCleanupOnlyRemovesPublishedRecordings(t *testing.T) {
	root, controller, data, save := makeCleanupFixture(t)
	old := save("2024-06-01_100000")
	newer := save("2024-06-02_100000")
	truncated := save("2024-05-01_100000")
	unexpected := save("2024-05-02_100000")
	busy := save("2024-05-03_100000")
	downloading := save("2024-05-04_100000")
	linked := save("2024-05-05_100000")
	sparse := save("2024-05-06_100000")
	partial := filepath.Join(controller, "2024-05-07_100000")
	unrelated := filepath.Join(root, "photos", "holiday")
	write := func(dir, name string, b []byte) {
		t.Helper()
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(unrelated, "original.jpg", data)
	write(partial, RawFlashFilename+".partial", data)
	write(truncated, RawFlashFilename, data[:1])
	write(unexpected, "keep.txt", data)
	if err := os.Link(filepath.Join(linked, RawFlashFilename), filepath.Join(root, "keep.bbl")); err != nil {
		t.Fatal(err)
	}
	empty, err := os.OpenFile(filepath.Join(sparse, RawFlashFilename), os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := empty.Truncate(int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if err := empty.Close(); err != nil {
		t.Fatal(err)
	}
	lock, err := os.Open(busy)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	log, err := OpenSessionFile(root, filepath.ToSlash(filepath.Join(filepath.Base(controller), filepath.Base(downloading))), RawFlashFilename)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()

	if deleted, err := CleanupOldestSessions(root, math.MaxInt64); err != nil || len(deleted) != 0 {
		t.Fatalf("impossible reserve removed recordings: %v, %v", deleted, err)
	}
	available := func(string) (int64, error) {
		var free int64
		for _, dir := range []string{old, newer, truncated, unexpected, busy, downloading, linked, sparse} {
			if _, err := os.Stat(dir); os.IsNotExist(err) {
				free += int64(len(data))
			}
		}
		return free, nil
	}
	if deleted, err := cleanupOldestSessions(root, 2*int64(len(data))+1, available); err != nil || len(deleted) != 0 {
		t.Fatalf("ineligible sessions counted toward reclaimable space: %v, %v", deleted, err)
	}
	deleted, err := cleanupOldestSessions(root, int64(len(data))+1, available)
	if err != nil || len(deleted) != 2 || filepath.Join(root, deleted[0]) != old || filepath.Join(root, deleted[1]) != newer {
		t.Fatalf("expected only two eligible recordings, oldest first: removed %v, %v", deleted, err)
	}
	for _, file := range []string{
		filepath.Join(unrelated, "original.jpg"),
		filepath.Join(partial, RawFlashFilename+".partial"),
		filepath.Join(truncated, RawFlashFilename),
		filepath.Join(unexpected, "keep.txt"),
		filepath.Join(busy, RawFlashFilename),
		filepath.Join(downloading, RawFlashFilename),
		filepath.Join(linked, RawFlashFilename),
		filepath.Join(sparse, RawFlashFilename),
	} {
		if _, err := os.Stat(file); err != nil {
			t.Fatalf("cleanup lost %s: %v", file, err)
		}
	}
}

func TestCleanupStopsWhenSpaceCannotBeVerified(t *testing.T) {
	for _, tc := range []struct {
		name        string
		freeFailure int
		wantDeleted int
	}{
		{"initial read fails", 1, 0},
		{"preflight recheck fails", 2, 0},
		{"post-deletion check fails", 3, 1},
		{"deletion does not make space available", 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, _, data, save := makeCleanupFixture(t)
			save("2024-06-01_100000")
			newer := save("2024-06-02_100000")
			calls := 0
			deleted, err := cleanupOldestSessions(root, int64(len(data))+1, func(string) (int64, error) {
				calls++
				if calls == tc.freeFailure {
					return 0, errors.New("injected free-space check failure")
				}
				return 0, nil
			})
			if err == nil || len(deleted) != tc.wantDeleted {
				t.Fatalf("deleted %v, error %v, free-space reads %d", deleted, err, calls)
			}
			if _, err := os.Stat(filepath.Join(newer, RawFlashFilename)); err != nil {
				t.Fatalf("cleanup lost a recording after a failed free-space check: %v", err)
			}
		})
	}
}

func TestAtomicWriteNoTempFileLeak(t *testing.T) {
	root := t.TempDir()
	info := testFCInfo()

	dir, err := MakeSessionDir(root, info)
	if err != nil {
		t.Fatalf("MakeSessionDir: %v", err)
	}

	err = WriteManifest(root, dir, info, "feedc0ffee", 512, false, false, nil)
	if err != nil {
		t.Fatalf("WriteManifest: %v", err)
	}

	manifestPath := filepath.Join(dir, ManifestFilename)
	tmpPath := manifestPath + ".tmp"

	// Manifest must exist.
	if _, err := os.Stat(manifestPath); os.IsNotExist(err) {
		t.Fatal("manifest.json missing after WriteManifest")
	}

	// Temp file must NOT exist.
	if _, err := os.Stat(tmpPath); err == nil {
		t.Fatal("manifest.json.tmp should not exist after successful atomic write")
	}

	// Content integrity: read back and verify.
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if m.File.SHA256 != "feedc0ffee" {
		t.Errorf("sha256 = %q, want feedc0ffee", m.File.SHA256)
	}
	if m.File.Bytes != 512 {
		t.Errorf("bytes = %d, want 512", m.File.Bytes)
	}
}
