package web

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/proeugene/logfalcon/internal/update"
)

func (s *Server) handleSoftware(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	s.sendHTML(w, r, 200, RenderSoftware(s.Version, s.BuildCommit, s.updateABI, s.csrfToken, "", "", "", ""))
}
func (s *Server) handleUpdateStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	state := update.ReadState(s.updateStateDir)
	if _, err := os.Stat(filepath.Join(s.updateInbox, "request")); err == nil && !state.RebootRequired && state.Message != "Update state unreadable; inspect diagnostics." {
		state = update.State{Phase: "queued", Message: "Update queued. Keep the Pi powered and check back for the installation result."}
	}
	s.sendJSON(w, r, 200, state)
}
func (s *Server) handleSoftwarePost(w http.ResponseWriter, r *http.Request) {
	lock, err := os.OpenFile(filepath.Join(s.updateInbox, "upload.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		s.sendError(w, r, 503, "Updater is not installed. Use the documented bootstrap.")
		return
	}
	defer func() { _ = lock.Close() }()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		s.sendError(w, r, 409, "Another upload is active.")
		return
	}
	path := filepath.Join(s.updateInbox, "package.lfu")
	if _, err = os.Lstat(filepath.Join(s.updateInbox, "request")); !os.IsNotExist(err) {
		s.sendError(w, r, 409, "An installation is queued.")
		return
	}
	state := update.ReadState(s.updateStateDir)
	if state.Message == "Update state unreadable; inspect diagnostics." {
		s.sendError(w, r, 503, "Update recovery state is unreadable. Administrator recovery is required.")
		return
	}
	if state.RebootRequired {
		s.sendError(w, r, http.StatusConflict, "Restart the appliance and wait for the installed update to be confirmed before uploading another package.")
		return
	}
	if state.Phase == "activating" || state.Phase == "restarting" || state.Phase == "validating" {
		s.sendError(w, r, 409, "An update is in progress.")
		return
	}
	// Admit one request before parsing multipart headers or staging any bytes.
	r.Body = http.MaxBytesReader(w, r.Body, update.MaxUpload+(1<<20))
	reader, err := r.MultipartReader()
	if err != nil {
		s.sendError(w, r, 400, "Invalid update form.")
		return
	}
	// The upload form sends the token before the file. Stream directly to the
	// inbox, without a second temporary copy or unbounded text fields.
	fields := map[string]string{}
	var source io.Reader
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			s.sendError(w, r, 400, "Invalid update form.")
			return
		}
		name := part.FormName()
		if name == "package" && part.FileName() != "" && (len(fields) == 0 || (len(fields) == 1 && fields["csrf_token"] != "")) {
			source = part
			break
		}
		_, duplicate := fields[name]
		if duplicate || part.FileName() != "" || (name != "csrf_token" && name != "install" && name != "commit" && name != "sha256") {
			s.sendError(w, r, 400, "Unexpected update field.")
			return
		}
		b, err := io.ReadAll(io.LimitReader(part, 257))
		if err != nil || len(b) > 256 {
			s.sendError(w, r, 400, "Invalid update field.")
			return
		}
		fields[name] = string(b)
	}
	if fields["csrf_token"] == "" || fields["csrf_token"] != s.csrfToken {
		s.sendError(w, r, 403, "The appliance restarted or this page expired. Reload Software update and try again.")
		return
	}
	if fields["install"] == "1" {
		f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			s.sendError(w, r, 400, "Upload the update again.")
			return
		}
		defer func() { _ = f.Close() }()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() > update.MaxUpload {
			s.sendError(w, r, 400, "Upload unreadable.")
			return
		}
		keys, err := update.Keys(s.updateKeyDir)
		if err != nil {
			s.sendError(w, r, 503, "Trusted update keys are not installed.")
			return
		}
		pkg, err := update.Verify(f, info.Size(), keys, s.updateABI, s.Version)
		if err != nil {
			s.sendError(w, r, 400, err.Error())
			return
		}
		hash := sha256.New()
		n, err := io.Copy(hash, io.LimitReader(f, update.MaxUpload+1))
		digest := hex.EncodeToString(hash.Sum(nil))
		if err != nil || n != info.Size() || pkg.Manifest.Commit != fields["commit"] || digest != fields["sha256"] {
			s.sendError(w, r, 409, "Upload changed. Review it again.")
			return
		}
		if err = update.Queue(s.updateInbox, digest); err != nil {
			s.sendError(w, r, 500, "Could not confirm the update request. Check update status before retrying.")
			return
		}
		http.Redirect(w, r, "/software", http.StatusSeeOther)
		return
	}
	if source == nil {
		s.sendError(w, r, 400, "Select an update file.")
		return
	}

	f, err := os.CreateTemp(s.updateInbox, "upload-*")
	if err != nil {
		s.sendError(w, r, 500, "Could not stage upload.")
		return
	}
	defer func() { _ = f.Close(); _ = os.Remove(f.Name()) }()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, hash), io.LimitReader(source, update.MaxUpload+1))
	if err != nil || n > update.MaxUpload {
		s.sendError(w, r, 400, "Update file exceeds the limit.")
		return
	}
	if _, err = reader.NextRawPart(); err != io.EOF {
		s.sendError(w, r, 400, "Invalid end of update upload.")
		return
	}
	keys, err := update.Keys(s.updateKeyDir)
	if err != nil {
		s.sendError(w, r, 503, "Trusted update keys are not installed.")
		return
	}
	pkg, err := update.Verify(f, n, keys, s.updateABI, s.Version)
	if err != nil {
		s.sendError(w, r, 400, err.Error())
		return
	}
	if err = f.Sync(); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		s.sendError(w, r, 500, "Could not save upload.")
		return
	}
	s.sendHTML(w, r, 200, RenderSoftware(s.Version, s.BuildCommit, s.updateABI, s.csrfToken, pkg.Manifest.Version, pkg.Manifest.Commit, pkg.Manifest.Architecture, hex.EncodeToString(hash.Sum(nil))))
}

// Startup runs after the previous web process has stopped. Only its private
// staging names are removed; queued packages and root recovery evidence remain.
func (s *Server) cleanAbandonedUploads() {
	root, err := os.OpenRoot(s.updateInbox)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	dir, err := root.Open(".")
	if err != nil {
		return
	}
	defer func() { _ = dir.Close() }()
	for {
		entries, err := dir.ReadDir(64)
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), "upload-") && entry.Type().IsRegular() {
				_ = root.Remove(entry.Name())
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *Server) configureUpdates() {
	s.updateInbox = update.Inbox
	s.updateStateDir = update.StateDir
	s.updateKeyDir = update.KeyDir
	s.updateABI = update.ABI()
}
