// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/download"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// maxName is the longest batch name, in bytes.
const maxName = 200

// health is GET /health, the one endpoint without a token, so clients can find the engine.
// With ?nonce=<32–128 hex digits> it adds proof = HealthProof(token, nonce): the client checks
// it before sending the token, so whatever answers on a stale port in api.json never gets it.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	reply := map[string]any{
		"version":          s.cfg.Version,
		"uptime":           int64(time.Since(s.cfg.Started).Seconds()),
		"browserConnected": s.bridge.Connected(),
		"ffmpeg":           s.ffmpeg(),
	}
	if nonce := r.URL.Query().Get("nonce"); nonce != "" {
		if !nonceRE.MatchString(nonce) {
			writeError(w, http.StatusBadRequest, "invalid_request", "nonce must be 32 to 128 hex digits", nil)
			return
		}
		if s.cfg.Token != "" {
			reply["proof"] = HealthProof(s.cfg.Token, nonce)
		}
	}
	writeJSON(w, http.StatusOK, reply)
}

// shutdown is POST /shutdown: the engine replies 202, then stops as Ctrl+C would, letting the
// downloads save their progress. The token is required like everywhere else.
func (s *Server) shutdown(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Shutdown == nil {
		writeError(w, http.StatusNotImplemented, "not_supported", "this engine can't be stopped through the API", nil)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"stopping": true})
	s.cfg.Shutdown() // only cancels a context; the server waits for this reply to finish
}

// ffmpegInfo is /health's ffmpeg: whether stream jobs can be joined, and with which version.
type ffmpegInfo struct {
	Found   bool   `json:"found"`
	Version string `json:"version,omitempty"`
}

func (s *Server) ffmpeg() ffmpegInfo {
	if s.cfg.FFmpeg == nil {
		return ffmpegInfo{}
	}
	t, err := s.cfg.FFmpeg()
	if err != nil {
		return ffmpegInfo{}
	}
	return ffmpegInfo{Found: true, Version: t.Version}
}

var nonceRE = regexp.MustCompile(`^[0-9a-fA-F]{32,128}$`)

// HealthProof is what an engine with this token answers to a health nonce.
func HealthProof(token, nonce string) string {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte("hubdl-health:" + nonce))
	return hex.EncodeToString(mac.Sum(nil))
}

