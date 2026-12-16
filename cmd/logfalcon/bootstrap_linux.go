//go:build linux

package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/proeugene/logfalcon/internal/jsoncheck"
	"github.com/proeugene/logfalcon/internal/update"
)

const bootstrapConfigLimit = 1 << 20

type bootstrapPaths struct {
	application, legacyHostapd, runtime, state, inbox, install string
	owner, group, installerGroup                               int
}

func runBootstrapUpgrade(app string, args []string) error {
	if os.Geteuid() != 0 || app == "" || len(args) < 1 {
		return errors.New("bootstrap upgrade requires root, a config path and an installer command")
	}
	service, err := user.Lookup("bbsyncer")
	if err != nil {
		return errors.New("service account unavailable; repair the existing installation first")
	}
	uid, err := strconv.Atoi(service.Uid)
	if err != nil {
		return err
	}
	gid, err := strconv.Atoi(service.Gid)
	if err != nil {
		return err
	}
	paths := bootstrapPaths{
		application: app, legacyHostapd: "/etc/hostapd/hostapd.conf",
		runtime: "/run/logfalcon", state: update.StateDir, inbox: update.Inbox,
		install: "/opt/logfalcon", owner: uid, group: gid,
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return paths.run(cmd)
}

func (p bootstrapPaths) run(cmd *exec.Cmd) error {
	installDir, err := openBootstrapInstallDir(p.install)
	if err != nil {
		return fmt.Errorf("unsafe installation directory: %w", err)
	}
	defer func() { _ = installDir.Close() }()

	// Avoid touching even the lock files if there is already a visible queue
	// or recovery journal. Check both again after taking the appliance locks.
	if err := p.checkUpdateState(); err != nil {
		return err
	}
	if err := p.checkQueue(); err != nil {
		return err
	}
	if err := os.Mkdir(p.runtime, 0755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	runtimeDir, err := openBootstrapDir(p.runtime)
	if err != nil {
		return fmt.Errorf("open runtime directory: %w", err)
	}
	defer func() { _ = runtimeDir.Close() }()
	d, err := runtimeDir.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	transfer, err := p.lock(runtimeDir, "transfer.lock", 0644)
	if err != nil {
		return fmt.Errorf("copy or shutdown active, or transfer lock unavailable: %w", err)
	}
	defer func() { _ = transfer.Close() }()
	if err := markerAbsent(runtimeDir, "shutdown.pending", "shutdown pending or reservation unreadable"); err != nil {
		return err
	}

	// Existing dashboard versions use the inbox lock for both upload and
	// request publication. Hold it alongside the transfer lock through install.
	inbox, err := openBootstrapDir(p.inbox)
	if err == nil {
		defer func() { _ = inbox.Close() }()
		upload, err := p.lock(inbox, "upload.lock", 0600)
		if err != nil {
			return fmt.Errorf("update upload active, or upload lock unavailable: %w", err)
		}
		defer func() { _ = upload.Close() }()
		if err := markerAbsent(inbox, "request", "signed update queued or queue unreadable"); err != nil {
			return err
		}
		cmd.ExtraFiles = append(cmd.ExtraFiles, upload)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("open update inbox: %w", err)
	}
	if err := p.checkUpdateState(); err != nil {
		return err
	}
	if err := p.prepareConfiguration(); err != nil {
		return fmt.Errorf("upgrade configuration rejected: %w", err)
	}
	// The service owned /opt/logfalcon on older releases. Repair only the
	// pinned directory. The installer will replace each privileged asset.
	if err := secureBootstrapInstallDir(installDir, p.installerGroup); err != nil {
		return fmt.Errorf("secure installation directory: %w", err)
	}
	// Early installations left a root-owned runtime directory. Make future
	// atomic status publication possible using the anchored directory handle.
	if err := d.Chown(p.owner, p.group); err != nil {
		return fmt.Errorf("assign runtime directory ownership: %w", err)
	}

	// ExtraFiles preserves the open lock descriptions in the installer even
	// if its parent is terminated while Bash is changing the system.
	cmd.ExtraFiles = append(cmd.ExtraFiles, transfer)
	return cmd.Run()
}

func openBootstrapInstallDir(path string) (*os.File, error) {
	parent, err := openBootstrapDir(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = parent.Close() }()
	info, err := parent.Stat(".")
	if err != nil {
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Geteuid() || info.Mode().Perm()&0022 != 0 {
		return nil, errors.New("installation parent must be writable only by the installer owner")
	}
	return openBootstrapEntry(parent, filepath.Base(path), syscall.O_RDONLY|syscall.O_DIRECTORY, 0)
}

func secureBootstrapInstallDir(dir *os.File, group int) error {
	info, err := dir.Stat()
	if err != nil {
		return err
	}
	if err := dir.Chown(os.Geteuid(), group); err != nil {
		return err
	}
	return dir.Chmod(info.Mode().Perm() &^ 0022)
}

func openBootstrapDir(path string) (*os.Root, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("expected a real directory")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		_ = root.Close()
		return nil, errors.New("directory changed during preflight")
	}
	return root, nil
}

func (p bootstrapPaths) lock(root *os.Root, name string, mode os.FileMode) (*os.File, error) {
	f, err := openBootstrapEntry(root, name, os.O_CREATE|os.O_RDWR, mode)
	if err != nil {
		return nil, err
	}
	if err = p.checkLock(f, mode); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func (p bootstrapPaths) checkLock(f *os.File, mode os.FileMode) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || stat.Nlink != 1 ||
		(int(stat.Uid) != os.Geteuid() && int(stat.Uid) != p.owner) {
		return errors.New("expected a regular service lock with one link")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	if int(stat.Uid) != p.owner || int(stat.Gid) != p.group {
		if err := f.Chown(p.owner, p.group); err != nil {
			return err
		}
	}
	if info.Mode().Perm() != mode {
		return f.Chmod(mode)
	}
	return nil
}

func markerAbsent(root *os.Root, name, message string) error {
	if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return errors.New(message)
	}
	return nil
}

func (p bootstrapPaths) checkQueue() error {
	inbox, err := openBootstrapDir(p.inbox)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open update inbox: %w", err)
	}
	defer func() { _ = inbox.Close() }()
	return markerAbsent(inbox, "request", "signed update queued or queue unreadable")
}

func (p bootstrapPaths) checkUpdateState() error {
	// The inbox is service-owned, but its parent and the recovery directory
	// are installed by root. Refuse unexpected paths before the shell uses them.
	for _, dirPath := range []string{filepath.Dir(p.state), p.state} {
		info, err := os.Lstat(dirPath)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return fmt.Errorf("inspect update state path: %w", err)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.IsDir() || int(stat.Uid) != os.Geteuid() || info.Mode().Perm()&0022 != 0 {
			return errors.New("unsafe update state directory")
		}
	}

	stateDir, err := openBootstrapDir(p.state)
	if err == nil {
		defer func() { _ = stateDir.Close() }()
		f, err := openBootstrapFile(stateDir, "status.json")
		if err == nil {
			defer func() { _ = f.Close() }()
			b, err := io.ReadAll(io.LimitReader(f, bootstrapConfigLimit+1))
			var state update.State
			if err != nil || len(b) > bootstrapConfigLimit || !jsoncheck.Unique(b) || json.Unmarshal(b, &state) != nil {
				return errors.New("update state unreadable; inspect diagnostics before bootstrap")
			}
			switch state.Phase {
			case "idle", "success", "failed", "rolled-back":
				if state.RebootRequired {
					return errors.New("signed update reboot confirmation pending")
				}
			case "validating", "activating", "restarting":
				return errors.New("signed update activation or recovery pending")
			default:
				return errors.New("update state unreadable; inspect diagnostics before bootstrap")
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("update state unreadable: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("update state directory unreadable: %w", err)
	}
	return nil
}

// Callers supply a single filename. os.Root.OpenFile follows in-root symlinks
// independently of the open flag, so use the pinned directory for openat.
func openBootstrapEntry(root *os.Root, name string, flag int, mode os.FileMode) (*os.File, error) {
	d, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = d.Close() }()
	fd, err := syscall.Openat(int(d.Fd()), name, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, uint32(mode))
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func openBootstrapFile(root *os.Root, name string) (*os.File, error) {
	f, err := openBootstrapEntry(root, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > bootstrapConfigLimit {
		_ = f.Close()
		return nil, errors.New("expected a bounded regular file")
	}
	return f, nil
}

func (p bootstrapPaths) prepareConfiguration() error {
	dir, err := openBootstrapDir(filepath.Dir(p.application))
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	lock, err := p.lock(dir, "settings.lock", 0600)
	if err != nil {
		return fmt.Errorf("settings lock unavailable: %w", err)
	}
	defer func() { _ = lock.Close() }()
	if err := markerAbsent(dir, "settings-undo.json", "settings recovery pending or journal unreadable"); err != nil {
		return err
	}
	app, err := openBootstrapFile(dir, filepath.Base(p.application))
	if err != nil {
		return err
	}
	defer func() { _ = app.Close() }()

	host, err := openBootstrapFile(dir, "hostapd.conf")
	legacy := errors.Is(err, os.ErrNotExist)
	if legacy {
		legacyDir, err := openBootstrapDir(filepath.Dir(p.legacyHostapd))
		if err != nil {
			return err
		}
		defer func() { _ = legacyDir.Close() }()
		host, err = openBootstrapFile(legacyDir, filepath.Base(p.legacyHostapd))
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	defer func() { _ = host.Close() }()
	// Reopen the two pinned Linux file descriptions via procfs for the
	// existing configuration validator. Its path lookups cannot race renames.
	if err := update.CheckConfiguration(fmt.Sprintf("/proc/self/fd/%d", app.Fd()), fmt.Sprintf("/proc/self/fd/%d", host.Fd())); err != nil {
		return err
	}
	if !legacy {
		return nil
	}

	// Stage the preserved bytes inside the configuration root. Write and set
	// ownership through the descriptor, then publish with a no-overwrite link.
	data, err := io.ReadAll(io.LimitReader(host, bootstrapConfigLimit+1))
	if err != nil || len(data) > bootstrapConfigLimit {
		return errors.New("legacy hotspot configuration unreadable")
	}
	name := ".bootstrap-hostapd-" + rand.Text()
	out, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = out.Close(); _ = dir.Remove(name) }()
	if _, err := out.Write(data); err != nil {
		return err
	}
	if err := out.Chown(p.owner, p.group); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if err := dir.Link(name, "hostapd.conf"); err != nil {
		return err
	}
	d, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}
