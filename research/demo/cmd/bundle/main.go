// Command bundle produces a self-contained HTML file with a local Go runtime.
// Run it from the repository root using the module's Go toolchain.
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const demo = "research/demo/"
const output = "bin/logfalcon-demo.html"

func main() {
	if err := build(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func build() error {
	if err := os.MkdirAll("bin", 0755); err != nil {
		return err
	}
	scratch, err := os.MkdirTemp("bin", ".demo-build-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	path := filepath.Join(scratch, "engine.wasm")
	root, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return fmt.Errorf("look up Go toolchain: %w", err)
	}
	goroot := strings.TrimSpace(string(root))
	goexe := filepath.Join(goroot, "bin", "go")
	cmd := exec.Command(goexe, "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", path, "./research/demo/cmd/wasm")
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "CGO_ENABLED=0", "GOOS=js", "GOARCH=wasm")
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	inputs := map[string]string{
		"index": demo + "index.html", "style": demo + "demo.css", "demo.js": demo + "demo.js", "bridge.js": demo + "bridge.js",
		"wasm_exec.js": filepath.Join(goroot, "lib", "wasm", "wasm_exec.js"), "Go license": filepath.Join(goroot, "LICENSE"),
		"LogFalcon license": "LICENSE", "logo": "docs/assets/logfalcon-mark.svg", "wasm": path,
	}
	parts := map[string][]byte{}
	for key, name := range inputs {
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		parts[key] = data
	}
	page, err := bundle(parts)
	if err != nil {
		return err
	}
	stage := filepath.Join(scratch, "preview.html")
	if err := os.WriteFile(stage, []byte(page), 0644); err != nil {
		return err
	}
	if err := os.Rename(stage, output); err != nil {
		return err
	}
	fmt.Printf("Built %s (%d bytes)\n", output, len(page))
	return nil
}

func bundle(parts map[string][]byte) (string, error) {
	var compressed bytes.Buffer
	z := gzip.NewWriter(&compressed)
	if _, err := z.Write(parts["wasm"]); err != nil {
		return "", err
	}
	if err := z.Close(); err != nil {
		return "", err
	}
	page := string(parts["index"])
	csp := `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline' 'wasm-unsafe-eval'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'">`
	page = strings.Replace(page, `<meta charset="utf-8">`, `<meta charset="utf-8">`+"\n"+csp, 1)
	page = strings.ReplaceAll(page, "mark.svg", "data:image/svg+xml;base64,"+base64.StdEncoding.EncodeToString(parts["logo"]))
	assets := map[string]string{`<link rel="stylesheet" href="demo.css">`: "<style>\n" + string(parts["style"]) + "\n</style>"}
	notices := "<template id=\"licenses\">" + html.EscapeString(string(parts["LogFalcon license"])+"\n"+string(parts["Go license"])) + "</template>"
	engine := `<script id="logfalcon-wasm" type="application/octet-stream">` + base64.StdEncoding.EncodeToString(compressed.Bytes()) + "</script>"
	for _, name := range []string{"wasm_exec.js", "bridge.js", "demo.js"} {
		js := string(parts[name])
		if strings.Contains(strings.ToLower(js), "</script") {
			return "", fmt.Errorf("unsafe inline script delimiter in %s", name)
		}
		fragment := "<script>\n" + js + "\n</script>"
		if name == "bridge.js" {
			fragment = notices + "\n" + engine + "\n" + fragment
		}
		assets[`<script src="`+name+`"></script>`] = fragment
	}
	for tag, content := range assets {
		if strings.Count(page, tag) != 1 {
			return "", fmt.Errorf("expected one %s", tag)
		}
		page = strings.Replace(page, tag, content, 1)
	}
	if !strings.Contains(page, csp) {
		return "", fmt.Errorf("missing policy insertion point")
	}
	return page, nil
}
