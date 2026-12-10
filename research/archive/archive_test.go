package archive

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/proeugene/logfalcon/research/recordings"
)

func workspace(t *testing.T) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func put(t *testing.T, r *os.Root, name string, data []byte) {
	t.Helper()
	if err := r.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, r *os.Root, name string) []byte {
	t.Helper()
	b, err := r.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func absent(t *testing.T, r *os.Root, name string) {
	t.Helper()
	if _, err := r.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s unexpectedly published: %v", name, err)
	}
}

func noise(n int) []byte {
	rng := rand.New(rand.NewPCG(12, 34))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rng.Uint32())
	}
	return b
}

func TestMeasurements(t *testing.T) {
	r := workspace(t)
	raw := noise(5<<20 + 137)
	changed := bytes.Clone(raw)
	changed[blockSize+3] ^= 1
	put(t, r, "base", raw[:4<<20+137])
	put(t, r, "append", raw)
	put(t, r, "change", changed)
	put(t, r, "short", raw[:3<<20+89])
	for _, tc := range []struct {
		name   string
		input  []string
		unique int64
	}{
		{"single", []string{"base"}, 4<<20 + 137},
		{"repeat", []string{"base", "base"}, 4<<20 + 137},
		{"growth", []string{"base", "append"}, 5<<20 + 274},
		{"mutation", []string{"append", "change"}, 5<<20 + 137 + blockSize},
		{"shrink", []string{"append", "short"}, 5<<20 + 137 + 89},
	} {
		rep, err := Pack(r, tc.name, tc.input)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s logical=%d unique=%d metadata=%d stored=%d saved=%d", tc.name, rep.Logical, rep.Unique, rep.Metadata, rep.Stored, rep.Saved)
		if rep.Unique != tc.unique || rep.Metadata <= 0 || rep.Stored != int64(len(get(t, r, tc.name))) || rep.Stored != rep.Metadata+rep.Unique || rep.Saved != rep.Logical-rep.Stored {
			t.Fatal(rep)
		}
		for i, name := range tc.input {
			out := fmt.Sprintf("%s-%d", tc.name, i)
			s, err := Restore(r, tc.name, out, i+1)
			if err != nil {
				t.Fatal(err)
			}
			if s.Name != name || !bytes.Equal(get(t, r, out), get(t, r, name)) {
				t.Fatal("round trip failed")
			}
		}
	}
}

func TestCompactInterruptedTail(t *testing.T) {
	r := workspace(t)
	prefix := noise(blockSize * 2)
	tail := append(bytes.Clone(prefix), recordings.Demo()...)
	put(t, r, "full", prefix)
	put(t, r, "interrupted", tail)
	put(t, r, "other", noise(blockSize*3))
	put(t, r, "empty", nil)
	before, err := Pack(r, "all", []string{"full", "other", "interrupted", "empty"})
	if err != nil {
		t.Fatal(err)
	}
	original := get(t, r, "all")
	after, err := Compact(r, "all", "selected", []int{3, 4, 1})
	if err != nil {
		t.Fatal(err)
	}
	if after.Stored >= before.Stored || after.Unique != int64(len(tail)) || !bytes.Equal(original, get(t, r, "all")) {
		t.Fatal(after)
	}
	for i, want := range [][]byte{tail, nil, prefix} {
		out := fmt.Sprint(i)
		if _, err := Restore(r, "selected", out, i+1); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(get(t, r, out), want) {
			t.Fatal(i)
		}
	}
	for _, bad := range [][]int{nil, {0}, {5}, {1, 1}} {
		if _, err := Compact(r, "all", "bad", bad); err == nil {
			t.Fatal(bad)
		}
	}
	absent(t, r, "bad")
}

func TestIndexAllocationLimits(t *testing.T) {
	for _, atom := range []string{"{}", "0"} {
		data := append([]byte(`{"files":[`), bytes.Repeat([]byte(atom+","), 30000)...)
		data = append(data, []byte("null]}")...)
		if !json.Valid(data) || boundIndex(data) == nil {
			t.Fatalf("excessive %s array accepted", atom)
		}
	}
}

func TestRejectCorruption(t *testing.T) {
	r := workspace(t)
	put(t, r, "source", noise(blockSize+29))
	put(t, r, "other", []byte("unrelated"))
	rep, err := Pack(r, "ok", []string{"source", "other"})
	if err != nil {
		t.Fatal(err)
	}
	good := get(t, r, "ok")
	badDigest := bytes.Clone(good)
	// Recompute the index checksum after forging a snapshot digest. The
	// per-snapshot verification must independently catch this discrepancy.
	var idx index
	if err = json.Unmarshal(good[rep.Unique:len(good)-trailer], &idx); err != nil {
		t.Fatal(err)
	}
	idx.Files[0].Digest = digest(nil)
	data, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	copy(badDigest[rep.Unique:], data)
	sum := sha256.Sum256(data)
	copy(badDigest[len(good)-len(sum):], sum[:])
	badSize := bytes.Clone(good)
	binary.BigEndian.PutUint64(badSize[len(good)-trailer:], ^uint64(0))
	cases := [][]byte{nil, good[:len(good)-1], good[:blockSize], append(bytes.Clone(good), 0), badDigest, badSize}
	for _, i := range []int{0, blockSize, int(rep.Unique), len(good) - 1} {
		b := bytes.Clone(good)
		b[i] ^= 1
		cases = append(cases, b)
	}
	for i, b := range cases {
		put(t, r, "bad", b)
		if _, err := Verify(r, "bad"); err == nil {
			t.Fatal(i)
		}
		if _, err := Restore(r, "bad", "output", 2); err == nil {
			t.Fatal(i)
		}
		if _, err := Compact(r, "bad", "new", []int{2}); err == nil {
			t.Fatal(i)
		}
		absent(t, r, "output")
		absent(t, r, "new")
	}
}

func TestContainmentAndPublication(t *testing.T) {
	r := workspace(t)
	put(t, r, "src", []byte("original"))
	if _, err := Pack(r, "a", []string{"src"}); err != nil {
		t.Fatal(err)
	}
	original := get(t, r, "a")
	if err := r.Symlink("src", "link"); err != nil {
		t.Fatal(err)
	}
	if err := r.Symlink(filepath.Join(t.TempDir(), "outside"), "escape"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"link", "escape", "../x", ".", "/abs", "sub/x", ""} {
		if _, err := Pack(r, "out", []string{bad}); err == nil {
			t.Fatal(bad)
		}
		if _, err := Restore(r, "a", bad, 1); err == nil {
			t.Fatal(bad)
		}
	}
	absent(t, r, "out")
	if _, err := Pack(r, "src", []string{"src"}); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if _, err := Restore(r, "a", "src", 1); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if _, err := Compact(r, "a", "a", []int{1}); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if !bytes.Equal(original, get(t, r, "a")) || string(get(t, r, "src")) != "original" {
		t.Fatal("overwritten")
	}
	_, err := build(r, "short", func(b *builder) error { return b.add(Snapshot{Name: "src", Size: 9}, bytes.NewReader([]byte("short"))) })
	if err == nil {
		t.Fatal("accepted short read")
	}
	absent(t, r, "short")
}
