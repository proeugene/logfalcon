package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/proeugene/logfalcon/internal/config"
	"github.com/proeugene/logfalcon/internal/jsoncheck"
	lfsync "github.com/proeugene/logfalcon/internal/sync"
	"github.com/proeugene/logfalcon/internal/util"
)

const Inbox = "/var/lib/logfalcon-update/inbox"
const StateDir = "/var/lib/logfalcon-update/state"
const KeyDir = "/usr/share/logfalcon/update-keys"

// Earlier offline workers installed a second copy instead of replacing the
// initial install's policy. Leaving it behind could retain revoked permissions.
const obsoletePolicyPath = "/etc/polkit-1/rules.d/50-logfalcon.rules"

type State struct {
	Phase, Version, Commit, Message string
	Files                           []string
	RecoverySHA256                  string `json:",omitempty"`
	RebootRequired                  bool
	ActivatedBootID                 string
}

// Installer's hooks allow crash/health/space tests on a temporary filesystem.
type Installer struct {
	Root, StateDir, RuntimeDir, Inbox, Keys, Current, Architecture string
	Restart                                                        func() error
	Healthy                                                        func(Manifest) error
	Space                                                          func(int64) error
	BootID                                                         func() string
}

func System(current string) Installer {
	return Installer{StateDir: StateDir, RuntimeDir: "/run/logfalcon", Inbox: Inbox, Keys: KeyDir, Current: current, Architecture: ABI(),
		BootID: func() string {
			b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
			if err != nil {
				return ""
			}
			return strings.TrimSpace(string(b))
		},
		Restart: func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			// Refresh the running consumers of the installed assets before checking
			// application health. Do not restart boot-only services or the path/worker
			// driving this transaction: their changes take effect after reboot.
			for _, command := range [][]string{
				{"systemctl", "daemon-reload"},
				{"udevadm", "control", "--reload-rules"},
				{"systemctl", "try-restart", "systemd-journald.service"},
				{"systemctl", "try-restart", "logfalcon-ready-led.service"},
				{"systemctl", "restart", "logfalcon-web.service"},
			} {
				if err := exec.CommandContext(ctx, command[0], command[1:]...).Run(); err != nil {
					return fmt.Errorf("activate %s: %w", strings.Join(command, " "), err)
				}
			}
			return nil
		},
		Healthy: func(m Manifest) error {
			cfg, err := config.Load("/etc/logfalcon/logfalcon.toml")
			if err != nil {
				return errors.New("application configuration unavailable for health check")
			}
			client := http.Client{Timeout: 2 * time.Second}
			for range 15 {
				r, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/health", cfg.WebPort))
				if err == nil {
					var h struct {
						Version, Commit  string
						ApplicationReady bool `json:"application_ready"`
					}
					err = json.NewDecoder(io.LimitReader(r.Body, 65536)).Decode(&h)
					_ = r.Body.Close()
					if err == nil && h.Version == m.Version && h.Commit == m.Commit && h.ApplicationReady {
						return nil
					}
				}
				time.Sleep(2 * time.Second)
			}
			return errors.New("new application health confirmation timed out")
		},
		Space: func(n int64) error {
			_, free, err := util.UsedAndFreeGB("/opt/logfalcon")
			if err != nil {
				return err
			}
			if free*1024*1024*1024 < float64(n+(200<<20)) {
				return errors.New("insufficient update space")
			}
			return nil
		},
	}
}
func (i Installer) dest(path string) string {
	if i.Root == "" {
		return path
	}
	return filepath.Join(i.Root, path)
}
func (i Installer) save(s State) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return replace(filepath.Join(i.StateDir, "status.json"), b, 0644)
}
func ReadState(dir string) State {
	b, err := os.ReadFile(filepath.Join(dir, "status.json"))
	if errors.Is(err, os.ErrNotExist) {
		return State{Phase: "idle"}
	}
	var s State
	if err != nil || !jsoncheck.Unique(b) || json.Unmarshal(b, &s) != nil {
		return State{Phase: "failed", Message: "Update state unreadable; inspect diagnostics."}
	}
	switch s.Phase {
	case "idle", "validating", "activating", "restarting", "success", "rolled-back", "failed":
	default:
		return State{Phase: "failed", Message: "Update state unreadable; inspect diagnostics."}
	}
	return s
}

