package blackbox

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Extract publishes a new file only after verifying the selected bytes against
// the inspection pass. The caller supplies a trusted local destination path.
func (r Report) Extract(src io.ReaderAt, number int, dest string) error {
	if number < 1 || number > len(r.Recordings) {
		return errors.New("recording number out of range")
	}
	c := r.Recordings[number-1]
	if c.ExtractSHA256 == "" {
		return fmt.Errorf("recording %d cannot be extracted (%s)", number, c.Evidence)
	}
	f, err := os.CreateTemp(filepath.Dir(dest), ".logfalcon-extract-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer func() { _ = os.Remove(name) }()
	h := sha256.New()
	size := c.End - c.Header.Offset
	_, err = io.CopyN(io.MultiWriter(f, h), io.NewSectionReader(src, c.Header.Offset, size), size)
	if err == nil && hex.EncodeToString(h.Sum(nil)) != c.ExtractSHA256 {
		err = errors.New("recording changed after inspection")
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// A hard link fails atomically if dest exists, including dangling symlinks.
	return os.Link(name, dest)
}
