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

func writeFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0755); err != nil {
		t.Fatal(err)
	}
}

func TestInstallersRejectMissingUpgradeSettings(t *testing.T) {
	for _, installer := range []string{"install.sh", "scripts/install.sh"} {
		script, err := os.ReadFile(filepath.Join("../..", installer))
		if err != nil {
			t.Fatal(err)
		}
		for _, marker := range []string{"/opt/logfalcon/logfalcon", "/etc/systemd/system/logfalcon@.service"} {
			t.Run(installer+"/"+filepath.Base(marker), func(t *testing.T) {
				root := t.TempDir()
				writeFixture(t, root+marker, "installed fixture\n")
				// The remote installer must reject this before fetching any assets.
				bin := filepath.Join(root, "tools")
				writeFixture(t, filepath.Join(bin, "uname"), "#!/bin/sh\necho armv6l\n")
				writeFixture(t, filepath.Join(bin, "curl"), "#!/bin/sh\necho unexpected-download >&2\nexit 99\n")
				writeFixture(t, filepath.Join(bin, "apt-get"), "#!/bin/sh\necho unexpected-install >&2\nexit 99\n")
				writeFixture(t, filepath.Join(bin, "systemctl"), "#!/bin/sh\nexit 99\n")
				isolated := strings.NewReplacer(
					"if [[ $EUID -ne 0 ]]; then", "if false; then",
					"[[ $EUID -eq 0 ]] || die", "true || die",
					"/opt/", root+"/opt/", "/etc/", root+"/etc/",
				).Replace(string(script))
				path := filepath.Join(root, "install.sh")
				writeFixture(t, path, isolated)
				cmd := exec.Command("bash", path)
				cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "LOGFALCON_VERSION=v0.0.0-test")
				out, err := cmd.CombinedOutput()
				if err == nil || !strings.Contains(string(out), "Incomplete existing configuration") {
					t.Fatalf("incomplete upgrade not rejected: %v\n%s", err, out)
				}
			})
		}
	}
}

