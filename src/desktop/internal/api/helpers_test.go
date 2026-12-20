// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/download"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/logbook"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/pages"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

const (
	testPort  = 4000
	testToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

var quick = scheduler.Options{Download: download.Options{RetryDelay: time.Millisecond, CheckpointEvery: 20 * time.Millisecond}}

type env struct {
	t      *testing.T
	srv    *testserver.Server
	store  *store.Store
	sched  *scheduler.Scheduler
	api    *Server
	port   int // the port api checks Host against
	folder string
	book   *logbook.Book
	data   string // the data folder: the store and log.json
}

func newEnv(t *testing.T, maxActiveFiles int) *env {
	t.Helper()
	return newEnvWith(t, maxActiveFiles, quick)
}

func newEnvWith(t *testing.T, maxActiveFiles int, opts scheduler.Options) *env {
	t.Helper()
	srv := testserver.New()
	t.Cleanup(srv.Close)
	data := t.TempDir()
	st, err := store.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	settings := store.Defaults()
	settings.MaxActiveFiles = maxActiveFiles
	settings.Folder, settings.CategoryFolders = t.TempDir(), false // category folders are the scheduler's tests
	if err := st.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	sched, err := scheduler.New(st, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sched.Close)
	book, err := logbook.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	pagesBook, err := pages.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, srv: srv, store: st, sched: sched, folder: settings.Folder, port: testPort, book: book, data: data}
	e.api = New(sched, Config{Token: testToken, Port: testPort, Version: "test", Started: time.Now(), Log: book, Pages: pagesBook})
	t.Cleanup(func() { e.api.Close() })
	return e
}

// do sends one request with the right Host and token; change adjusts it first. A string body is
// sent as is, anything else as JSON.
func (e *env) do(method, path string, body any, change ...func(*http.Request)) *httptest.ResponseRecorder {
	e.t.Helper()
	var data []byte
	switch b := body.(type) {
	case nil:
	case string:
		data = []byte(b)
	case []byte:
		data = b
	default:
		var err error
		if data, err = json.Marshal(b); err != nil {
			e.t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", e.port, path), bytes.NewReader(data))
	r.Header.Set("Authorization", "Bearer "+testToken)
	if data != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for _, c := range change {
		c(r)
	}
	w := httptest.NewRecorder()
	e.api.ServeHTTP(w, r)
	return w
}

func decode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("reply is not the JSON expected: %v\n%s", err, w.Body.String())
	}
	return v
}

// errorReply is the error shape of contract 4.
type errorReply struct {
	Error struct {
		Code    string            `json:"code"`
		Message string            `json:"message"`
		Details []json.RawMessage `json:"details"`
	} `json:"error"`
}

// expectError checks the status and the error code, and returns the error.
func expectError(t *testing.T, w *httptest.ResponseRecorder, status int, code string) errorReply {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, want %d\n%s", w.Code, status, w.Body.String())
	}
	e := decode[errorReply](t, w)
	if e.Error.Code != code || e.Error.Message == "" || e.Error.Details == nil {
		t.Fatalf("error = %+v, want code %q, a message and a details array\n%s", e.Error, code, w.Body.String())
	}
	return e
}

func expectStatus(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, want %d\n%s", w.Code, status, w.Body.String())
	}
}

// wait blocks until cond holds, re-checking on every scheduler change, or fails after 20 s.
func (e *env) wait(what string, cond func() bool) {
	e.t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		changed := e.sched.Changed()
		if cond() {
			return
		}
		select {
		case <-changed:
		case <-deadline:
			e.t.Fatalf("timed out waiting until %s", what)
		}
	}
}
