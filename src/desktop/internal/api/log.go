// SPDX-License-Identifier: GPL-3.0-or-later

package api

// The review log's routes (spec v2 contract 11). Log mode in Chrome adds to it; the desktop app's
// review window reads, edits, imports, exports and downloads from it. Entries are named by their
// ids, never by their URL in a path.
//
// Tokens: an entry that had an Authorization header keeps only hasAuthorization. When an export with
// credentials or a download needs the value, it comes from this engine's memory (an imported list
// brought it) or from Chrome through the bridge (a `token` request), and is used at once, never
// saved. When neither has it, the entry is reported as needing re-capture, as v1 did.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/download"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/logbook"
)

func (s *Server) noLog(w http.ResponseWriter) bool {
	if s.cfg.Log == nil {
		writeError(w, http.StatusNotImplemented, "not_supported", "this engine has no review log", nil)
		return true
	}
	return false
}

// listLog is GET /log: every entry, in the order logged.
func (s *Server) listLog(w http.ResponseWriter, r *http.Request) {
	if s.noLog(w) {
		return
	}
	writeJSON(w, http.StatusOK, s.cfg.Log.Entries())
}

// addLog is POST /log: one entry or an array of them, as log mode captures them. A token among the
// headers is kept in memory and dropped from the entry; a Cookie is dropped.
func (s *Server) addLog(w http.ResponseWriter, r *http.Request) {
	if s.noLog(w) {
		return
	}
	data, ok := readBody(w, r)
	if !ok {
		return
	}
	var entries []logbook.Entry
	trimmed := strings.TrimSpace(string(data))
	var err error
	if strings.HasPrefix(trimmed, "[") {
		err = json.Unmarshal(data, &entries)
	} else {
		var one logbook.Entry
		err = json.Unmarshal(data, &one)
		entries = []logbook.Entry{one}
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "want a log entry or an array of them: "+err.Error(), nil)
		return
	}
	tokens := map[string]string{}
	for _, e := range entries {
		if auth, _ := logbook.Credentials(e.Headers); auth != "" {
			tokens[e.URL] = auth
		}
	}
	checked, problems := logbook.Check(entries)
	if listformat.HasErrors(problems) {
		writeError(w, http.StatusBadRequest, "invalid_entries", countErrors(problems)+" in the entries", problems)
		return
	}
	c, err := s.cfg.Log.Add(checked, tokens)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"added": len(c.Added), "changed": len(c.Changed)})
}

// editLog is PATCH /log/{id}: {fileName, folder}; a field left out stays, "" clears it.
func (s *Server) editLog(w http.ResponseWriter, r *http.Request) {
	if s.noLog(w) {
		return
	}
	var body struct {
		FileName *string `json:"fileName"`
		Folder   *string `json:"folder"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	e, err := s.cfg.Log.Edit(r.PathValue("id"), body.FileName, body.Folder)
	var pe *logbook.ProblemsError
	switch {
	case errors.Is(err, logbook.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error(), nil)
	case errors.As(err, &pe):
		writeError(w, http.StatusBadRequest, "invalid_entries", pe.Error(), pe.Problems)
	case err != nil:
		fail(w, err)
	default:
		writeJSON(w, http.StatusOK, e)
	}
}

// deleteLogEntry is DELETE /log/{id}.
func (s *Server) deleteLogEntry(w http.ResponseWriter, r *http.Request) {
	if s.noLog(w) {
		return
	}
	c, err := s.cfg.Log.Delete([]string{r.PathValue("id")})
	switch {
	case err != nil:
		fail(w, err)
	case len(c.Removed) == 0:
		writeError(w, http.StatusNotFound, "not_found", logbook.ErrNotFound.Error(), nil)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// clearLog is DELETE /log: every entry, and every kept token.
func (s *Server) clearLog(w http.ResponseWriter, r *http.Request) {
	if s.noLog(w) {
		return
	}
	if _, err := s.cfg.Log.Clear(); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// importLog is POST /log/import: a list file, checked like hubdl validate checks it (every problem
// with its item). Its Authorization headers are kept in memory only; its cookies and Cookie headers
// are left out (the browser gives cookies live).
func (s *Server) importLog(w http.ResponseWriter, r *http.Request) {
	if s.noLog(w) {
		return
	}
	data, ok := readBody(w, r)
	if !ok {
		return
	}
	list, problems := listformat.Parse(data)
	if list == nil {
		writeError(w, http.StatusBadRequest, "invalid_list", countErrors(problems)+" in the list", problems)
		return
	}
	now := time.Now().UTC().Truncate(time.Second)
	var entries []logbook.Entry
	tokens := map[string]string{}
	leftOut := 0
	for _, it := range list.Items {
		auth, hadCookie := logbook.Credentials(it.Headers)
		if hadCookie || len(it.Cookies) > 0 {
			leftOut++
		}
		if auth != "" {
			tokens[it.URL] = auth
		}
		e := logbook.Entry{
			URL: it.URL, Page: it.Page, Title: it.Title, FileName: it.FileName, Folder: it.Folder,
			ContentType: it.ContentType, Size: it.Size, CapturedAt: it.CapturedAt, ExpiresAt: it.ExpiresAt,
			Headers: it.Headers, Kind: "media", Imported: true,
		}
		if e.CapturedAt.IsZero() {
			e.CapturedAt = now
		}
		if download.IsStream(it.URL, it.ContentType) {
			e.Kind, e.Tag = "playlist", streamTag(it.URL, it.ContentType)
		}
		entries = append(entries, e)
	}
	checked, more := logbook.Check(entries) // drops the credentials from the headers
	if listformat.HasErrors(more) {
		writeError(w, http.StatusBadRequest, "invalid_list", countErrors(more)+" in the list", more)
		return
	}
	c, err := s.cfg.Log.Add(checked, tokens)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"added": len(c.Added), "already": len(entries) - len(c.Added), "credentialsLeftOut": leftOut,
		"warnings": warningsOf(problems),
	})
}

// streamTag is HLS or DASH, as the extension's detect.js tags playlists.
func streamTag(url, contentType string) string {
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "dash+xml") || strings.HasSuffix(strings.ToLower(strings.SplitN(url, "?", 2)[0]), ".mpd") {
		return "DASH"
	}
	return "HLS"
}

// exportLog is POST /log/export: {ids, withCredentials} → {count, text, recapture}. text is the list
// file (listformat.Export). With credentials, each item gets its token and the cookies Chrome would send
// now; entries whose token can't be had are listed in recapture (exported without it).
func (s *Server) exportLog(w http.ResponseWriter, r *http.Request) {
	if s.noLog(w) {
		return
	}
	var body struct {
		IDs             []string `json:"ids"`
		WithCredentials bool     `json:"withCredentials"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	entries := s.cfg.Log.Get(body.IDs)
	if len(entries) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "nothing to export: no log entries with those ids", nil)
		return
	}
	l, recapture := s.listOf(r.Context(), entries, body.WithCredentials, body.WithCredentials)
	text, err := listformat.Export(l, body.WithCredentials, time.Now())
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": len(entries), "text": string(text), "recapture": recapture})
}