// addBatch is POST /batches: {list, settings?, name?} → 201 {batchId, jobIds, warnings}. A bad
// list or bad settings gives 400 with every problem of both, so one try can fix them all.
func (s *Server) addBatch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		List     json.RawMessage `json:"list"`
		Settings json.RawMessage `json:"settings"`
		Name     string          `json:"name"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if len(body.List) == 0 || string(body.List) == "null" {
		writeError(w, http.StatusBadRequest, "invalid_request", `"list" is required: a list in the hubdownload.list format`, nil)
		return
	}
	s.addList(w, body.List, body.Settings, body.Name, nil)
}

// addList adds a batch from a list and its settings overrides, as POST /batches does, and answers
// 201 with extra fields added to the reply (POST /log/download's recapture), or the 400 that says
// every problem.
func (s *Server) addList(w http.ResponseWriter, rawList, rawSettings json.RawMessage, name string, extra map[string]any) {
	name = strings.TrimSpace(name)
	if len(name) > maxName {
		writeError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf(`"name" is %d bytes; the most is %d`, len(name), maxName), nil)
		return
	}

	list, problems := listformat.Parse(rawList)
	settings, err := s.sched.Settings().ForBatch(rawSettings)
	settingsProblems := asProblems(err, "settings")
	if err == nil && settings.CACert != "" {
		// Read it now, so a wrong path fails here rather than on every job.
		if _, err = download.LoadCA(settings.CACert); err != nil {
			settingsProblems = []listformat.Problem{{Item: -1, Field: "settings.caCert", Severity: listformat.Error, Message: err.Error()}}
		}
	}
	if list == nil || err != nil {
		code, found := "invalid_settings", []string{}
		if list == nil {
			code, found = "invalid_list", append(found, countErrors(problems)+" in the list")
		}
		if err != nil {
			found = append(found, countErrors(settingsProblems)+" in the settings")
		}
		writeError(w, http.StatusBadRequest, code, strings.Join(found, " and "), append(problems, settingsProblems...))
		return
	}

	b, err := s.sched.AddBatch(list, settings, name)
	if errors.Is(err, scheduler.ErrCredentials) {
		writeError(w, http.StatusBadRequest, "credentials_unsupported", err.Error(), nil)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	warnings := []listformat.Problem{}
	for _, p := range problems {
		if p.Severity == listformat.Warning {
			warnings = append(warnings, p)
		}
	}
	w.Header().Set("Location", "/v1/batches/"+b.ID)
	reply := map[string]any{"batchId": b.ID, "jobIds": b.JobIDs, "warnings": warnings}
	for k, v := range extra {
		reply[k] = v
	}
	writeJSON(w, http.StatusCreated, reply)
}

// asProblems turns a settings error into list-style problems under prefix, so the details of one
// 400 all have one shape.
func asProblems(err error, prefix string) []listformat.Problem {
	var v store.ValidationError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &v):
		out := make([]listformat.Problem, len(v))
		for i, f := range v {
			out[i] = listformat.Problem{Item: -1, Field: prefix + "." + f.Field, Severity: listformat.Error, Message: f.Message}
		}
		return out
	default: // not an object, a wrong type or an unknown field
		return []listformat.Problem{{Item: -1, Field: prefix, Severity: listformat.Error, Message: err.Error()}}
	}
}

func countErrors(ps []listformat.Problem) string {
	n := 0
	for _, p := range ps {
		if p.Severity == listformat.Error {
			n++
		}
	}
	if n == 1 {
		return "1 error"
	}
	return fmt.Sprintf("%d errors", n)
}

func (s *Server) listBatches(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, orEmpty(s.sched.Batches()))
}

func (s *Server) getBatch(w http.ResponseWriter, r *http.Request) {
	sum, err := s.sched.Batch(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sum)
}

// deleteBatch forgets a batch and its jobs; downloaded files are kept.
func (s *Server) deleteBatch(w http.ResponseWriter, r *http.Request) {
	if err := s.sched.ForgetBatch(r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// batchAction is POST /batches/{id}/{pause|resume|cancel|retry} → the batch's summary. Running
// jobs stop asynchronously, so the summary may still count them as running.
func (s *Server) batchAction(w http.ResponseWriter, r *http.Request) {
	act, ok := map[string]func(string) error{
		"pause": s.sched.PauseBatch, "resume": s.sched.ResumeBatch, "cancel": s.sched.CancelBatch, "retry": s.sched.RetryBatch,
	}[r.PathValue("action")]
	if !ok {
		unknownAction(w, r)
		return
	}
	id := r.PathValue("id")
	if err := act(id); err != nil {
		fail(w, err)
		return
	}
	s.getBatch(w, r)
}

var states = map[store.JobState]bool{
	store.StateQueued: true, store.StateWaiting: true, store.StateProbing: true, store.StateDownloading: true,
	store.StateVerifying: true, store.StateDone: true, store.StateFailed: true, store.StatePaused: true, store.StateCanceled: true,
	store.StateResolving: true, store.StateJoining: true,
}

// listJobs is GET /jobs?batch=&state=: every job in queue order, or those of one batch, in one state.
func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	batch, state := q.Get("batch"), store.JobState(q.Get("state"))
	if state != "" && !states[state] {
		writeError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("unknown state %q", state), nil)
		return
	}
	if batch != "" {
		if _, err := s.sched.Batch(batch); err != nil {
			fail(w, err)
			return
		}
	}
	out := []store.JobRecord{}
	for _, j := range s.sched.Jobs(batch) {
		if state == "" || j.State == state {
			out = append(out, j)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
	j, err := s.sched.Job(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

// deleteJob forgets a job. A running one is stopped first; a done job's file is kept.
func (s *Server) deleteJob(w http.ResponseWriter, r *http.Request) {
	if err := s.sched.Forget(r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// jobAction is POST /jobs/{id}/{pause|resume|cancel|retry} → the job. A running job stops
// asynchronously, so the reply may still show it running.
func (s *Server) jobAction(w http.ResponseWriter, r *http.Request) {
	switch r.PathValue("action") {
	case "reveal":
		s.reveal(w, r)
		return
	case "open":
		s.openFile(w, r)
		return
	case "trash":
		s.trashFile(w, r)
		return
	case "open-site":
		s.openSite(w, r)
		return
	}
	act, ok := map[string]func(string) error{
		"pause": s.sched.Pause, "resume": s.sched.Resume, "cancel": s.sched.Cancel, "retry": s.sched.Retry,
	}[r.PathValue("action")]
	if !ok {
		unknownAction(w, r)
		return
	}
	if err := act(r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	s.getJob(w, r)
}

func unknownAction(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("unknown action %q; use pause, resume, cancel or retry (or reveal, open, trash or open-site, for a job)", r.PathValue("action")), nil)
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.sched.Settings())
}

// putSettings changes the fields the body names and keeps the others. Unknown fields and
// out-of-range values give 400 with every bad field, and change nothing.
func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	data, ok := readBody(w, r)
	if !ok {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	next, err := s.sched.Settings().Apply(data)
	if err != nil {
		var v store.ValidationError
		if errors.As(err, &v) {
			writeError(w, http.StatusBadRequest, "invalid_settings", err.Error(), []store.FieldError(v))
		} else {
			writeError(w, http.StatusBadRequest, "invalid_settings", err.Error(), nil)
		}
		return
	}
	if err := s.sched.SetSettings(next); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, next)
}

// readBody reads at most maxBody bytes, answering 413 past that.
func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", fmt.Sprintf("the body is larger than %d MiB", maxBody>>20), nil)
		return nil, false
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "reading the body: "+err.Error(), nil)
		return nil, false
	}
	// Windows PowerShell 5.1 starts the files it writes as UTF-8 with a byte order mark (T24); list files may
	// start with one too (contract 1), so a body may.
	return bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}), true
}

// readJSON decodes the body as one JSON object into v, rejecting unknown fields.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	data, ok := readBody(w, r)
	if !ok {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil && dec.Decode(&struct{}{}) != io.EOF {
		err = errors.New("extra data after the JSON object")
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "the body is not the JSON expected: "+err.Error(), nil)
		return false
	}
	return true
}

// orEmpty makes a nil slice encode as [] rather than null.
func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
