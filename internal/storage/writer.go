package storage

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
)

const (
	bufSize       = 256 * 1024
	syncThreshold = 1 * 1024 * 1024 // 1 MB periodic fsync to limit SD corruption
)

// StreamWriter writes data to a file with buffering, tracks bytes written,
// and computes a running SHA-256 hash.
type StreamWriter struct {
	root           *os.Root
	dir            *os.File
	path           string
	file           *os.File
	buf            *bufio.Writer
	hasher         hash.Hash
	prefixLength   int64
	prefixSHA256   string
	bytesWritten   int64
	lastSyncOffset int64
	closed         bool
	verified       os.FileInfo
	headers        headerParser
}

// NewStreamWriter creates parent directories if needed, opens the file for
// writing, and returns a buffered StreamWriter.
func NewStreamWriter(path string) (*StreamWriter, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create parent dirs: %w", err)
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, fmt.Errorf("create file: %w", err)
	}
	w := &StreamWriter{
		path:   path,
		file:   f,
		hasher: sha256.New(),
	}
	w.buf = bufio.NewWriterSize(f, bufSize)
	return w, nil
}

// Write implements io.Writer. Every byte is hashed and counted.
// When accumulated unwritten bytes exceed syncThreshold the buffer is
// flushed and the file is fsynced to limit power-loss data corruption.
func (w *StreamWriter) Write(data []byte) (int, error) {
	if w.closed {
		return 0, os.ErrClosed
	}
	n, err := w.buf.Write(data)
	if n > 0 {
		w.headers.Write(data[:n])
		w.hashBytes(data[:n])
		w.bytesWritten += int64(n)

		if w.bytesWritten-w.lastSyncOffset >= syncThreshold {
			if flushErr := w.buf.Flush(); flushErr != nil {
				return n, flushErr
			}
			if syncErr := w.file.Sync(); syncErr != nil {
				return n, syncErr
			}
			w.lastSyncOffset = w.bytesWritten
		}
	}
	return n, err
}

// Close flushes the buffer, fsyncs the file, and closes it.
func (w *StreamWriter) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	if err := w.buf.Flush(); err != nil {
		_ = w.file.Close()
		return fmt.Errorf("flush: %w", err)
	}
	if err := w.file.Sync(); err != nil {
		_ = w.file.Close()
		return fmt.Errorf("fsync: %w", err)
	}
	return w.file.Close()
}

// KeepPartial releases resources without deleting evidence of an interrupted copy.
func (w *StreamWriter) KeepPartial() error { return w.Close() }

// Commit publishes a verified partial file and durably records its directory entry.
func (w *StreamWriter) Commit(path string) error {
	if !w.closed {
		return fmt.Errorf("cannot publish an open writer")
	}
	if w.root != nil {
		name := filepath.Base(path)
		if name != RawFlashFilename {
			return fmt.Errorf("invalid publication name")
		}
		if err := w.root.Rename(w.path, name); err != nil {
			return err
		}
		w.path = name
		return w.dir.Sync()
	}
	if err := os.Rename(w.path, path); err != nil {
		return err
	}
	w.path = path
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}

// Abort closes and removes the partial file.
func (w *StreamWriter) Abort() error {
	_ = w.file.Close()
	return os.Remove(w.path)
}

// BytesWritten returns the total number of bytes written so far.
func (w *StreamWriter) BytesWritten() int64 {
	return w.bytesWritten
}

// RecordingHeaders returns optional header evidence without affecting copying.
func (w *StreamWriter) RecordingHeaders() []RecordingHeader {
	return append([]RecordingHeader(nil), w.headers.recordings...)
}

// Once the parser reaches the entry limit, it cannot establish a total count.
func (w *StreamWriter) CaptureIndexLimited() bool {
	return len(w.headers.recordings) >= maxRecordingHeaders
}

// SetCapturePrefixLength selects the saved reference boundary before copying.
func (w *StreamWriter) SetCapturePrefixLength(n int64) {
	if w.bytesWritten == 0 {
		w.prefixLength = n
	}
}

