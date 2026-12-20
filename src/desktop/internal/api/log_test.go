// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/logbook"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// chrome plays the extension behind the relay: it polls the bridge and answers token and cookie
// requests from what this Chrome session holds, by exact URL. It stops when the test ends, and
// counts the token requests it got.
func chrome(t *testing.T, b *Bridge, tokens, cookies map[string]string) *atomic.Int32 {
	t.Helper()
	asked := &atomic.Int32{}
	b.PollWait = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			for _, r := range b.poll(ctx) {
				switch r.Kind {
				case kindToken:
					asked.Add(1)
					b.answer([]bridgeReply{{ID: r.ID, Token: tokens[r.URL]}})
				case kindCookies:
					b.answer([]bridgeReply{{ID: r.ID, Cookie: cookies[r.URL]}})
				}
			}
		}
	}()
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(5 * time.Second)
	for !b.Connected() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	return asked
}

// noSecretOnDisk fails if any file under dir holds one of the values.
func noSecretOnDisk(t *testing.T, dir string, values ...string) {
	t.Helper()
	filepath.Walk(dir, func(path string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return nil
		}
		data, _ := os.ReadFile(path)
		for _, v := range values {
			if bytes.Contains(data, []byte(v)) {
				t.Errorf("%s holds %q", path, v)
			}
		}
		return nil
	})
}

func logEntries(t *testing.T, e *env) []logbook.Entry {
	t.Helper()
	w := e.do("GET", "/v1/log", nil)
	expectStatus(t, w, 200)
	return decode[[]logbook.Entry](t, w)
}

// Spec v2 contract 11: add (one, or many), list in order, edit, delete, clear. A token that comes
// with an entry stays in memory; the entry keeps only hasAuthorization; a Cookie is dropped.
func TestLogRoutes(t *testing.T) {
	e := newEnv(t, 1)
	if got := logEntries(t, e); len(got) != 0 {
		t.Fatalf("a new log: %v", got)
	}
	expectStatus(t, e.do("POST", "/v1/log", map[string]any{"url": "https://cdn.example/a.mp4", "kind": "media",
		"headers": map[string]string{"Referer": "https://site.example/a", "Authorization": "Bearer SECRET-A", "Cookie": "sid=SECRET-C"}}), 200)
	w := e.do("POST", "/v1/log", []map[string]any{
		{"url": "https://cdn.example/b.m3u8", "kind": "playlist", "tag": "HLS", "title": "B"},
		{"url": "https://cdn.example/a.mp4", "kind": "media"}, // again: stays as first logged
	})
	expectStatus(t, w, 200)
	if got := decode[map[string]int](t, w); got["added"] != 1 || got["changed"] != 0 {
		t.Fatalf("second add: %v", got)
	}
	got := logEntries(t, e)
	if len(got) != 2 || got[0].URL != "https://cdn.example/a.mp4" || !got[0].HasAuthorization || got[1].Tag != "HLS" {
		t.Fatalf("log = %+v", got)
	}
	if h := got[0].Headers; len(h) != 1 || h["Referer"] != "https://site.example/a" {
		t.Fatalf("headers kept: %v", h)
	}
	noSecretOnDisk(t, e.data, "SECRET-A", "SECRET-C")
	if e.book.Token(got[0].ID) != "Bearer SECRET-A" {
		t.Fatal("the token isn't in memory")
	}

	// Edit: checked like a list item's fileName and folder.
	w = e.do("PATCH", "/v1/log/"+got[0].ID, map[string]any{"fileName": "talk.mp4", "folder": "trip"})
	expectStatus(t, w, 200)
	if ed := decode[logbook.Entry](t, w); ed.FileName != "talk.mp4" || ed.Folder != "trip" {
		t.Fatalf("edited: %+v", ed)
	}
	r := expectError(t, e.do("PATCH", "/v1/log/"+got[0].ID, map[string]any{"folder": "../out"}), 400, "invalid_entries")
	if len(r.Error.Details) == 0 || !strings.Contains(string(r.Error.Details[0]), `"field":"folder"`) {
		t.Fatalf("bad folder: %+v", r)
	}
	expectError(t, e.do("PATCH", "/v1/log/0123456789abcdef", map[string]any{"fileName": "x"}), 404, "not_found")
	expectError(t, e.do("POST", "/v1/log", map[string]any{"url": "file:///C:/secret.txt"}), 400, "invalid_entries")

	expectStatus(t, e.do("DELETE", "/v1/log/"+got[1].ID, nil), 204)
	expectError(t, e.do("DELETE", "/v1/log/"+got[1].ID, nil), 404, "not_found")
	expectStatus(t, e.do("DELETE", "/v1/log", nil), 204)
	if len(logEntries(t, e)) != 0 || e.book.Token(got[0].ID) != "" {
		t.Fatal("clear left entries or a token")
	}
}

