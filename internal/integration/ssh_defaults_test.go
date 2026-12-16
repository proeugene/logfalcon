package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// Exercise the actual host-stage credential block without building an image,
// entering a chroot or altering any live login or SSH configuration.
func TestFreshImageSSHDefaults(t *testing.T) {
	stage, err := os.ReadFile("../../pi-gen/stage-logfalcon/00-install-logfalcon/00-run.sh")
	if err != nil {
		t.Fatal(err)
	}
	_, block, found := strings.Cut(string(stage), "# --- Bookworm headless:")
	block, stop, ok := strings.Cut(block, "# Enable services in chroot")
	if !found || !ok || stop == "" {
		t.Fatal("headless stage block missing")
	}
	script := `source ../../pi-gen/config
[[ $FIRST_USER_NAME == pi && -z ${FIRST_USER_PASS?} && $ENABLE_SSH == 0 ]]
ROOTFS_DIR=$1
# ` + block
	if runtime.GOOS != "linux" {
		if err := exec.Command("openssl", "passwd", "-6", "-stdin").Run(); err != nil {
			t.Skip("requires image builder's OpenSSL SHA-512 crypt support")
		}
	}
	var previous string
	for _, dir := range []string{"boot/firmware", "boot"} {
		root := t.TempDir()
		boot := filepath.Join(root, dir)
		if err := os.MkdirAll(boot, 0700); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "-eu", "-c", script, "test", root)
		if err := cmd.Run(); err != nil {
			t.Fatal("fresh image credentials", err)
		}
		data, err := os.ReadFile(filepath.Join(boot, "userconf.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if !regexp.MustCompile(`^pi:\$6\$[./a-zA-Z0-9]{1,16}\$[./a-zA-Z0-9]{86}\n$`).Match(data) || string(data) == previous {
			t.Fatal("expected a fresh SHA-512 crypt hash")
		}
		previous = string(data)
		salt := strings.Split(previous, "$")[2]
		known, err := exec.Command("openssl", "passwd", "-6", "-salt", salt, "logfalcon").Output()
		if err != nil || "pi:"+string(known) == previous {
			t.Fatal("could not exclude historical administrator password")
		}
		entries, err := os.ReadDir(boot)
		if err != nil || len(entries) != 1 {
			t.Fatal("unexpected boot marker", err)
		}
	}
	for _, fail := range []string{"rand", "passwd"} {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, "boot"), 0700); err != nil {
			t.Fatal(err)
		}
		stub := `openssl() { if [[ $1 == ` + fail + ` ]]; then return 9; fi; command openssl "$@"; }
`
		if err := exec.Command("bash", "-eu", "-c", stub+script, "test", root).Run(); err == nil {
			t.Fatalf("%s failure ignored", fail)
		}
		if _, err := os.Stat(filepath.Join(root, "boot", "userconf.txt")); !os.IsNotExist(err) {
			t.Fatal("published unusable credentials")
		}
	}
}

// Run the mount-independent portion of the actual image inspection against
// temporary trees. No loop devices, system service changes or real credentials.
func TestImageAccessAudit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux image inspection")
	}
	source, err := os.ReadFile("../../scripts/inspect-image.sh")
	if err != nil {
		t.Fatal(err)
	}
	_, block, ok := strings.Cut(string(source), "# Fresh-image access and update trust checks")
	block, _, end := strings.Cut(block, "# End fresh-image access checks")
	if !ok || !end {
		t.Fatal("audit block missing")
	}
	for _, tc := range []string{"clean", "old-password", "unlocked", "ssh", "service", "field-key", "extra-key", "malformed", "absent"} {
		t.Run(tc, func(t *testing.T) {
			root := t.TempDir()
			keyDir := root + "/mnt/root/usr/share/logfalcon/update-keys"
			writeFixture(t, root+"/mnt/root/etc/shadow", "root:!:x\npi:!:x\n")
			secret := "fixture"
			if tc == "old-password" {
				secret = "logfalcon"
			}
			hash, err := exec.Command("openssl", "passwd", "-6", secret).Output()
			if err != nil {
				t.Fatal(err)
			}
			writeFixture(t, root+"/mnt/boot/userconf.txt", "pi:"+string(hash))
			pub, err := os.ReadFile("../../update-keys/release-2026.pub")
			if err != nil {
				t.Fatal(err)
			}
			if tc != "absent" {
				writeFixture(t, keyDir+"/release-2026.pub", string(pub))
			}
			switch tc {
			case "unlocked":
				writeFixture(t, root+"/mnt/root/etc/shadow", "root:!:x\npi:bad:x\n")
			case "ssh":
				writeFixture(t, root+"/mnt/boot/ssh", "")
			case "field-key":
				writeFixture(t, keyDir+"/field-2026.pub", string(pub))
			case "extra-key":
				writeFixture(t, keyDir+"/release-other.pub", string(pub))
			case "malformed":
				writeFixture(t, keyDir+"/release-2026.pub", string(pub)+"bad\n")
			}
			script := "ISSUES=0\nLOGFALCON_IMAGE_CONTAINER=1\nerr(){ :; }\nsystemctl(){ [[ $1 == --root=* && $3 == ssh.service && " + tc + " == service ]]; }\n"
			script += strings.NewReplacer("/mnt/", root+"/mnt/", "/work/src/update-keys", "../../update-keys").Replace(block)
			script += "\nif ((ISSUES)); then exit 31; fi\n"
			err = exec.Command("bash", "-euo", "pipefail", "-c", script).Run()
			if tc == "clean" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 31 {
				t.Fatalf("expected explicit audit rejection, got %v", err)
			}
		})
	}
}
