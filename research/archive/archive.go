// Package archive experiments with block reuse across complete local snapshots.
package archive

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"
)

const (
	blockSize = 64 << 10
	maxInput  = 64 << 20
	maxTotal  = 1 << 30
	maxFiles  = 256
	maxIndex  = 2 << 20
	trailer   = 8 + sha256.Size
)

type Snapshot struct {
	Name   string `json:"name"`
	Size   int64  `json:"bytes"`
	Digest string `json:"sha256"`
}

type Report struct {
	Snapshots []Snapshot `json:"snapshots"`
	Logical   int64      `json:"logical_bytes"`
	Unique    int64      `json:"unique_bytes"`
	Metadata  int64      `json:"metadata_bytes"`
	Stored    int64      `json:"stored_bytes"`
	Saved     int64      `json:"saved_bytes"`
}

type entry struct {
	Snapshot
	Blocks []string `json:"blocks"`
}

type index struct {
	Version int     `json:"version"`
	Files   []entry `json:"files"`
}

type block struct {
	off, size int64
}

type reader struct {
	file   *os.File
	index  index
	blocks map[string]block
	report Report
}

func simple(name string) bool {
	return len(name) <= 255 && utf8.ValidString(name) && filepath.IsLocal(name) && filepath.Base(name) == name && name != "."
}