// Import checks the list like hubdl validate (every problem with its item); tokens stay in memory,
// cookies are left out; playlists are tagged. Export without the opt-in has no credentials and passes
// the check; with it, the token is back and Chrome's cookies are added.
func TestLogImportAndExport(t *testing.T) {
	e := newEnv(t, 1)
	list := map[string]any{"format": "hubdownload.list", "version": 1, "includesCredentials": true, "items": []map[string]any{
		{"url": "https://cdn.example/1.mp4", "headers": map[string]string{"Authorization": "Bearer IMPORTED-TOKEN", "Referer": "https://s/1"}},
		{"url": "https://cdn.example/2.mp4", "headers": map[string]string{"Cookie": "sid=IMPORTED-COOKIE"}},
		{"url": "https://cdn.example/3.mp4", "cookies": []map[string]any{{"name": "k", "value": "IMPORTED-JAR"}}},
		{"url": "https://cdn.example/live/master.m3u8"},
	}}
	w := e.do("POST", "/v1/log/import", list)
	expectStatus(t, w, 200)
	reply := decode[map[string]any](t, w)
	if reply["added"] != 4.0 || reply["credentialsLeftOut"] != 2.0 {
		t.Fatalf("import: %v", reply)
	}
	got := logEntries(t, e)
	if !got[0].HasAuthorization || !got[0].Imported || got[3].Kind != "playlist" || got[3].Tag != "HLS" || got[1].Headers != nil {
		t.Fatalf("imported: %+v", got)
	}
	noSecretOnDisk(t, e.data, "IMPORTED-TOKEN", "IMPORTED-COOKIE", "IMPORTED-JAR")
	r := expectError(t, e.do("POST", "/v1/log/import", map[string]any{"items": []map[string]any{{"url": "https://ok/1.mp4"}, {"url": "nope"}}}), 400, "invalid_list")
	if len(r.Error.Details) == 0 || !strings.Contains(r.Error.Message, "error") {
		t.Fatalf("a bad list: %+v", r)
	}

	ids := []string{got[0].ID, got[3].ID}
	w = e.do("POST", "/v1/log/export", map[string]any{"ids": ids})
	expectStatus(t, w, 200)
	plain := decode[struct {
		Count int    `json:"count"`
		Text  string `json:"text"`
	}](t, w)
	if plain.Count != 2 || strings.Contains(plain.Text, "IMPORTED-TOKEN") || strings.Contains(plain.Text, "Authorization") {
		t.Fatalf("plain export: %+v", plain)
	}
	if _, problems := listformat.Parse([]byte(plain.Text)); listformat.HasErrors(problems) {
		t.Fatalf("the export doesn't pass hubdl validate: %v", problems)
	}

	chrome(t, e.api.bridge, nil, map[string]string{"https://cdn.example/1.mp4": "sid=LIVE"})
	w = e.do("POST", "/v1/log/export", map[string]any{"ids": ids, "withCredentials": true})
	expectStatus(t, w, 200)
	full := decode[struct {
		Text      string   `json:"text"`
		Recapture []string `json:"recapture"`
	}](t, w)
	if !strings.Contains(full.Text, "Bearer IMPORTED-TOKEN") || !strings.Contains(full.Text, "sid=LIVE") || len(full.Recapture) != 0 {
		t.Fatalf("export with credentials: %+v", full)
	}
}

// Tokens log mode captured stay in Chrome: the engine asks for them through the bridge (a `token`
// request). With Chrome closed, or Chrome not having it, the entry needs re-capture.
func TestLogTokensComeFromChrome(t *testing.T) {
	e := newEnv(t, 1)
	url := "https://cdn.example/members.mp4"
	expectStatus(t, e.do("POST", "/v1/log", map[string]any{"url": url, "kind": "media", "hasAuthorization": true}), 200)
	id := logEntries(t, e)[0].ID
	export := func() (string, []string) {
		w := e.do("POST", "/v1/log/export", map[string]any{"ids": []string{id}, "withCredentials": true})
		expectStatus(t, w, 200)
		r := decode[struct {
			Text      string   `json:"text"`
			Recapture []string `json:"recapture"`
		}](t, w)
		return r.Text, r.Recapture
	}
	if text, recapture := export(); strings.Contains(text, "Authorization") || len(recapture) != 1 || recapture[0] != id {
		t.Fatalf("Chrome closed: recapture %v\n%s", recapture, text)
	}
	asked := chrome(t, e.api.bridge, map[string]string{url: "Bearer FROM-CHROME"}, nil)
	if text, recapture := export(); !strings.Contains(text, "Bearer FROM-CHROME") || len(recapture) != 0 {
		t.Fatalf("Chrome has it: recapture %v\n%s", recapture, text)
	}
	// A plain export never asks Chrome for a token: it would only be thrown away.
	before := asked.Load()
	w := e.do("POST", "/v1/log/export", map[string]any{"ids": []string{id}})
	expectStatus(t, w, 200)
	if plain := decode[struct {
		Recapture []string `json:"recapture"`
	}](t, w); len(plain.Recapture) != 0 || asked.Load() != before {
		t.Fatalf("a plain export asked Chrome %d times, recapture %v", asked.Load()-before, plain.Recapture)
	}
	noSecretOnDisk(t, e.data, "FROM-CHROME")
}