// downloadLog is POST /log/download: {ids, settings, name} → a batch, as POST /batches makes one. The
// tokens go along (stored encrypted with the batch); cookies come live when it downloads.
func (s *Server) downloadLog(w http.ResponseWriter, r *http.Request) {
	if s.noLog(w) {
		return
	}
	var body struct {
		IDs      []string        `json:"ids"`
		Settings json.RawMessage `json:"settings"`
		Name     string          `json:"name"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	entries := s.cfg.Log.Get(body.IDs)
	if len(entries) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "nothing to download: no log entries with those ids", nil)
		return
	}
	l, recapture := s.listOf(r.Context(), entries, true, false)
	data, err := json.Marshal(l)
	if err != nil {
		fail(w, err)
		return
	}
	s.addList(w, data, body.Settings, body.Name, map[string]any{"recapture": recapture})
}

// listOf turns entries into a list: their fields, with each kept token (withTokens) and the browser's
// cookies now (withCookies). recapture lists the entries that had a token nobody has any more.
func (s *Server) listOf(ctx context.Context, entries []logbook.Entry, withTokens, withCookies bool) (*listformat.List, []string) {
	l := &listformat.List{Format: listformat.Format, Version: listformat.Version}
	recapture := []string{}
	for _, e := range entries {
		it := listformat.Item{
			URL: e.URL, Page: e.Page, Title: e.Title, FileName: e.FileName, Folder: e.Folder, ContentType: e.ContentType,
			Size: e.Size, CapturedAt: e.CapturedAt, ExpiresAt: e.ExpiresAt,
		}
		if e.Kind == "playlist" {
			it.Size = 0 // the playlist's own size isn't the video's
		}
		headers := map[string]string{}
		for k, v := range e.Headers {
			headers[k] = v
		}
		if withTokens && e.HasAuthorization {
			if tok := s.tokenFor(ctx, e); tok != "" {
				headers["Authorization"] = tok
				l.IncludesCredentials = true
			} else {
				recapture = append(recapture, e.ID)
			}
		}
		if withCookies && s.bridge.Connected() {
			if c, err := s.bridge.Cookies(ctx, e.URL); err == nil && c != "" {
				headers["Cookie"] = c
				l.IncludesCredentials = true
			}
		}
		if len(headers) > 0 {
			it.Headers = headers
		}
		l.Items = append(l.Items, it)
	}
	return l, recapture
}

// tokenFor is an entry's Authorization: kept in memory, or Chrome's (a `token` request); "" when
// neither has it.
func (s *Server) tokenFor(ctx context.Context, e logbook.Entry) string {
	if tok := s.cfg.Log.Token(e.ID); tok != "" {
		return tok
	}
	tok, err := s.bridge.Token(ctx, e.URL)
	if err != nil {
		return ""
	}
	return tok
}

// warningsOf is the warnings among problems, never nil.
func warningsOf(problems []listformat.Problem) []listformat.Problem {
	out := []listformat.Problem{}
	for _, p := range problems {
		if p.Severity == listformat.Warning {
			out = append(out, p)
		}
	}
	return out
}
