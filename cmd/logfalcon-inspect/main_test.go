package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestCLI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "original.bbl")
	const data = "H Product:Blackbox flight data recorder by Nicholas Sherlock\nH Data version:2\nH Field I name:loopIteration,time\nH Field I predictor:0,0\nH Field I encoding:1,1\nI\x00\x00E\xffEnd of log\x00"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{}, {"-extract", "1", path}, {"-out", "x", path}, {"-extract", "1", "-out", path, path}, {filepath.Dir(path)}} {
		if err := run(args, io.Discard, io.Discard); err == nil {
			t.Fatal(args)
		}
	}
	var out bytes.Buffer
	if err := run([]string{"-json", path}, &out, io.Discard); err != nil || !json.Valid(out.Bytes()) {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	if err := run([]string{"-extract", "1", "-out", path + ".new", path}, &out, io.Discard); err != nil || !bytes.Contains(out.Bytes(), []byte("end_marker_found")) {
		t.Fatal(out.String(), err)
	}
	for _, p := range []string{path, path + ".new"} {
		got, err := os.ReadFile(p)
		if err != nil || string(got) != data {
			t.Fatal("unexpected bytes", p, err)
		}
	}
}

func TestCompareCLI(t *testing.T) {
	dir := t.TempDir()
	original := filepath.Join(dir, "input")
	old := filepath.Join(dir, "reference")
	const data = "H Product:Blackbox flight data recorder by Nicholas Sherlock\nH Data version:2\nH Firmware revision:Example\nH Craft name:Fixture\nH Log start datetime:2025-01-03T12:00:00Z\nH Field I name:loopIteration,time\nH Field I predictor:0,0\nH Field I encoding:1,1\nI\x00\x00I\x08\xe8\x07E\xffEnd of log\x00"
	for name, content := range map[string]string{original: data + "\xff" + data, old: data} {
		if err := os.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"-compare", "", original}, {"-compare", old + ".missing", original}, {"-extract", "0", original}, {"-out", "", original}} {
		if err := run(args, io.Discard, io.Discard); err == nil {
			t.Fatal(args)
		}
	}
	var out bytes.Buffer
	if err := run([]string{"-compare", old, original}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"matches reference #1", "same bytes as #1", "1000 us", "8 loop increments", "Example", "Fixture", "2025-01-03"} {
		if !bytes.Contains(out.Bytes(), []byte(want)) {
			t.Fatal(want, out.String())
		}
	}
	out.Reset()
	if err := run([]string{"-json", "-compare", old, original}, &out, io.Discard); err != nil || !json.Valid(out.Bytes()) {
		t.Fatal(err, out.String())
	}
	for _, want := range []string{`"reference_sha256":`, `"duplicate_of":1`, `"match_in_reference":1`, `"initial_i_span":{"count":2`, `"elapsed_us":1000`, `"iterations":8`, `"stop":"end_event"`} {
		if !bytes.Contains(out.Bytes(), []byte(want)) {
			t.Fatal(want, out.String())
		}
	}
}
