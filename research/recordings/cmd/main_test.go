package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/proeugene/logfalcon/research/recordings"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "example.bbl")
	if err := os.WriteFile(path, recordings.Demo(), 0600); err != nil {
		t.Fatal(err)
	}
	var demo, file bytes.Buffer
	if err := run([]string{"-demo"}, &demo); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{path}, &file); err != nil {
		t.Fatal(err)
	}
	if !json.Valid(file.Bytes()) || !bytes.Equal(demo.Bytes(), file.Bytes()) {
		t.Fatal("expected identical JSON")
	}
	for _, args := range [][]string{nil, {dir}, {path, path}, {path + "missing"}} {
		if run(args, &file) == nil {
			t.Fatalf("accepted %q", args)
		}
	}
}
