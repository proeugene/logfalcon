package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestCLI(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "old"), []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new"), []byte("abcde"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"pack", "all", "old", "old", "new"}, {"verify", "all"}, {"compact", "all", "kept", "3", "1"}, {"restore", "kept", "rebuilt", "1"}} {
		var out bytes.Buffer
		if err := run(append([]string{"-dir", dir}, args...), &out); err != nil || !json.Valid(out.Bytes()) {
			t.Fatal(args, out.String(), err)
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "rebuilt"))
	if err != nil || string(b) != "abcde" {
		t.Fatal(string(b), err)
	}
	for _, args := range [][]string{{"pack"}, {"verify", "missing"}, {"compact", "all", "kept", "x"}, {"restore", "all", "old", "1"}, {"restore", "all", "out", "0"}} {
		var out bytes.Buffer
		if err := run(append([]string{"-dir", dir}, args...), &out); err == nil || out.Len() > 0 {
			t.Fatal(args, out.String(), err)
		}
	}
}