// CheckConfiguration rejects incomplete upgrades rather than applying launch
// defaults to missing destructive settings. Existing bytes are never rewritten.
func CheckConfiguration(app, host string) error {
	b, err := os.ReadFile(app)
	if err != nil {
		return err
	}
	var fields map[string]any
	if err = toml.Unmarshal(b, &fields); err != nil {
		return errors.New("existing application configuration is malformed")
	}
	for _, key := range []string{"erase_after_sync", "storage_pressure_cleanup", "flash_read_compression", "hotspot_ssid", "hotspot_password", "storage_path"} {
		if _, ok := fields[key]; !ok {
			return fmt.Errorf("incomplete upgrade configuration: %s must be explicit", key)
		}
	}
	cfg, err := config.Load(app)
	if err != nil {
		return errors.New("existing application configuration failed validation; repair it before upgrading")
	}
	if cfg.StatusPath != config.Default().StatusPath {
		return errors.New("custom status_path requires manual integration migration; no update applied")
	}
	b, err = os.ReadFile(host)
	if err != nil {
		return err
	}
	values := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if ok {
			values[k] = v
		}
	}
	if values["ssid"] != cfg.HotspotSSID || values["wpa_passphrase"] != cfg.HotspotPassword || len(values["country_code"]) != 2 {
		return errors.New("hotspot and application settings incomplete or inconsistent")
	}
	return nil
}

// Paths are from the fixed installation map or restricted key filenames.
// Include presence separately so a zero-byte backup differs from a deletion.
func recordBackup(h hash.Hash, path string, absent bool, data []byte) {
	_, _ = fmt.Fprintf(h, "%s\x00%t\x00%x\n", path, absent, sha256.Sum256(data))
}

// Validate the complete backup inventory before changing any live file. A
// malformed journal must never turn a missing copy into a deletion or redirect
// restoration to a configuration file.
func (i Installer) recoveryPlan(s State) ([]bool, error) {
	paths := s.Files
	if len(paths) == 0 {
		return nil, errors.New("rollback journal has no files")
	}
	allowed := map[string]bool{obsoletePolicyPath: true, "/opt/logfalcon/updater": true}
	for _, dest := range Destinations {
		allowed[dest] = true
	}
	// Older workers installed the obsolete policy alone. Their later
	// successors journalled both policy locations. A missing first entry
	// can masquerade as the old layout, so also require an unambiguous end.
	if s.RecoverySHA256 == "" {
		if !slices.Contains(paths, Destinations["system/50-logfalcon.rules"]) {
			delete(allowed, Destinations["system/50-logfalcon.rules"])
		}
		next := filepath.Join(i.StateDir, fmt.Sprintf("previous-%d", len(paths)))
		for _, name := range []string{next, next + ".absent"} {
			if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
				return nil, errors.New("ambiguous legacy rollback inventory")
			}
		}
	}
	inventory := sha256.New()
	absent := make([]bool, len(paths))
	for n, path := range paths {
		key, isKey := strings.CutPrefix(path, KeyDir+"/")
		if (n > 0 && path <= paths[n-1]) || (!allowed[path] && (!isKey || !Allowed("keys/"+key))) {
			return nil, errors.New("invalid rollback destination")
		}
		delete(allowed, path)
		backup := filepath.Join(i.StateDir, fmt.Sprintf("previous-%d", n))
		file, fileErr := os.Lstat(backup)
		marker, markerErr := os.Lstat(backup + ".absent")
		switch {
		case fileErr == nil && file.Mode().IsRegular() && errors.Is(markerErr, os.ErrNotExist):
			data, err := os.ReadFile(backup)
			if err != nil {
				return nil, err
			}
			recordBackup(inventory, path, false, data)
		case errors.Is(fileErr, os.ErrNotExist) && markerErr == nil && marker.Mode().IsRegular() && marker.Size() == 0:
			absent[n] = true
			recordBackup(inventory, path, true, nil)
		default:
			return nil, errors.New("rollback backup missing or ambiguous")
		}
	}
	if len(allowed) != 0 {
		return nil, errors.New("incomplete rollback inventory")
	}
	if s.RecoverySHA256 != "" && s.RecoverySHA256 != hex.EncodeToString(inventory.Sum(nil)) {
		return nil, errors.New("rollback inventory or backup changed")
	}
	return absent, nil
}

