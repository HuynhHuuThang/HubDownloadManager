// SPDX-License-Identifier: GPL-3.0-or-later

// Package api is the engine's local HTTP API (spec contract 4): every client, the Chrome relay,
// the CLI and scripts, drives the scheduler through it. It listens on 127.0.0.1 only, and every
// request must carry the token from api.json, a loopback Host and no Origin (auth.go).
package api

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/logbook"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/pages"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/stream"
)

// maxBody caps a request body. A list of 10 000 items with long signed URLs and headers is a few
// MiB, so this leaves room while stopping a runaway client from filling memory.
const maxBody = 32 << 20

// Config is what the handlers need to know about the running engine.
type Config struct {
	Token   string // the Bearer token; an empty one matches nothing
	Port    int    // the port we listen on, for the Host check
	Version string
	Started time.Time // for /health's uptime

	// For /events; zero values get the defaults. Tests make them small.
	EventsEvery time.Duration // how often batch summaries go out; default 0.5 s
	EventQueue  int           // events one client may have waiting; default 4096
	KeepAlive   time.Duration // a comment line on an idle stream; default 15 s

	// Bridge is the relay's channel, shared with the scheduler, which asks it for cookies. Nil
	// makes one nobody else uses (tests that don't need cookies).
	Bridge *Bridge

	// Reveal opens Explorer on a finished file (POST /jobs/{id}/reveal). Nil is the real Explorer; tests
	// record the path instead.
	Reveal func(path string) error

	// OpenFile opens a finished file in its program (POST /jobs/{id}/open), and TrashFile moves it to
	// the Recycle Bin (POST /jobs/{id}/trash). Nil is the real Windows; tests record the path instead.
	OpenFile  func(path string) error
	TrashFile func(path string) error

	// OpenSite opens a page in Chrome (POST /jobs/{id}/open-site). Nil is the real Chrome; tests record
	// the address instead.
	OpenSite func(address string) error

	// Log is the review log (spec v2 contract 11). Nil: the /log routes answer 501.
	Log *logbook.Book

	// Pages is the Pagination Controller's settings and activity (spec contract 15.5). Nil: the
	// /pages routes answer 501.
	Pages *pages.Book

	// FFmpeg finds ffmpeg, for /health (spec v2 contract 14). Nil: health says it isn't found.
	FFmpeg func() (stream.Tools, error)

	// StartApp starts the desktop app with its window on page ("downloads", "review" or "settings"), for
	// POST /ui/show when no app is connected (spec v2 contract 12, T39). Nil: the route answers 501.
	StartApp func(page string) error

	// Shutdown asks the engine to stop cleanly (POST /shutdown, the desktop app's Exit). Run sets
	// it; nil means this server can't stop itself, and the route answers 501.
	Shutdown func()
}

// Server is the API's http.Handler.
type Server struct {
	sched   *scheduler.Scheduler
	cfg     Config
	hosts   map[string]bool // the Host values we accept, lowercase
	handler http.Handler
	hub     *hub
	bridge  *Bridge

	settingsMu sync.Mutex // one PUT /settings at a time, so two changes can't overwrite each other
}

