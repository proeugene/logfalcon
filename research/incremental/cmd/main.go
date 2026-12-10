// Command cmd reconstructs a new file from two complete local snapshots.
package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/proeugene/logfalcon/research/incremental"
)

const maxBytes = 64 << 20

type input struct {
	name, id, digest string
	size             int64
}

func (in *input) flags(f *flag.FlagSet, key string) {
	f.StringVar(&in.name, key, "", "snapshot filename")
	f.StringVar(&in.id, key+"-id", "", "opaque source identity (unknown disables reuse)")
	f.StringVar(&in.digest, key+"-sha256", "", "expected snapshot SHA-256 in hex")
	f.Int64Var(&in.size, key+"-bytes", -1, "expected snapshot length (-1 if unknown)")
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	f := flag.NewFlagSet("incremental", flag.ContinueOnError)
	dir := f.String("dir", ".", "trusted directory containing both inputs and new output")
	out := f.String("out", "", "new output filename (required)")
	var old, current input
	old.flags(f, "old")
	current.flags(f, "current")
	if err := f.Parse(args); err != nil {
		return err
	}
	// Explicitly empty checks can result from an unset shell variable.
	// Reject those before opening either input.
	var invalid string
	f.Visit(func(option *flag.Flag) {
		switch option.Name {
		case "old-sha256", "current-sha256":
			raw, decodeErr := hex.DecodeString(option.Value.String())
			if decodeErr != nil || len(raw) != sha256.Size {
				invalid = option.Name
			}
		}
	})
	if invalid != "" {
		return fmt.Errorf("-%s requires 64 hexadecimal characters", invalid)
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	for _, name := range []string{old.name, current.name, *out} {
		if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
			return errors.New("-old, -current and -out must be simple filenames")
		}
	}
	root, err := os.OpenRoot(*dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	base, err := old.open(root)
	if err != nil {
		return err
	}
	defer func() { _ = base.file.Close() }()
	now, err := current.open(root)
	if err != nil {
		return err
	}
	defer func() { _ = now.file.Close() }()
	r, err := incremental.CompareStreams(base.file, now.file, int(base.info.Size()), int(now.info.Size()), old.id, current.id)
	if err != nil {
		return err
	}
	if old.digest != "" && !strings.EqualFold(old.digest, r.OldSHA256) {
		return errors.New("old SHA-256 mismatch")
	}
	if current.digest != "" && !strings.EqualFold(current.digest, r.CurrentSHA256) {
		return errors.New("current SHA-256 mismatch")
	}
	if err := publish(root, *out, base, now, r); err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(r)
}

type snapshot struct {
	file *os.File
	info os.FileInfo
}

func (in input) open(root *os.Root) (*snapshot, error) {
	info, err := root.Lstat(in.name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxBytes || in.size < -1 || (in.size >= 0 && info.Size() != in.size) {
		return nil, fmt.Errorf("%s: expected regular file of permitted length", in.name)
	}
	file, err := root.Open(in.name)
	if err != nil {
		return nil, err
	}

	s := &snapshot{file, info}
	if err := s.check(); err != nil {
		_ = file.Close()
		return nil, err
	}
	return s, nil
}

func (s *snapshot) check() error {
	info, err := s.file.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(s.info, info) || info.Size() != s.info.Size() || !info.ModTime().Equal(s.info.ModTime()) {
		return errors.New("snapshot changed while reading")
	}
	return nil
}

// publish keeps failed attempts under a unique partial name. A hard link
// exposes only checked bytes and fails atomically if the output already exists.
func publish(root *os.Root, out string, base, now *snapshot, r incremental.Report) error {
	if _, err := root.Lstat(out); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return fmt.Errorf("%s: %w", out, os.ErrExist)
	}
	tmp := ".incremental-" + rand.Text() + ".partial"
	file, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	n := int64(r.HypotheticalSavedBytes)
	src := io.MultiReader(io.NewSectionReader(base.file, 0, n), io.NewSectionReader(now.file, n, int64(r.CurrentBytes)-n))
	writeErr := writeAndCheck(file, src, r)
	if err := errors.Join(writeErr, file.Close(), base.check(), now.check()); err != nil {
		return fmt.Errorf("%s: %w", tmp, err)
	}
	if err := root.Link(tmp, out); err != nil {
		return err
	}
	if err := root.Remove(tmp); err != nil {
		return err
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func writeAndCheck(file *os.File, src io.Reader, r incremental.Report) error {
	n, err := io.Copy(file, src)
	if err != nil {
		return err
	}
	if n != int64(r.CurrentBytes) {
		return io.ErrUnexpectedEOF
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	h := sha256.New()
	count, err := io.Copy(h, io.LimitReader(file, maxBytes+1))
	if err != nil {
		return err
	}
	if count != int64(r.CurrentBytes) || hex.EncodeToString(h.Sum(nil)) != r.CurrentSHA256 {
		return errors.New("saved copy verification failed")
	}
	return nil
}
