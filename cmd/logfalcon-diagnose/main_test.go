package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	const raw = `{"state":"error","reason_code":"flash_busy","message":"private-sentinel"}`
	path := filepath.Join(t.TempDir(), "status.json")
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{path}, {"--json", "-"}} {
		var out bytes.Buffer
		if err := run(args, strings.NewReader(raw), &out); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "private-sentinel") || !strings.Contains(out.String(), "flash_busy") || (len(args) > 1) != json.Valid(out.Bytes()) {
			t.Fatal(out.String())
		}
	}
	for _, args := range [][]string{nil, {"-", "-"}, {"--private-sentinel"}, {"missing-private-sentinel"}, {t.TempDir()}, {"-"}} {
		var out bytes.Buffer
		if err := run(args, strings.NewReader("private-sentinel"), &out); err == nil || strings.Contains(err.Error(), "private-sentinel") || out.Len() != 0 {
			t.Fatal(err, out.String())
		}
	}
}
