// SPDX-License-Identifier: GPL-3.0-or-later

package api

// The Pagination Controller's routes (spec contract 15.5, docs/spec/integration.md). The desktop
// app's Settings page shows and edits the settings and the activity; the extension's receiver
// reads the settings on every message and adds an activity line for each message, both through
// the relay.

import (
	"errors"
	"net/http"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/pages"
)

// pagesReply is GET and PUT /pages/settings' answer: the settings, whether they were ever saved
// (the extension moves its older copy over once, when they weren't), and the extension IDs the
// relay is installed for (what to paste into the controller).
type pagesReply struct {
	pages.Settings
	Saved     bool     `json:"saved"`
	Receivers []string `json:"receivers"`
}

func (s *Server) noPages(w http.ResponseWriter) bool {
	if s.cfg.Pages == nil {
		writeError(w, http.StatusNotImplemented, "not_supported", "this engine has no Pagination Controller settings", nil)
		return true
	}
	return false
}

func (s *Server) pagesReply() pagesReply {
	settings, saved := s.cfg.Pages.Settings()
	return pagesReply{Settings: settings, Saved: saved, Receivers: s.cfg.Pages.ReceiverIDs()}
}

// getPagesSettings is GET /pages/settings.
func (s *Server) getPagesSettings(w http.ResponseWriter, r *http.Request) {
	if s.noPages(w) {
		return
	}
	writeJSON(w, http.StatusOK, s.pagesReply())
}

// putPagesSettings is PUT /pages/settings {allowed?, settleS?}: changes the fields named. Bad IDs or
// a wait out of range give 400 with every problem, and change nothing.
func (s *Server) putPagesSettings(w http.ResponseWriter, r *http.Request) {
	if s.noPages(w) {
		return
	}
	data, ok := readBody(w, r)
	if !ok {
		return
	}
	if _, err := s.cfg.Pages.Change(data); err != nil {
		var v pages.ValidationError
		if errors.As(err, &v) {
			writeError(w, http.StatusBadRequest, "invalid_settings", err.Error(), []pages.FieldError(v))
		} else {
			writeError(w, http.StatusBadRequest, "invalid_settings", err.Error(), nil)
		}
		return
	}
	writeJSON(w, http.StatusOK, s.pagesReply())
}

// listPagesActivity is GET /pages/activity: the kept lines, oldest first.
func (s *Server) listPagesActivity(w http.ResponseWriter, r *http.Request) {
	if s.noPages(w) {
		return
	}
	writeJSON(w, http.StatusOK, s.cfg.Pages.Activity())
}

// addPagesActivity is POST /pages/activity: one line or an array of them, from the receiver.
func (s *Server) addPagesActivity(w http.ResponseWriter, r *http.Request) {
	if s.noPages(w) {
		return
	}
	data, ok := readBody(w, r)
	if !ok {
		return
	}
	notes, err := pages.ReadNotes(data)
	if err == nil {
		err = s.cfg.Pages.Add(notes)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error(), nil)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// clearPagesActivity is DELETE /pages/activity: the Settings page's Clear.
func (s *Server) clearPagesActivity(w http.ResponseWriter, r *http.Request) {
	if s.noPages(w) {
		return
	}
	if err := s.cfg.Pages.Clear(); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