func (w *StreamWriter) hashBytes(data []byte) {
	// Snapshot the running whole-file hash at the reference boundary. Sum
	// leaves its state intact, so each byte is hashed just once on this pass.
	left := w.prefixLength - w.bytesWritten
	if left > 0 && left <= int64(len(data)) {
		w.hasher.Write(data[:left])
		w.prefixSHA256 = w.SHA256Hex()
		data = data[left:]
	}
	w.hasher.Write(data)
}

// CapturePrefixSHA256 is empty until all requested prefix bytes were written.
func (w *StreamWriter) CapturePrefixSHA256() string {
	return w.prefixSHA256
}

// SHA256Hex returns the hex-encoded SHA-256 digest of all data written.
func (w *StreamWriter) SHA256Hex() string {
	return hex.EncodeToString(w.hasher.Sum(nil))
}

// VerifyAgainstFile re-reads the file on disk and compares its SHA-256 hash
// against the in-memory hash computed during writing.
// Returns (match, fileHash, err).
func (w *StreamWriter) VerifyAgainstFile() (bool, string, error) {
	w.verified = nil
	var f *os.File
	var err error
	if w.root != nil {
		f, err = w.root.Open(w.path)
	} else {
		f, err = os.Open(w.path)
	}
	if err != nil {
		return false, "", fmt.Errorf("open for verify: %w", err)
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, "", fmt.Errorf("read for verify: %w", err)
	}
	fileHash := hex.EncodeToString(h.Sum(nil))
	if fileHash != w.SHA256Hex() {
		return false, fileHash, nil
	}
	w.verified, err = f.Stat()
	return err == nil, fileHash, err
}

// NewSessionWriter pins the validated session handle for writing and publication.
func NewSessionWriter(storagePath, dir string) (*StreamWriter, error) {
	root, err := openSessionPath(storagePath, dir)
	if err != nil {
		return nil, err
	}
	locked, err := lockSessionDirectory(root)
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	name := RawFlashFilename + ".partial"
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		_ = locked.Close()
		_ = root.Close()
		return nil, err
	}
	w := &StreamWriter{root: root, dir: locked, path: name, file: f, hasher: sha256.New()}
	w.buf = bufio.NewWriterSize(f, bufSize)
	return w, nil
}
func (w *StreamWriter) Release() {
	if w.dir != nil {
		_ = w.dir.Close()
	}
	if w.root != nil {
		_ = w.root.Close()
	}
}

// CheckPublished compares the visible session with the file reread during
// verification. The collector still holds the directory lock. Metadata checks
// catch replacement and truncation without a second full SD-card reread.
func (w *StreamWriter) CheckPublished(storagePath, dir string, info *FCInfo) error {
	session, err := openSessionPath(storagePath, dir)
	if err != nil {
		return err
	}
	defer func() { _ = session.Close() }()
	var m checkedManifest
	if err := readCaptureJSON(session, ManifestFilename, 1<<20, &m); err != nil {
		return err
	}
	if m.Version != 1 || m.FC.Variant != info.Variant || m.FC.UID != info.UID ||
		m.FC.BlackboxDevice != info.BlackboxDevice || uint32(m.FC.FlashTotalBytes) != info.FlashTotalBytes ||
		m.File != (ManifestFile{Name: RawFlashFilename, Bytes: w.bytesWritten, SHA256: w.SHA256Hex()}) ||
		m.EraseAttempted || m.EraseCompleted || m.ControllerDataRetained {
		return fmt.Errorf("published manifest no longer matches the verified copy")
	}
	st, err := session.Lstat(RawFlashFilename)
	if err != nil {
		return err
	}
	if w.verified == nil || !st.Mode().IsRegular() || !os.SameFile(st, w.verified) ||
		st.Size() != w.bytesWritten || !st.ModTime().Equal(w.verified.ModTime()) {
		return fmt.Errorf("published log no longer matches the verified copy")
	}
	return nil
}
