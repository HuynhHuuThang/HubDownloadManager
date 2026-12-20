// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"crypto/subtle"
	"net/http"
	"strings"
)

// guard lets a request through only if it passes all three checks of contract 4. They are in
// this order so a browser's request is turned away as one (403) whether or not it guessed a token.
//
//  1. Host is 127.0.0.1:<port> or localhost:<port>. A web page can point its own domain at
//     127.0.0.1 (DNS rebinding); the browser then sends that domain as Host, and we refuse it.
//  2. No Origin header. Browsers add one to cross-site requests and preflights; our own clients
//     (CLI, relay, scripts) never do. So a web page can't drive the engine even if it could
//     reach it, and we never send CORS headers.
//  3. Authorization: Bearer <token>, compared in constant time, except for /health, which
//     clients use to find out whether the engine runs at all.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.hosts[strings.ToLower(r.Host)] {
			writeError(w, http.StatusForbidden, "forbidden", "the Host header must be 127.0.0.1 or localhost with the engine's port", nil)
			return
		}
		if _, ok := r.Header["Origin"]; ok {
			writeError(w, http.StatusForbidden, "forbidden", "requests from web pages are not allowed", nil)
			return
		}
		if r.URL.Path != "/v1/health" && !s.authorized(r) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="hubdl"`)
			writeError(w, http.StatusUnauthorized, "unauthorized", "missing or wrong token; it is in api.json in the engine's data folder", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) authorized(r *http.Request) bool {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	// ConstantTimeCompare of two empty strings is 1, so an engine without a token must refuse
	// explicitly rather than accept "Bearer ".
	return ok && s.cfg.Token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.Token)) == 1
}
