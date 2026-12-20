// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// What can be done with a job's finished file: show it in Explorer, open it, or move it to the
// Recycle Bin. Only that file: the path comes from the job's record, never from the request.

// finishedFile is the path of the request's job's finished file. Without one it answers (404 for no
// such job, 409 when the job isn't done or its file was moved or deleted) and returns false.
func (s *Server) finishedFile(w http.ResponseWriter, r *http.Request) (string, bool) {
	j, err := s.sched.Job(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return "", false
	}
	if j.State != store.StateDone || j.Path == "" {
		writeError(w, http.StatusConflict, "invalid_state", "the file isn't finished yet", nil)
		return "", false
	}
	if !filepath.IsAbs(j.Path) {
		writeError(w, http.StatusConflict, "invalid_state", "the job's file has no full path", nil)
		return "", false
	}
	if _, err := os.Lstat(j.Path); errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusConflict, "invalid_state", "the file isn't there any more: it was moved or deleted", nil)
		return "", false
	}
	return j.Path, true
}

// reveal is POST /jobs/{id}/reveal (T23, Show in folder): Explorer opens with the file selected. 204
// once Explorer was started.
func (s *Server) reveal(w http.ResponseWriter, r *http.Request) {
	path, ok := s.finishedFile(w, r)
	if !ok {
		return
	}
	show := s.cfg.Reveal
	if show == nil {
		show = showInExplorer
	}
	if err := show(path); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "couldn't open Explorer: "+err.Error(), nil)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// openFile is POST /jobs/{id}/open: the file opens in the program Windows has for it, as a double
// click in Explorer would. A program would run, so the desktop window asks first, and the relay
// refuses this path to Chrome.
func (s *Server) openFile(w http.ResponseWriter, r *http.Request) {
	path, ok := s.finishedFile(w, r)
	if !ok {
		return
	}
	open := s.cfg.OpenFile
	if open == nil {
		open = openWithWindows
	}
	if err := open(path); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "couldn't open the file: "+err.Error(), nil)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// trashFile is POST /jobs/{id}/trash: the file moves to the Recycle Bin, then the engine forgets the
// job. When the file can't go to the bin, nothing changes: it is never deleted for good instead.
func (s *Server) trashFile(w http.ResponseWriter, r *http.Request) {
	path, ok := s.finishedFile(w, r)
	if !ok {
		return
	}
	trash := s.cfg.TrashFile
	if trash == nil {
		trash = moveToRecycleBin
	}
	if err := trash(path); err != nil {
		writeError(w, http.StatusConflict, "not_moved", "couldn't move the file to the Recycle Bin: "+err.Error(), nil)
		return
	}
	s.deleteJob(w, r)
}