// Download makes a batch from entries, with their tokens (stored encrypted with the batch, never in
// the open) and their edited names; one Chrome doesn't have is reported for re-capture.
func TestLogDownload(t *testing.T) {
	e := newEnv(t, 2)
	content := testserver.Bytes(50_000)
	url := e.srv.Handle("/members/clip.mp4", &testserver.File{Content: content})
	other := e.srv.Handle("/other.mp4", &testserver.File{Content: content})
	expectStatus(t, e.do("POST", "/v1/log", []map[string]any{
		{"url": url, "kind": "media", "headers": map[string]string{"Authorization": "Bearer DOWNLOAD-TOKEN"}},
		{"url": other, "kind": "media", "hasAuthorization": true},
	}), 200)
	got := logEntries(t, e)
	name := "renamed.mp4"
	expectStatus(t, e.do("PATCH", "/v1/log/"+got[0].ID, map[string]any{"fileName": name}), 200)
	w := e.do("POST", "/v1/log/download", map[string]any{"ids": []string{got[0].ID, got[1].ID}, "settings": map[string]any{"maxActiveFiles": 2}})
	expectStatus(t, w, 201)
	reply := decode[struct {
		BatchID   string   `json:"batchId"`
		Recapture []string `json:"recapture"`
	}](t, w)
	if reply.BatchID == "" || len(reply.Recapture) != 1 || reply.Recapture[0] != got[1].ID {
		t.Fatalf("download: %+v", reply)
	}
	e.wait("the batch finishes", func() bool { sum, _ := e.sched.Batch(reply.BatchID); return sum.Finished })
	reqs := e.srv.Requests("/members/clip.mp4")
	if len(reqs) == 0 || reqs[0].Authorization != "Bearer DOWNLOAD-TOKEN" {
		t.Fatalf("the download didn't carry the token: %+v", reqs)
	}
	if _, err := os.Stat(filepath.Join(e.folder, name)); err != nil {
		t.Fatalf("the edited name wasn't used: %v", err)
	}
	noSecretOnDisk(t, e.data, "DOWNLOAD-TOKEN")
	expectError(t, e.do("POST", "/v1/log/download", map[string]any{"ids": []string{"nothing"}}), 400, "invalid_request")
	expectError(t, e.do("POST", "/v1/log/download", map[string]any{"ids": []string{got[0].ID}, "settings": map[string]any{"maxBytesPerSecond": 1 << 20}}), 400, "invalid_settings")
}

// The log event (spec v2 contract 11): every change, so the app's review window stays live.
func TestLogEvents(t *testing.T) {
	e := newEnvWith(t, 1, scheduler.Options{Download: quick.Download})
	base := e.listen(func(c *Config) { c.Log = e.book })
	events := openEvents(t, base)
	next(t, events, "the browser event", func(event) bool { return true })
	e.post(base, "/v1/log", map[string]any{"url": "https://cdn.example/e.mp4", "kind": "media"})
	var change logbook.Change
	next(t, events, "the add", func(ev event) bool {
		return ev.name == "log" && json.Unmarshal(ev.data, &change) == nil && len(change.Added) == 1
	})
	if change.Added[0].URL != "https://cdn.example/e.mp4" || change.Changed == nil || change.Removed == nil {
		t.Fatalf("event %+v", change)
	}
	expectStatus(t, e.do("DELETE", "/v1/log", nil), 204)
	next(t, events, "the clear", func(ev event) bool {
		var c logbook.Change
		return ev.name == "log" && json.Unmarshal(ev.data, &c) == nil && len(c.Removed) == 1 && c.Removed[0] == logbook.ID("https://cdn.example/e.mp4")
	})
}
