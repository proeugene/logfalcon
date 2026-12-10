package integration

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestStageInspectedImage(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("CI uses GNU sha256sum")
	}
	for _, fault := range []string{"", "wrong-commit", "wrong-tag", "dirty", "changed-image", "missing-info", "omitted-source"} {
		t.Run("release-"+fault, func(t *testing.T) {
			dir := t.TempDir()
			info := "Application commit: abc\nVersion: v1.0\nWorking tree: clean\n"
			switch fault {
			case "wrong-commit":
				info = strings.Replace(info, "abc", "def", 1)
			case "wrong-tag":
				info = strings.Replace(info, "v1.0", "v0.9", 1)
			case "dirty":
				info = strings.Replace(info, "clean", "modified", 1)
			}
			var sums strings.Builder
			for _, f := range []struct{ name, data string }{
				{"output.img.xz", "fixture"}, {"output.info", "packages"}, {"build-info.txt", info}, {"source-files.sha256", "source"},
			} {
				if fault != "omitted-source" || f.name != "source-files.sha256" {
					fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256([]byte(f.data)), f.name)
				}
				if fault == "changed-image" && f.name == "output.img.xz" {
					f.data = "other bytes"
				}
				if fault != "missing-info" || f.name != "output.info" {
					writeFixture(t, filepath.Join(dir, f.name), f.data)
				}
			}
			writeFixture(t, filepath.Join(dir, "checksums.txt"), sums.String())
			writeFixture(t, filepath.Join(dir, "build.log"), "local log")
			dest := filepath.Join(dir, "artifact")
			cmd := exec.Command("bash", "../../scripts/stage-image.sh", filepath.Join(dir, "output.img.xz"), dest)
			cmd.Env = append(os.Environ(), "GITHUB_REF_NAME=v1.0", "GITHUB_SHA=abc", "GITHUB_REF=refs/tags/v1.0")
			out, err := cmd.CombinedOutput()
			if fault != "" {
				if err == nil {
					t.Fatalf("accepted %s: %s", fault, out)
				}
				return
			}
			if err != nil {
				t.Fatalf("stage: %v: %s", err, out)
			}
			files, err := os.ReadDir(dest)
			if err != nil || len(files) != 5 {
				t.Fatalf("unexpected artifact files: %v %v", files, err)
			}
			for _, name := range []string{"logfalcon-v1.0-arm6.img.xz", "logfalcon-image.info", "logfalcon-image-build.txt", "logfalcon-image-source.sha256", "logfalcon-image-checksums.txt"} {
				if _, err := os.Stat(filepath.Join(dest, name)); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
