package storage

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

var ErrUnpublishedSession = errors.New("recording is incomplete or contains unrecognized files")

var ErrSessionBusy = errors.New("session is in use")

// Both the collector and deletion hold the directory lock. It survives the
// partial-file rename and manifest replacements, and is released on exit.
func lockSessionDirectory(session *os.Root) (*os.File, error) {
	dir, err := session.Open(".")
	if err != nil {
		return nil, err
	}
	if err := tryFlock(dir, syscall.LOCK_EX); err != nil {
		_ = dir.Close()
		return nil, err
	}
	return dir, nil
}

func tryFlock(file *os.File, mode int) error {
	err := syscall.Flock(int(file.Fd()), mode|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return ErrSessionBusy
	}
	return err
}

// SessionRoot pins directory handles inside storage. No session path component
// may be a symlink. os.Root also prevents escapes if paths change after checking.
func SessionRoot(storagePath, sessionID string) (*os.Root, error) {
	parts := strings.Split(sessionID, "/")
	if len(parts) != 2 {
		return nil, fmt.Errorf("invalid session identifier")
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, `\:`) {
			return nil, fmt.Errorf("invalid session component")
		}
	}
	root, err := os.OpenRoot(storagePath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	for _, name := range []string{parts[0], filepath.Join(parts...)} {
		st, err := root.Lstat(name)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("session path must be a real directory")
		}
	}
	return root.OpenRoot(filepath.Join(parts...))
}

func OpenSessionFile(storagePath, sessionID, filename string) (*os.File, error) {
	if filename != RawFlashFilename && filename != ManifestFilename {
		return nil, fmt.Errorf("file not downloadable")
	}
	root, err := SessionRoot(storagePath, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	st, err := root.Lstat(filename)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("file must be regular and not a symlink")
	}
	f, err := root.Open(filename)
	if err != nil {
		return nil, err
	}
	st, err = f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("file changed while opening")
	}
	if filename == RawFlashFilename {
		// Automatic cleanup excludes downloads that still pin the log's blocks.
		if err := tryFlock(f, syscall.LOCK_SH); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	return f, nil
}

func DeleteSession(storagePath, sessionID string) error {
	return withPublishedSession(storagePath, sessionID, func(root, session *os.Root, _ os.FileInfo) error {
		return removeSession(root, session, sessionID)
	})
}

func withPublishedSession(storagePath, sessionID string, visit func(root, session *os.Root, raw os.FileInfo) error) error {
	session, err := SessionRoot(storagePath, sessionID)
	if err != nil {
		return err
	}
	defer func() { _ = session.Close() }()
	dir, err := lockSessionDirectory(session)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	root, err := os.OpenRoot(storagePath)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	// Validate against the locked directory, including on automatic cleanup.
	var m checkedManifest
	fc, _, _ := strings.Cut(sessionID, "/")
	if readCaptureJSON(session, ManifestFilename, 1<<20, &m) != nil || !m.publishedFor(fc) {
		return ErrUnpublishedSession
	}
	raw, err := session.Lstat(RawFlashFilename)
	if err != nil || !raw.Mode().IsRegular() || raw.Size() != m.File.Bytes {
		return ErrUnpublishedSession
	}
	entries, err := dir.ReadDir(5)
	if err != nil || len(entries) > 4 {
		return ErrUnpublishedSession
	}
	for _, e := range entries {
		switch e.Name() {
		case ManifestFilename, RawFlashFilename, "pilot-notes.json", captureFilename:
		default:
			return ErrUnpublishedSession
		}
		if !e.Type().IsRegular() {
			return ErrUnpublishedSession
		}
	}
	pinned, err := dir.Stat()
	if err != nil {
		return err
	}
	current, err := root.Lstat(sessionID)
	if err != nil || !os.SameFile(pinned, current) {
		return ErrUnpublishedSession
	}
	return visit(root, session, raw)
}

func removeSession(root, session *os.Root, sessionID string) error {
	// Never recurse into unknown content, even if it appears after validation.
	for _, name := range []string{RawFlashFilename, "pilot-notes.json", captureFilename, ManifestFilename} {
		if err := session.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return root.Remove(sessionID)
}

func withReclaimableSession(storagePath, sessionID string, device uint64, visit func(root, session *os.Root, bytes int64) error) error {
	return withPublishedSession(storagePath, sessionID, func(root, session *os.Root, raw os.FileInfo) error {
		file, err := session.Open(RawFlashFilename)
		if err != nil {
			return err
		}
		defer func() { _ = file.Close() }()
		if err := tryFlock(file, syscall.LOCK_EX); err != nil {
			return err
		}
		info, err := file.Stat()
		if err != nil {
			return err
		}
		if !os.SameFile(raw, info) || info.Size() != raw.Size() {
			return ErrUnpublishedSession
		}
		stat := info.Sys().(*syscall.Stat_t)
		// Count only blocks from the recording itself. A hard link, a different
		// filesystem, or an unallocated sparse extent cannot cover this deficit.
		if stat.Nlink != 1 || uint64(stat.Dev) != device || stat.Blocks <= 0 || stat.Blocks > math.MaxInt64/512 {
			return ErrUnpublishedSession
		}
		return visit(root, session, min(info.Size(), stat.Blocks*512))
	})
}

func openSessionPath(storagePath, dir string) (*os.Root, error) {
	rel, err := filepath.Rel(storagePath, dir)
	if err != nil {
		return nil, err
	}
	return SessionRoot(storagePath, filepath.ToSlash(rel))
}