// New returns the API for sched. Close it to end the event streams.
func New(sched *scheduler.Scheduler, cfg Config) *Server {
	port := strconv.Itoa(cfg.Port)
	cfg.EventsEvery = cmp.Or(cfg.EventsEvery, 500*time.Millisecond)
	cfg.EventQueue = cmp.Or(cfg.EventQueue, 4096)
	cfg.KeepAlive = cmp.Or(cfg.KeepAlive, keepAlive)
	s := &Server{sched: sched, cfg: cfg, hosts: map[string]bool{"127.0.0.1:" + port: true, "localhost:" + port: true}}
	s.bridge = cmp.Or(cfg.Bridge, NewBridge())
	s.hub = newHub(sched, cfg.EventsEvery, cfg.EventQueue, s.bridge.Connected)
	s.bridge.setOnChange(func(bool) { s.hub.browserChanged() }) // lock order: hub, then bridge; the bridge calls without its lock
	if cfg.Log != nil {
		cfg.Log.OnChange(s.hub.logChanged) // lock order: the log's, then the hub's
	}

	mux := http.NewServeMux()
	// Patterns without methods, so a known path with the wrong method gets our JSON 405
	// instead of ServeMux's plain-text one.
	mux.Handle("/v1/health", methods{"GET": s.health})
	mux.Handle("/v1/batches", methods{"GET": s.listBatches, "POST": s.addBatch})
	mux.Handle("/v1/batches/{id}", methods{"GET": s.getBatch, "DELETE": s.deleteBatch})
	mux.Handle("/v1/batches/{id}/{action}", methods{"POST": s.batchAction})
	mux.Handle("/v1/batches/{id}/report", methods{"GET": s.report})
	mux.Handle("/v1/events", methods{"GET": s.events})
	mux.Handle("/v1/jobs", methods{"GET": s.listJobs})
	mux.Handle("/v1/jobs/{id}", methods{"GET": s.getJob, "DELETE": s.deleteJob})
	mux.Handle("/v1/jobs/{id}/{action}", methods{"POST": s.jobAction})
	mux.Handle("/v1/settings", methods{"GET": s.getSettings, "PUT": s.putSettings})
	mux.Handle("/v1/bridge/poll", methods{"POST": s.bridgePoll})
	mux.Handle("/v1/bridge/reply", methods{"POST": s.bridgeAnswer})
	mux.Handle("/v1/shutdown", methods{"POST": s.shutdown})
	mux.Handle("/v1/ui/show", methods{"POST": s.uiShow})
	mux.Handle("/v1/pages/settings", methods{"GET": s.getPagesSettings, "PUT": s.putPagesSettings})
	mux.Handle("/v1/pages/activity", methods{"GET": s.listPagesActivity, "POST": s.addPagesActivity, "DELETE": s.clearPagesActivity})
	mux.Handle("/v1/log", methods{"GET": s.listLog, "POST": s.addLog, "DELETE": s.clearLog})
	mux.Handle("/v1/log/{id}", methods{"PATCH": s.editLog, "DELETE": s.deleteLogEntry})
	mux.Handle("/v1/log/import", methods{"POST": s.importLog})
	mux.Handle("/v1/log/export", methods{"POST": s.exportLog})
	mux.Handle("/v1/log/download", methods{"POST": s.downloadLog})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint: "+r.Method+" "+r.URL.Path, nil)
	})
	s.handler = s.guard(mux)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// Close ends every event stream and bridge poll, so a server shutdown doesn't wait for clients
// to hang up.
func (s *Server) Close() {
	s.hub.close()
	s.bridge.close()
}

// methods routes one path by method.
type methods map[string]http.HandlerFunc

func (m methods) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h, ok := m[r.Method]; ok {
		h(w, r)
		return
	}
	allow := make([]string, 0, len(m))
	for method := range m {
		allow = append(allow, method)
	}
	slices.Sort(allow)
	w.Header().Set("Allow", strings.Join(allow, ", "))
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", r.Method+" is not allowed here; use "+strings.Join(allow, " or "), nil)
}

// writeJSON sends v with status. Replies are never cached and never sniffed as HTML.
func writeJSON(w http.ResponseWriter, status int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) // the client may have gone; nothing useful to do about it
}

// errorBody is contract 4's error shape: {"error": {"code", "message", "details": [...]}}.
type errorBody struct {
	Error apiError `json:"error"`
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details"` // always an array
}

func writeError(w http.ResponseWriter, status int, code, message string, details any) {
	if details == nil {
		details = []any{}
	}
	writeJSON(w, status, errorBody{apiError{Code: code, Message: message, Details: details}})
}

// fail answers a scheduler error with the matching status.
func fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error(), nil)
	case errors.Is(err, scheduler.ErrInvalidState):
		writeError(w, http.StatusConflict, "invalid_state", err.Error(), nil)
	default:
		writeError(w, http.StatusInternalServerError, "internal", err.Error(), nil)
	}
}
