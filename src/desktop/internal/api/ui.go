// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"net/http"
)

// The route from Chrome to the desktop app (spec v2 contract 12, T39). The extension has no pages
// of its own besides the popup: it asks the engine to show the app's Downloads, Review log or
// Settings page. Chrome can't reach the app directly, but both reach the engine.

// uiPages are the app's pages a request may name.
var uiPages = map[string]bool{"downloads": true, "review": true, "settings": true}

// showEvent is the data of a `show` event: the page the app's window should open on.
type showEvent struct {
	Page string `json:"page"`
}

// showApp tells every connected app (GET /events?client=app) to open its window on page, and says
// whether there was one.
func (h *hub) showApp(page string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	found := false
	for c := range h.clients {
		if c.app {
			c.push(&sse{name: "show", key: "show", data: encode(showEvent{Page: page})})
			found = true
		}
	}
	return found
}

// uiShow is POST /ui/show {page}: the app's window opens on page ("downloads", "review" or "settings"). A
// connected app gets a `show` event; with none, the engine starts the app on that page.
// → 202 {app: "connected" | "started"}.
func (s *Server) uiShow(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Page string `json:"page"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if !uiPages[body.Page] {
		writeError(w, http.StatusBadRequest, "invalid_request", `page must be "downloads", "review" or "settings"`, nil)
		return
	}
	if s.hub.showApp(body.Page) {
		writeJSON(w, http.StatusAccepted, map[string]string{"app": "connected"})
		return
	}
	if s.cfg.StartApp == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "this engine can't start the HubDownload app", nil)
		return
	}
	if err := s.cfg.StartApp(body.Page); err != nil {
		writeError(w, http.StatusServiceUnavailable, "app_unavailable", "can't start the HubDownload app: "+err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"app": "started"})
}