// Run the local installer twice against a private filesystem with OS operations
// stubbed. The real file-copy/config-writing paths execute; this is not a Pi boot.
func TestUpgradePreservesOperatorSettings(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "source")
	bin := filepath.Join(root, "tools")
	for _, dir := range []string{"system", "config", "boot", "update-keys"} {
		if err := os.CopyFS(filepath.Join(project, dir), os.DirFS("../../"+dir)); err != nil {
			t.Fatal(err)
		}
	}
	writeFixture(t, filepath.Join(project, "bin/logfalcon-amd64"), `#!/bin/bash
[[ "$1" == --bootstrap-upgrade && "$2" == --config && "$4" == -- ]] || exit 98
if [[ -n "$BOOTSTRAP_REJECTED" ]]; then
    printf '%s\n' "$BOOTSTRAP_REJECTED" >&2
    exit 99
fi
exec "${@:5}"
`)
	script, err := os.ReadFile("../../install.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(string(script), "if [[ $EUID -ne 0 ]]; then", "if false; then")
	s = strings.NewReplacer("$SCRIPT_DIR/boot/", "$SCRIPT_DIR/boot/", "/etc/", root+"/etc/", "/opt/", root+"/opt/", "/mnt/", root+"/mnt/", "/boot/", root+"/boot/", "/var/", root+"/var/", "/run/", root+"/run/", "/usr/share/logfalcon/", root+"/usr/share/logfalcon/").Replace(s)
	if runtime.GOOS == "darwin" {
		// The Pi installer uses GNU install's no-target-directory option.
		s = strings.ReplaceAll(s, "install -T ", "install ")
	}
	writeFixture(t, filepath.Join(project, "install.sh"), s)
	for _, command := range []string{"apt-get", "rfkill", "id", "usermod", "useradd", "udevadm", "chown", "ip"} {
		writeFixture(t, filepath.Join(bin, command), "#!/bin/sh\nexit 0\n")
	}
	systemctlCalls := root + "/systemctl-calls"
	writeFixture(t, filepath.Join(bin, "systemctl"), "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$SYSTEMCTL_CALLS\"\n")
	writeFixture(t, filepath.Join(bin, "install"), `#!/bin/bash
args=()
while [[ $# -gt 0 ]]; do
    case "$1" in
        -o|-g) shift 2 ;;
        *) args+=("$1"); shift ;;
    esac
done
# Some GNU install versions reject a symlink to a directory even with -T.
dest="${args[${#args[@]}-1]}"
if [[ -L "$dest" && -d "$dest" ]]; then
    echo "cannot overwrite directory link: $dest" >&2
    exit 1
fi
exec /usr/bin/install "${args[@]}"
`)
	writeFixture(t, filepath.Join(bin, "uname"), "#!/bin/sh\necho x86_64\n")
	// Same substitutions on macOS; Linux CI executes the real GNU sed path.
	if runtime.GOOS == "darwin" {
		writeFixture(t, filepath.Join(bin, "sed"), "#!/bin/sh\nif [ \"$1\" = -i ]; then shift; exec /usr/bin/sed -i '' \"$@\"; fi\nexec /usr/bin/sed \"$@\"\n")
	}

	for _, dir := range []string{"/etc/dnsmasq.d", "/etc/udev/rules.d"} {
		if err := os.MkdirAll(root+dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	writeFixture(t, root+"/opt/logfalcon/logfalcon", "#!/bin/sh\nexit 0\n")
	writeFixture(t, root+"/etc/systemd/system/logfalcon-firstboot.service", "# legacy unit\n")
	var outsideFile, outsideDir string
	if runtime.GOOS == "linux" {
		outsideFile = root + "/original-helper"
		outsideDir = root + "/outside"
		writeFixture(t, outsideFile, "unrelated bytes")
		if err := os.Mkdir(outsideDir, 0755); err != nil {
			t.Fatal(err)
		}
		installPath := root + "/opt/logfalcon"
		if err := os.Symlink(outsideFile, installPath+"/config-apply.sh"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideDir, installPath+"/wifi-init.sh"); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(outsideFile, installPath+"/boot-led.sh"); err != nil {
			t.Fatal(err)
		}
	}
	writeFixture(t, root+"/etc/default/hostapd", "#DAEMON_CONF=\n")
	writeFixture(t, root+"/etc/avahi/avahi-daemon.conf", "#host-name=\n")
	obsoletePolicy := root + "/etc/polkit-1/rules.d/50-logfalcon.rules"
	writeFixture(t, obsoletePolicy, "// obsolete updater-installed policy\n")
	files := map[string]string{
		"/etc/logfalcon/logfalcon.toml":           "hotspot_ssid = \"Pilot\"\nhotspot_password = \"privatepassword\"\ndebug_logging = false\nweb_port = 8080\n",
		"/etc/hostapd/hostapd.conf":               "ssid=Pilot\nwpa_passphrase=privatepassword\ncountry_code=DE\n",
		"/etc/logfalcon/hostapd.conf":             "ssid=Pilot\nwpa_passphrase=privatepassword\ncountry_code=DE\n",
		"/boot/firmware/logfalcon-config.txt":     "# Operator's existing boot input\nDEBUG=false\n",
		"/etc/wpa_supplicant/wpa_supplicant.conf": "country=DE\n",
	}
	for path, data := range files {
		writeFixture(t, root+path, data)
	}
	for i := 0; i < 2; i++ {
		cmd := exec.Command("bash", filepath.Join(project, "install.sh"))
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "SYSTEMCTL_CALLS="+systemctlCalls)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("upgrade %d: %v\n%s", i, err, out)
		}
	}
	calls, err := os.ReadFile(systemctlCalls)
	if err != nil || !strings.HasPrefix(string(calls), "disable --now logfalcon-firstboot.service\n") {
		t.Fatalf("legacy firstboot not stopped and disabled before other service commands: %q, %v", calls, err)
	}
	if runtime.GOOS == "linux" {
		for dest, source := range map[string]string{
			"config-apply.sh": "config-apply.sh", "wifi-init.sh": "wifi-init.sh", "boot-led.sh": "logfalcon-boot-led.sh",
		} {
			path := root + "/opt/logfalcon/" + dest
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0755 {
				t.Fatalf("privileged helper %s was not replaced with a regular executable: %v", dest, err)
			}
			got, err := os.ReadFile(path)
			want, sourceErr := os.ReadFile(filepath.Join(project, "system", source))
			if err != nil || sourceErr != nil || string(got) != string(want) {
				t.Fatalf("wrong installed helper %s: %v, %v", dest, err, sourceErr)
			}
		}
		outside, err := os.ReadFile(outsideFile)
		if err != nil || string(outside) != "unrelated bytes" {
			t.Fatalf("installer changed a linked file: %q, %v", outside, err)
		}
		contents, err := os.ReadDir(outsideDir)
		if err != nil || len(contents) != 0 {
			t.Fatalf("installer followed a destination directory symlink: %v, %v", contents, err)
		}
	}
	keys, err := os.ReadDir(root + "/usr/share/logfalcon/update-keys")
	if err != nil || len(keys) != 1 || keys[0].Name() != "release-2026.pub" {
		t.Fatalf("installed keys: %v, %v", keys, err)
	}
	for path, want := range files {
		got, err := os.ReadFile(root + path)
		if err != nil || string(got) != want {
			t.Fatalf("upgrade replaced %s: %v", path, err)
		}
	}
	if _, err := os.Stat(obsoletePolicy); !os.IsNotExist(err) {
		t.Fatal("bootstrap retained obsolete updater policy", err)
	}
	wantPolicy, err := os.ReadFile("../../system/50-logfalcon.rules")
	if err != nil {
		t.Fatal(err)
	}
	gotPolicy, err := os.ReadFile(root + "/etc/polkit-1/rules.d/50-logfalcon-hostapd.rules")
	if err != nil || string(gotPolicy) != string(wantPolicy) {
		t.Fatal("bootstrap did not install canonical policy", err)
	}
	// A refusal from the guard must prevent the script from running its package
	// or service commands. The Go bootstrap fixtures exercise the actual guard.
	marker := filepath.Join(root, "mutated")
	writeFixture(t, filepath.Join(bin, "apt-get"), "#!/bin/sh\ntouch \"$MUTATION_MARKER\"\nexit 99\n")
	cmd := exec.Command("bash", filepath.Join(project, "install.sh"))
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "BOOTSTRAP_REJECTED=shutdown pending", "MUTATION_MARKER="+marker)
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "shutdown pending") {
		t.Fatalf("bootstrap guard refusal was not propagated: %v\n%s", err, out)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("installer mutated system after guard refusal", err)
	}
}

