package main

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"io"
	"os"
	"strings"
	"testing"
)

func TestStandalonePage(t *testing.T) {
	index, err := os.ReadFile("../../index.html")
	if err != nil {
		t.Fatal(err)
	}
	sample := map[string][]byte{"index": index, "logo": []byte("<svg/>"), "wasm": []byte("test bytes"),
		"bridge.js": []byte("// bridge"), "demo.js": []byte("// demo"), "wasm_exec.js": []byte("// runtime"),
		"Go license": []byte("go notice"), "LogFalcon license": []byte("app notice")}
	page, err := bundle(sample)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"go notice", "app notice", "default-src 'none'", "data:image/svg+xml;base64,", "// bridge", "// demo", "// runtime"} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %s", want)
		}
	}
	for _, unexpected := range []string{"mark.svg", "demo.css", "<script src=", "https://", "http://"} {
		if strings.Contains(page, unexpected) {
			t.Errorf("external asset %s", unexpected)
		}
	}
	_, rest, ok := strings.Cut(page, `id="logfalcon-wasm" type="application/octet-stream">`)
	if !ok {
		t.Fatal("missing embedded engine")
	}
	data, _, _ := strings.Cut(rest, "</script>")
	compressed, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := io.ReadAll(reader)
	if err != nil || !bytes.Equal(decoded, sample["wasm"]) {
		t.Fatalf("wasm round trip failed: %v", err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	sample["demo.js"] = []byte("</ScRiPt>")
	if _, err := bundle(sample); err == nil {
		t.Fatal("accepted script delimiter")
	}
}
