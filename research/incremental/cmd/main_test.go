package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/proeugene/logfalcon/research/incremental"
)

func fixture(t *testing.T, current string) (string, []string) {
	t.Helper()
	dir := t.TempDir()
	for name, data := range map[string]string{"base": "abc", "now": current} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0400); err != nil {
			t.Fatal(err)
		}
	}
	return dir, []string{"-dir", dir, "-old", "base", "-current", "now", "-old-id", "a", "-current-id", "a", "-out", "new"}
}

func checkFile(t *testing.T, dir, name, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || string(got) != want {
		t.Fatalf("%s: %q, %v", name, got, err)
	}
}

func TestReconstruct(t *testing.T) {
	for current, action := range map[string]string{"abc\x00\xff": "append", "abc": "identical", "abd": "full", "ab": "full", "": "full"} {
		dir, args := fixture(t, current)
		var out bytes.Buffer
		if err := run(args, &out); err != nil {
			t.Fatal(err)
		}
		var r incremental.Report
		if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Action != action {
			t.Fatalf("%+v %v", r, err)
		}
		if err := run(append(args, "-current", "base"), io.Discard); err == nil {
			t.Fatal("overwrote output")
		}
		checkFile(t, dir, "new", current)
		checkFile(t, dir, "base", "abc")
		checkFile(t, dir, "now", current)
	}
}

func TestRejectInvalidInputs(t *testing.T) {
	dir, args := fixture(t, "abcd")
	if err := os.Symlink("now", filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	large, err := os.Create(filepath.Join(dir, "large"))
	if err != nil {
		t.Fatal(err)
	}
	if err := large.Truncate(maxBytes + 1); err != nil {
		t.Fatal(err)
	}
	if err := large.Close(); err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{
		{"-old-sha256", ""}, {"-current-sha256", ""}, {"-current-sha256", "bad"},
		{"-old-bytes", "4"}, {"-current-bytes", "5"}, {"-current-bytes", "-2"},
		{"-old-sha256", strings.Repeat("0", 64)}, {"-current-sha256", strings.Repeat("0", 64)},
		{"-old", "../base"}, {"-current", "alias"}, {"-old", "large"}, {"-out", "alias"}, {"-out", "base"}, {"-out", "../escape"},
	} {
		if err := run(append(args, extra...), io.Discard); err == nil {
			t.Fatalf("accepted %v", extra)
		}
		if _, err := os.Lstat(filepath.Join(dir, "new")); !os.IsNotExist(err) {
			t.Fatal("unexpected output")
		}
	}
	checkFile(t, dir, "base", "abc")
	checkFile(t, dir, "now", "abcd")
}

func TestCorruptReconstructionAndRetry(t *testing.T) {
	dir, args := fixture(t, "abcd")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	r := incremental.Compare([]byte("abc"), []byte("abcd"), "a", "a")
	if err := root.WriteFile("corrupt", []byte("axc"), 0600); err != nil {
		t.Fatal(err)
	}
	base := openFixture(t, root, "corrupt")
	now := openFixture(t, root, "now")
	if err := publish(root, "new", base, now, r); err == nil {
		t.Fatal("published corrupt prefix")
	}
	partials, err := filepath.Glob(filepath.Join(dir, "*.partial"))
	if err != nil || len(partials) != 1 {
		t.Fatalf("partials: %v %v", partials, err)
	}
	if err := run(args, io.Discard); err != nil {
		t.Fatal(err)
	}
	checkFile(t, dir, filepath.Base(partials[0]), "axcd")
	checkFile(t, dir, "new", "abcd")
}

func TestWriteFailure(t *testing.T) {
	dir, _ := fixture(t, "abcd")
	file, err := os.Open(filepath.Join(dir, "now"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if err := writeAndCheck(file, strings.NewReader("abc"), incremental.Report{CurrentBytes: 3}); err == nil {
		t.Fatal("read-only write succeeded")
	}
	checkFile(t, dir, "now", "abcd")
}

func openFixture(t *testing.T, root *os.Root, name string) *snapshot {
	t.Helper()
	s, err := (input{name: name, size: -1}).open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.file.Close() })
	return s
}

func TestChangedSourceBlocksPublication(t *testing.T) {
	dir, _ := fixture(t, "abcd")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err = root.WriteFile("mutable", []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	base, now := openFixture(t, root, "mutable"), openFixture(t, root, "now")
	r := incremental.Compare([]byte("abc"), []byte("abcd"), "a", "a")
	// Even growth outside the reused range must block publication.
	if err = root.WriteFile("mutable", []byte("abcde"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = publish(root, "new", base, now, r); err == nil {
		t.Fatal("accepted changed source")
	}
	if _, err = root.Stat("new"); !os.IsNotExist(err) {
		t.Fatal("published output")
	}
}

func BenchmarkReconstruct(b *testing.B) {
	dir := b.TempDir()
	now := bytes.Repeat([]byte{0xaa, 0x55}, (5<<20)/2)
	for name, data := range map[string][]byte{"base": now[:4<<20], "now": now} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0400); err != nil {
			b.Fatal(err)
		}
	}
	args := []string{"-dir", dir, "-old", "base", "-current", "now", "-old-id", "a", "-current-id", "a", "-out", "new"}
	output := filepath.Join(dir, "new")
	b.ReportAllocs()
	for b.Loop() {
		if err := run(args, io.Discard); err != nil {
			b.Fatal(err)
		}
		if err := os.Remove(output); err != nil {
			b.Fatal(err)
		}
	}
}