func TestRemoteInstallerRejectsBadReleaseBeforeMutation(t *testing.T) {
	for _, tc := range []struct{ mode, want string }{
		{"missing", "lacks required integration assets"},
		{"missing_download", "Missing downloaded asset"},
		{"missing_checksum", "Missing/ambiguous checksum"},
		{"checksum", "Checksum mismatch"},
		{"verified", "Verified release"},
		{"verified_upgrade", "Verified release"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			root := t.TempDir()
			bin := filepath.Join(root, "tools")
			release := filepath.Join(root, "release")
			script, err := os.ReadFile("../../scripts/install.sh")
			if err != nil {
				t.Fatal(err)
			}
			s := strings.ReplaceAll(string(script), "[[ $EUID -eq 0 ]] || die", "true || die")
			s = strings.NewReplacer("/opt/", root+"/opt/", "/etc/", root+"/etc/").Replace(s)
			writeFixture(t, filepath.Join(root, "install.sh"), s)
			const commit = "0123456789abcdef0123456789abcdef01234567"
			if err := os.CopyFS(release, os.DirFS("../../system")); err != nil {
				t.Fatal(err)
			}
			for name, data := range map[string]string{
				"update-keys.txt":                "update-key-release-fixture.pub",
				"update-key-release-fixture.pub": strings.Repeat("e", 64) + "\n",
				"logfalcon-default.toml":         "fixture config\n",
				"logfalcon-boot-config.txt":      "fixture boot config\n",
				"logfalcon-build.txt":            "v0.0.0-fixture\n" + commit + "\n",
				"logfalcon-arm64": `#!/bin/bash
if [[ "$1" == --version ]]; then
    echo 'logfalcon v0.0.0-fixture (` + commit + `)'
    exit 0
fi
[[ "$1" == --bootstrap-upgrade && "$2" == --config && "$4" == -- ]] || exit 98
exec "${@:5}"
`,
			} {
				writeFixture(t, filepath.Join(release, name), data)
			}
			entries, err := os.ReadDir(release)
			if err != nil {
				t.Fatal(err)
			}
			var checksums strings.Builder
			for _, entry := range entries {
				if entry.IsDir() || tc.mode == "missing_checksum" && entry.Name() == "logfalcon-update.service" {
					continue
				}
				data, err := os.ReadFile(filepath.Join(release, entry.Name()))
				if err != nil {
					t.Fatal(err)
				}
				fmt.Fprintf(&checksums, "%x  %s\n", sha256.Sum256(data), entry.Name())
			}
			writeFixture(t, filepath.Join(release, "checksums.txt"), checksums.String())
			writeFixture(t, filepath.Join(bin, "uname"), "#!/bin/sh\necho aarch64\n")
			writeFixture(t, filepath.Join(bin, "file"), "#!/bin/sh\necho 'ELF executable aarch64'\n")
			writeFixture(t, filepath.Join(bin, "find"), "#!/bin/sh\nexit 97\n")
			writeFixture(t, filepath.Join(bin, "curl"), `#!/bin/sh
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) shift; output=$1 ;;
  esac
  shift
done
asset=${output##*/}
case "$MODE:$asset" in
  missing:*) exit 22 ;;
  missing_download:logfalcon-update.service) exit 0 ;;
  checksum:logfalcon-update.service) printf 'corrupt payload' > "$output" ;;
  *) cp "$FIXTURE_RELEASE/$asset" "$output" ;;
esac
`)
			if _, err := exec.LookPath("sha256sum"); err != nil {
				writeFixture(t, filepath.Join(bin, "sha256sum"), "#!/bin/sh\nexec shasum -a 256 \"$@\"\n")
			}
			writeFixture(t, filepath.Join(bin, "systemctl"), `#!/bin/sh
if [ "$*" = "disable --now logfalcon-firstboot.service" ]; then
    touch "$FIRSTBOOT_DISABLED"
    exit 0
fi
exit 99
`)
			firstbootDisabled := filepath.Join(root, "firstboot-disabled")
			if tc.mode == "verified_upgrade" {
				writeFixture(t, root+"/opt/logfalcon/logfalcon", "#!/bin/sh\nexit 0\n")
				writeFixture(t, root+"/etc/logfalcon/logfalcon.toml", "# valid config supplied by the fixture guard\n")
				writeFixture(t, root+"/etc/logfalcon/hostapd.conf", "# existing config\n")
				writeFixture(t, root+"/etc/systemd/system/logfalcon-firstboot.service", "# legacy unit\n")
			}
			marker := filepath.Join(root, "mutated")
			writeFixture(t, filepath.Join(bin, "apt-get"), "#!/bin/sh\ntouch \"$MUTATION_MARKER\"\nexit 99\n")
			cmd := exec.Command("bash", filepath.Join(root, "install.sh"))
			cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "LOGFALCON_VERSION=v0.0.0-fixture",
				"FIXTURE_RELEASE="+release, "MODE="+tc.mode, "MUTATION_MARKER="+marker, "FIRSTBOOT_DISABLED="+firstbootDisabled)
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), tc.want) {
				t.Fatalf("release preflight outcome = %v, want %s\n%s", err, tc.want, out)
			}
			verified := tc.mode == "verified" || tc.mode == "verified_upgrade"
			if _, err = os.Stat(marker); verified && err != nil {
				t.Fatal("verified release did not reach the fixture package command", err)
			} else if !verified && !os.IsNotExist(err) {
				t.Fatal("installer mutated system before checking assets", err)
			}
			if _, err := os.Stat(firstbootDisabled); tc.mode == "verified_upgrade" && err != nil {
				t.Fatal("verified legacy upgrade left obsolete unit enabled", err)
			} else if tc.mode != "verified_upgrade" && !os.IsNotExist(err) {
				t.Fatal("non-upgrade attempted to disable obsolete unit", err)
			}
		})
	}
}
