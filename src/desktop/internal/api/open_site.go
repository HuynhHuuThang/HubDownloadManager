// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"net/http"
	"net/url"
	"strings"
)

// openSite is POST /jobs/{id}/open-site (T41, the Downloads window's "Open site in Chrome"): Chrome opens the page
// the job names in its openSite, the one that gives the site's cookies. Only that page: it comes from the job's
// record, never from the request. 409 when the job doesn't need one; 204 once Chrome was started.
func (s *Server) openSite(w http.ResponseWriter, r *http.Request) {
	j, err := s.sched.Job(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	if !webAddress(j.OpenSite) {
		writeError(w, http.StatusConflict, "invalid_state", "this download doesn't need a site opened in Chrome", nil)
		return
	}
	open := s.cfg.OpenSite
	if open == nil {
		open = openInChrome
	}
	if err := open(j.OpenSite); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "couldn't open Chrome: "+err.Error(), nil)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// webAddress: an http or https address with a host and nothing a command line could misread. Chrome takes it
// as an argument, so this keeps out switches ("--…") and other schemes.
func webAddress(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" &&
		!strings.ContainsAny(s, "\"\r\n\x00 ")
}