func (i Installer) restore(s State) error {
	absent, err := i.recoveryPlan(s)
	if err != nil {
		return err
	}
	for n, path := range s.Files {
		if absent[n] {
			err = removeDurably(i.dest(path))
		} else {
			b, e := os.ReadFile(filepath.Join(i.StateDir, fmt.Sprintf("previous-%d", n)))
			if e != nil {
				return e
			}
			err = replace(i.dest(path), b, mode(path))
		}
		if err != nil {
			return err
		}
	}
	if i.Restart != nil {
		if err := i.Restart(); err != nil {
			return err
		}
	}
	s.Phase = "rolled-back"
	s.Message = "Previous release restored. Update failed or was interrupted."
	return i.save(s)
}
func mode(path string) os.FileMode {
	if strings.HasSuffix(path, ".sh") || (path == "/opt/logfalcon/logfalcon" || path == "/opt/logfalcon/updater") {
		return 0755
	}
	return 0644
}
func replace(path string, b []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	// AtomicWrite creates 0600 files; chmod the temporary file before publication.
	f, err := os.CreateTemp(filepath.Dir(path), ".update-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()); _ = f.Close() }()
	if err = f.Chmod(perm); err != nil {
		return err
	}
	if _, err = f.Write(b); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}

func removeDurably(path string) error {
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}

func (i Installer) confirmReboot(s State) error {
	if !s.RebootRequired || s.ActivatedBootID == "" || i.BootID == nil {
		return nil
	}
	if boot := i.BootID(); boot == "" || boot == s.ActivatedBootID {
		return nil
	}
	if i.Healthy == nil {
		return errors.New("post-reboot health confirmation unavailable")
	}
	if err := i.Healthy(Manifest{Version: s.Version, Commit: s.Commit}); err != nil {
		return fmt.Errorf("post-reboot health confirmation: %w", err)
	}
	s.RebootRequired = false
	s.Message = "Reboot completed; installed application health confirmed."
	return i.save(s)
}

// Queue atomically publishes the full archive digest after browser approval.
// The path unit can start as soon as the request name becomes visible.
func Queue(inbox, digest string) error {
	if b, err := hex.DecodeString(digest); err != nil || len(b) != sha256.Size {
		return errors.New("invalid update digest")
	}
	return replace(filepath.Join(inbox, "request"), []byte(digest), 0600)
}

// Pin and bound each web-owned file. A FIFO must not block the privileged
// worker, even if a directory entry changes while the worker is opening it.
func readInbox(root *os.Root, name string, limit int64) ([]byte, error) {
	entry, err := root.Lstat(name)
	if err != nil || !entry.Mode().IsRegular() {
		return nil, errors.New("update inbox entry must be a regular file")
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !os.SameFile(entry, info) || info.Size() > limit {
		return nil, errors.New("invalid update inbox file")
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) != info.Size() {
		return nil, errors.New("update inbox file changed or unreadable")
	}
	return b, nil
}

func (i Installer) Run() error {
	if err := os.MkdirAll(i.StateDir, 0755); err != nil {
		return err
	}
	// Serialise worker invocations, including reboot confirmation, independently
	// of collection. Only activation and recovery require the transfer lock.
	dir, err := os.Open(i.StateDir)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("lock update state: %w", err)
	}
	previous := ReadState(i.StateDir)
	if previous.Message == "Update state unreadable; inspect diagnostics." {
		return errors.New(previous.Message)
	}
	request := filepath.Join(i.Inbox, "request")
	if previous.Phase == "success" && previous.RebootRequired {
		// Do not let a stale request replace the only record of the installed
		// version awaiting confirmation. Disarm the path unit before returning.
		if err := removeDurably(request); err != nil {
			return err
		}
		return i.confirmReboot(previous)
	}
	if previous.Phase != "activating" && previous.Phase != "restarting" {
		if _, err := os.Lstat(request); errors.Is(err, os.ErrNotExist) {
			switch previous.Phase {
			case "validating":
				return i.save(State{Phase: "failed", Message: "Validation interrupted before activation. Upload again."})
			default:
				return nil
			}
		} else if err != nil {
			return err
		}
	}
	lock, err := lfsync.AcquireTransferLock(i.RuntimeDir)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	lockInfo, err := lock.Stat()
	if err != nil {
		return err
	}
	stat, ok := lockInfo.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 {
		return errors.New("shared lock must have exactly one link")
	}
	// The root worker may be the first process to create this shared inode.
	// Preserve it and give it back to the runtime directory's service account;
	// replacing a lock file would allow simultaneous holders on different inodes.
	if os.Geteuid() == 0 {
		dir, err := os.Stat(i.RuntimeDir)
		if err != nil {
			return err
		}
		owner, ok := dir.Sys().(*syscall.Stat_t)
		if !ok {
			return errors.New("runtime directory ownership unavailable")
		}
		if err := lock.Chown(int(owner.Uid), int(owner.Gid)); err != nil {
			return fmt.Errorf("shared lock ownership: %w", err)
		}
	}
	if err := lock.Chmod(0644); err != nil {
		return fmt.Errorf("shared lock permissions: %w", err)
	}
	if _, err := os.Stat(filepath.Join(i.RuntimeDir, "shutdown.pending")); !errors.Is(err, os.ErrNotExist) {
		return errors.New("shutdown pending or reservation unreadable")
	}
	if previous.Phase == "activating" || previous.Phase == "restarting" {
		if err = i.restore(previous); err != nil {
			return fmt.Errorf("update recovery pending: %w", err)
		}
		_ = os.Remove(request)
		return nil
	}
	fail := func(err error) error {
		_ = os.Remove(request)
		_ = i.save(State{Phase: "failed", Message: err.Error()})
		return err
	}
	if i.Root == "" {
		osrelease, err := os.ReadFile("/etc/os-release")
		if err != nil || !strings.Contains(string(osrelease), "VERSION_CODENAME=bookworm") {
			return fail(errors.New("unsupported base system: Bookworm required"))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		out, err := exec.CommandContext(ctx, "/opt/logfalcon/logfalcon", "--version").Output()
		cancel()
		fields := strings.Fields(string(out))
		if err != nil || len(fields) != 3 || fields[0] != "logfalcon" {
			return fail(errors.New("installed release identity unavailable"))
		}
		i.Current = fields[1]
	}

	if err = i.save(State{Phase: "validating", Message: "Checking signature and installed configuration"}); err != nil {
		return err
	}
	// Read through an anchored directory, rejecting a web-owned symlink.
	root, err := os.OpenRoot(i.Inbox)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = root.Close() }()
	approval, err := readInbox(root, "request", sha256.Size*2)
	if err != nil {
		return fail(err)
	}
	if err = removeDurably(request); err != nil {
		return fail(err)
	}
	// Authenticate the same immutable snapshot that will be activated.
	b, err := readInbox(root, "package.lfu", MaxUpload)
	if err != nil {
		return fail(err)
	}
	digest := sha256.Sum256(b)
	if string(approval) != hex.EncodeToString(digest[:]) {
		return fail(errors.New("update differs from approved package; upload and review again"))
	}
	keys, err := Keys(i.Keys)
	if err != nil {
		return fail(err)
	}
	pkg, err := Verify(bytes.NewReader(b), int64(len(b)), keys, i.Architecture, i.Current)
	if err != nil {
		return fail(err)
	}
	if err = root.Remove("package.lfu"); err != nil {
		return fail(err)
	}
	if err = CheckConfiguration(i.dest("/etc/logfalcon/logfalcon.toml"), i.dest("/etc/logfalcon/hostapd.conf")); err != nil {
		return fail(err)
	}
	var size int64
	for _, b := range pkg.Files {
		size += int64(len(b)) * 2
	}
	if i.Space != nil {
		if err = i.Space(size); err != nil {
			return fail(err)
		}
	}
	paths := map[string][]byte{"/opt/logfalcon/updater": pkg.Files["bin/logfalcon"]}
	for n, b := range pkg.Files {
		path := Destinations[n]
		if strings.HasPrefix(n, "keys/") {
			path = KeyDir + "/" + strings.TrimPrefix(n, "keys/")
		}
		paths[path] = b
	}
	// A deletion is journalled exactly like a replacement, including the absent
	// marker. Recovery can restore either pre-migration policy layout unchanged.
	paths[obsoletePolicyPath] = nil
	s := State{Phase: "activating", Version: pkg.Manifest.Version, Commit: pkg.Manifest.Commit, Message: "Installing verified release"}
	// Capture the boot identity before activation. Otherwise a transient
	// read failure could leave a reboot reminder that can never be cleared.
	if i.BootID != nil {
		s.ActivatedBootID = i.BootID()
		if s.ActivatedBootID == "" {
			return fail(errors.New("cannot identify current boot; retry before installing"))
		}
	}
	for p := range paths {
		s.Files = append(s.Files, p)
	}
	sort.Strings(s.Files)
	// Complete durable backups before publishing the activation journal.
	inventory := sha256.New()
	for n, p := range s.Files {
		backup := filepath.Join(i.StateDir, fmt.Sprintf("previous-%d", n))
		for _, name := range []string{backup, backup + ".absent"} {
			if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fail(err)
			}
		}
		info, err := os.Lstat(i.dest(p))
		if errors.Is(err, os.ErrNotExist) {
			recordBackup(inventory, p, true, nil)
			err = replace(backup+".absent", nil, 0600)
		} else if err == nil {
			if !info.Mode().IsRegular() {
				return fail(errors.New("installed asset is not a regular file"))
			}
			old, e := os.ReadFile(i.dest(p))
			if e != nil {
				return fail(e)
			}
			recordBackup(inventory, p, false, old)
			err = replace(backup, old, 0600)
		}
		if err != nil {
			return fail(err)
		}
	}
	s.RecoverySHA256 = hex.EncodeToString(inventory.Sum(nil))
	if err = i.save(s); err != nil {
		return err
	}
	rollback := func(cause error) error {
		if err := i.restore(s); err != nil {
			return fmt.Errorf("%v; rollback pending: %w", cause, err)
		}
		return cause
	}
	for _, p := range s.Files {
		if p == "/opt/logfalcon/updater" {
			continue
		}
		if p == obsoletePolicyPath {
			err = removeDurably(i.dest(p))
		} else {
			err = replace(i.dest(p), paths[p], mode(p))
		}
		if err != nil {
			return rollback(err)
		}
	}
	s.Phase = "restarting"
	s.Message = "Waiting for application health confirmation"
	if err = i.save(s); err != nil {
		return rollback(err)
	}
	if i.Restart != nil {
		if err = i.Restart(); err != nil {
			return rollback(err)
		}
	}
	if i.Healthy == nil {
		return rollback(errors.New("health confirmation unavailable"))
	}
	if err = i.Healthy(pkg.Manifest); err != nil {
		return rollback(err)
	}
	if err = replace(i.dest("/opt/logfalcon/updater"), pkg.Files["bin/logfalcon"], 0755); err != nil {
		return rollback(err)
	}
	s.Phase = "success"
	s.RebootRequired = true
	s.Message = "Application and live services updated. Reboot to apply boot-only integration changes."
	return i.save(s)
}