func open(root *os.Root, name string, limit int64) (*os.File, os.FileInfo, error) {
	if !simple(name) {
		return nil, nil, errors.New("expected a simple filename")
	}
	info, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, nil, fmt.Errorf("%q: expected a bounded regular file", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	if err = stable(f, info); err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

func stable(f *os.File, before os.FileInfo) error {
	after, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return errors.New("file changed during operation")
	}
	return nil
}

// Only publish a synced, reread result. Leave failed attempts for inspection.
func publish(root *os.Root, out string, write, check func(*os.File) error) error {
	if !simple(out) {
		return errors.New("expected a simple output filename")
	}
	if _, err := root.Lstat(out); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp := ".archive-" + rand.Text() + ".partial"
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	if err = write(f); err == nil {
		err = f.Sync()
	}
	if err == nil {
		err = check(f)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("%s: %w", tmp, err)
	}
	if err = root.Link(tmp, out); err != nil {
		return err
	}
	if err = root.Remove(tmp); err != nil {
		return err
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// The index has a byte limit, but an array of tiny objects can still grow
// into a much larger []entry during decoding. Check complexity first. Each
// canonical file contributes 11 tokens plus one per block (including at most
// one short block). There is one outer object and one object per file.
func boundIndex(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	objects := 0
	const maxTokens = 8 + 12*maxFiles + maxTotal/blockSize
	for tokens := 0; tokens <= maxTokens; tokens++ {
		token, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if token == json.Delim('{') {
			objects++
			if objects > maxFiles+1 {
				return errors.New("too many archive entries")
			}
		}
	}
	return errors.New("too many archive index values")
}

// The index orders unique blocks by first appearance. No archive-provided
// filesystem paths or seek offsets are needed to reconstruct a dump.
func inspect(f *os.File) (*reader, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	var tail [trailer]byte
	end := info.Size() - trailer
	if end < 0 {
		return nil, errors.New("short archive")
	}
	if _, err = f.ReadAt(tail[:], end); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint64(tail[:8])
	if n > maxIndex || n > uint64(end) {
		return nil, errors.New("invalid index size")
	}
	data := make([]byte, n)
	if _, err = f.ReadAt(data, end-int64(n)); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if !bytes.Equal(sum[:], tail[8:]) {
		return nil, errors.New("index digest mismatch")
	}
	if err := boundIndex(data); err != nil {
		return nil, err
	}
	r := &reader{file: f, blocks: make(map[string]block)}
	if err = json.Unmarshal(data, &r.index); err != nil {
		return nil, err
	}
	canonical, err := json.Marshal(r.index)
	if err != nil || !bytes.Equal(data, canonical) || r.index.Version != 1 || len(r.index.Files) == 0 || len(r.index.Files) > maxFiles {
		return nil, errors.New("invalid archive index")
	}
	rep := &r.report
	rep.Stored = info.Size()
	rep.Metadata = int64(n) + trailer
	for _, e := range r.index.Files {
		if !simple(e.Name) || e.Size < 0 || e.Size > maxInput || int64(len(e.Blocks)) != (e.Size+blockSize-1)/blockSize || rep.Logical+e.Size > maxTotal {
			return nil, errors.New("invalid snapshot dimensions")
		}
		rep.Logical += e.Size
		rep.Snapshots = append(rep.Snapshots, e.Snapshot)
		left := e.Size
		for _, id := range e.Blocks {
			size := min(int64(blockSize), left)
			left -= size
			if b, ok := r.blocks[id]; ok {
				if b.size != size {
					return nil, errors.New("inconsistent block length")
				}
			} else {
				r.blocks[id] = block{rep.Unique, size}
				rep.Unique += size
			}
		}
	}
	if rep.Unique+rep.Metadata != rep.Stored {
		return nil, errors.New("archive length mismatch")
	}
	rep.Saved = rep.Logical - rep.Stored
	buf := make([]byte, blockSize)
	for _, e := range r.index.Files {
		h := sha256.New()
		for _, id := range e.Blocks {
			b := r.blocks[id]
			piece := buf[:b.size]
			if _, err = f.ReadAt(piece, b.off); err != nil {
				return nil, err
			}
			if digest(piece) != id {
				return nil, errors.New("block digest mismatch")
			}
			_, _ = h.Write(piece)
		}
		if fmt.Sprintf("%x", h.Sum(nil)) != e.Digest {
			return nil, fmt.Errorf("%q: snapshot digest mismatch", e.Name)
		}
	}
	return r, stable(f, info)
}

func (r *reader) stream(e entry) io.Reader {
	parts := make([]io.Reader, 0, len(e.Blocks))
	for _, id := range e.Blocks {
		b := r.blocks[id]
		parts = append(parts, io.NewSectionReader(r.file, b.off, b.size))
	}
	return io.MultiReader(parts...)
}

type builder struct {
	file  *os.File
	index index
	seen  map[string]bool
	total int64
	buf   []byte
}

func (b *builder) add(s Snapshot, src io.Reader) error {
	if b.total+s.Size > maxTotal {
		return errors.New("aggregate input exceeds 1 GiB")
	}
	b.total += s.Size
	e := entry{Snapshot: s}
	h := sha256.New()
	for left := s.Size; left > 0; {
		piece := b.buf[:min(left, int64(blockSize))]
		if _, err := io.ReadFull(src, piece); err != nil {
			return err
		}
		left -= int64(len(piece))
		_, _ = h.Write(piece)
		id := digest(piece)
		e.Blocks = append(e.Blocks, id)
		if !b.seen[id] {
			if _, err := b.file.Write(piece); err != nil {
				return err
			}
			b.seen[id] = true
		}
	}
	e.Digest = fmt.Sprintf("%x", h.Sum(nil))
	if s.Digest != "" && s.Digest != e.Digest {
		return errors.New("source snapshot changed")
	}
	b.index.Files = append(b.index.Files, e)
	return nil
}

func build(root *os.Root, out string, fill func(*builder) error) (Report, error) {
	var report Report
	var want [sha256.Size]byte
	err := publish(root, out, func(f *os.File) error {
		b := &builder{file: f, index: index{Version: 1}, seen: make(map[string]bool), buf: make([]byte, blockSize)}
		if err := fill(b); err != nil {
			return err
		}
		data, err := json.Marshal(b.index)
		if err != nil {
			return err
		}
		if len(data) > maxIndex {
			return errors.New("index exceeds limit")
		}
		want = sha256.Sum256(data)
		data = binary.BigEndian.AppendUint64(data, uint64(len(data)))
		_, err = f.Write(append(data, want[:]...))
		return err
	}, func(f *os.File) error {
		r, err := inspect(f)
		if err != nil {
			return err
		}
		data, err := json.Marshal(r.index)
		if err != nil || sha256.Sum256(data) != want {
			return errors.New("saved index differs from inputs")
		}
		report = r.report
		return nil
	})
	return report, err
}

// Pack reads every input independently, including repeated names.
func Pack(root *os.Root, out string, names []string) (Report, error) {
	if len(names) == 0 || len(names) > maxFiles {
		return Report{}, errors.New("expected 1 to 256 input files")
	}
	return build(root, out, func(b *builder) error {
		for _, name := range names {
			f, info, err := open(root, name, maxInput)
			if err != nil {
				return err
			}
			err = b.add(Snapshot{Name: name, Size: info.Size()}, f)
			if err = errors.Join(err, stable(f, info), f.Close()); err != nil {
				return err
			}
		}
		return nil
	})
}

func read(root *os.Root, name string, action func(*reader) (Report, error)) (Report, error) {
	f, _, err := open(root, name, maxTotal+maxIndex+trailer)
	if err != nil {
		return Report{}, err
	}
	defer func() { _ = f.Close() }()
	r, err := inspect(f)
	if err != nil {
		return Report{}, err
	}
	return action(r)
}

// Verify checks all snapshots, including those sharing blocks.
func Verify(root *os.Root, name string) (Report, error) {
	return read(root, name, func(r *reader) (Report, error) { return r.report, nil })
}

// Compact verifies the full source, then repacks the selected one-based indices.
func Compact(root *os.Root, name, out string, keep []int) (Report, error) {
	return read(root, name, func(r *reader) (Report, error) {
		if len(keep) == 0 || len(keep) > len(r.index.Files) {
			return Report{}, errors.New("select snapshots to keep")
		}
		seen := map[int]bool{}
		for _, i := range keep {
			if i < 1 || i > len(r.index.Files) || seen[i] {
				return Report{}, errors.New("invalid or duplicate snapshot index")
			}
			seen[i] = true
		}
		return build(root, out, func(b *builder) error {
			for _, i := range keep {
				e := r.index.Files[i-1]
				if err := b.add(e.Snapshot, r.stream(e)); err != nil {
					return err
				}
			}
			return nil
		})
	})
}

// Restore uses an explicit output name, never the archived source name.
func Restore(root *os.Root, name, out string, i int) (Snapshot, error) {
	var s Snapshot
	_, err := read(root, name, func(r *reader) (Report, error) {
		if i < 1 || i > len(r.index.Files) {
			return Report{}, errors.New("invalid snapshot index")
		}
		e := r.index.Files[i-1]
		s = e.Snapshot
		return r.report, publish(root, out, func(f *os.File) error {
			_, err := io.Copy(f, r.stream(e))
			return err
		}, func(f *os.File) error {
			h := sha256.New()
			n, err := io.Copy(h, io.NewSectionReader(f, 0, s.Size+1))
			if err != nil {
				return err
			}
			if n != s.Size || fmt.Sprintf("%x", h.Sum(nil)) != s.Digest {
				return errors.New("restored snapshot mismatch")
			}
			return nil
		})
	})
	return s, err
}
