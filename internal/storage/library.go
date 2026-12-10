package storage

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

// A search reads metadata only. Limit work even on a volume containing many
// unrelated directories. Callers must make any incomplete result visible.
const (
	libraryEntries       = 8192
	librarySessions      = 2048
	libraryManifestBytes = 128 << 10
)

// WalkLibrary visits one session at a time. The visitor can retain a compact
// summary without keeping every recording header or timing map in memory.
func WalkLibrary(ctx context.Context, path string, visit func(*Session)) (partial bool, err error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = root.Close() }()
	remaining, sessions := libraryEntries, librarySessions
	var budget int64 = 16 << 20
	read := func(dir *os.Root) ([]os.DirEntry, error) {
		f, err := dir.Open(".")
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		entries, err := f.ReadDir(remaining + 1)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if len(entries) > remaining {
			partial = true
			entries = entries[:remaining]
		}
		remaining -= len(entries)
		return entries, nil
	}
	controllers, err := read(root)
	if err != nil {
		return false, err
	}
	for _, fc := range controllers {
		if err := ctx.Err(); err != nil {
			return true, err
		}
		if !fc.IsDir() {
			continue
		}
		if remaining == 0 {
			return true, nil
		}
		controller, err := root.OpenRoot(fc.Name())
		if err != nil {
			partial = true
			continue
		}
		dirs, err := read(controller)
		var label ControllerAnnotation
		labelErr := readAnnotation(controller, "pilot-controller.json", &label)
		_ = controller.Close()
		if err != nil {
			partial = true
			continue
		}
		badLabel := labelErr != nil || label.Validate() != nil
		if badLabel {
			label.Nickname = ""
		}
		for _, dir := range dirs {
			if err := ctx.Err(); err != nil {
				return true, err
			}
			if !dir.IsDir() {
				continue
			}
			if sessions == 0 || budget <= 0 {
				return true, nil
			}
			sessions--
			id := fc.Name() + "/" + dir.Name()
			if !utf8.ValidString(id) || strings.ContainsAny(id, "\r\n") {
				partial = true
				continue
			}
			session, err := SessionRoot(path, id)
			if err != nil {
				partial = true
				continue
			}
			row := &Session{SessionID: id, FCDir: fc.Name(), SessionDir: dir.Name(), Nickname: label.Nickname, AnnotationUnavailable: badLabel}
			err = readLibrarySession(session, row, &budget)
			_ = session.Close()
			if err != nil {
				partial = true
				continue
			}
			visit(row)
		}
	}
	return partial, nil
}

func readLibrarySession(dir *os.Root, row *Session, budget *int64) error {
	st, err := dir.Lstat(ManifestFilename)
	if err != nil {
		return err
	}
	limit := min(*budget, int64(libraryManifestBytes))
	if !st.Mode().IsRegular() || st.Size() > limit {
		return ErrUnpublishedSession
	}
	*budget -= st.Size()
	var m checkedManifest
	if err := readCaptureJSON(dir, ManifestFilename, limit, &m); err != nil {
		return err
	}
	if len(m.Recordings) > maxRecordingHeaders || len(m.FC.UID) > 128 || len(m.FC.Variant) > 32 || len(m.FC.FirmwareVersion) > 64 {
		return ErrUnpublishedSession
	}
	row.Manifest = &m.Manifest
	st, err = dir.Lstat(RawFlashFilename)
	if err == nil && st.Mode().IsRegular() && st.Size() > 0 && st.Size() == m.File.Bytes {
		path := row.SessionID + "/" + RawFlashFilename
		row.BBLPath = &path
	}
	if err := readAnnotation(dir, "pilot-notes.json", &row.Annotation); err != nil || row.Annotation.Validate() != nil {
		row.Annotation = RecordingAnnotation{}
		row.AnnotationUnavailable = true
	}
	return nil
}

// LibraryEvidence checks the recorded identity and outcome without rehashing
// any BBL. A readable legacy entry can still be listed without this evidence.
func (s *Session) LibraryEvidence() bool {
	m := s.Manifest
	if m == nil || !m.publishedFor(s.FCDir) || m.FC.Variant != "BTFL" {
		return false
	}
	if _, err := captureReferenceName(m.FC.UID); err != nil {
		return false
	}
	return (!m.EraseCompleted || m.EraseAttempted) && (!m.ControllerDataRetained || !m.EraseAttempted)
}
