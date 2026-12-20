// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/logbook"
)

const (
	clipURL  = "http://127.0.0.1:1/auth/clip.mp4" // captured with an Authorization header: the token is in Chrome. Port 1: nothing answers
	videoURL = "http://127.0.0.1:1/videos/demo.mp4"
	listURL  = "http://127.0.0.1:1/streams/hls/master.m3u8"
)

// reviewApp is a running fake engine whose log holds what log mode in Chrome sends: three entries,
// one of them with a token (hasAuthorization, the value staying in Chrome).
func reviewApp(t *testing.T) (*App, *client.Client, map[string]string) {
	t.Helper()
	f := newFakeEngine(t)
	app := &App{link: f.link()}
	if s := app.Status(); !s.Connected {
		t.Fatalf("status = %+v", s)
	}
	c, err := client.Connect(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	entries := `[
		{"url":"` + clipURL + `","kind":"media","page":"http://127.0.0.1:1/auth/","hasAuthorization":true},
		{"url":"` + videoURL + `","kind":"media","headers":{"Referer":"http://127.0.0.1:1/"}},
		{"url":"` + listURL + `","kind":"playlist","tag":"HLS"}]`
	if status, _, data, err := c.SendRaw(context.Background(), "POST", "/log", []byte(entries)); err != nil || status != 200 {
		t.Fatalf("POST /log = %d %s %v", status, data, err)
	}
	ids := map[string]string{}
	for _, u := range []string{clipURL, videoURL, listURL} {
		ids[u] = logbook.ID(u)
	}
	return app, c, ids
}

// chromeAnswers plays the extension behind the relay until the test ends: it polls the bridge and
// gives tokens and cookies. It counts the token requests.
func chromeAnswers(t *testing.T, c *client.Client, tokens, cookies map[string]string) *atomic.Int32 {
	asked := &atomic.Int32{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			_, _, data, err := c.SendRaw(ctx, "POST", "/bridge/poll", []byte(`{}`))
			if err != nil {
				return
			}
			var polled struct {
				Requests []struct{ ID, Kind, URL string }
			}
			json.Unmarshal(data, &polled)
			var replies []map[string]string
			for _, r := range polled.Requests {
				switch r.Kind {
				case "token":
					asked.Add(1)
					replies = append(replies, map[string]string{"id": r.ID, "token": tokens[r.URL]})
				case "cookies":
					replies = append(replies, map[string]string{"id": r.ID, "cookie": cookies[r.URL]})
				}
			}
			if len(replies) > 0 {
				body, _ := json.Marshal(map[string]any{"replies": replies})
				c.SendRaw(ctx, "POST", "/bridge/reply", body)
			}
		}
	}()
	return asked
}

// The window lists the log, edits names and folders, deletes and clears.
func TestReviewListEditDeleteClear(t *testing.T) {
	app, _, ids := reviewApp(t)
	log, err := app.Log()
	if err != nil || len(log) != 3 || log[0].URL != clipURL || !log[0].HasAuthorization || log[2].Tag != "HLS" {
		t.Fatalf("Log = %+v, %v", log, err)
	}
	e, err := app.EditLog(ids[videoURL], "fileName", "my video.mp4")
	if err != nil || e.FileName != "my video.mp4" {
		t.Fatalf("EditLog fileName = %+v, %v", e, err)
	}
	if e, err = app.EditLog(ids[videoURL], "folder", "films/2026"); err != nil || e.Folder != "films/2026" || e.FileName != "my video.mp4" {
		t.Fatalf("EditLog folder = %+v, %v", e, err)
	}
	// The engine's refusal comes back with its problem.
	if _, err := app.EditLog(ids[videoURL], "folder", "../outside"); err == nil || !strings.Contains(err.Error(), "folder") {
		t.Errorf("a folder going up was saved: %v", err)
	}
	// What no box can send is refused here, before the engine.
	var ae *client.APIError
	for _, tc := range [][3]string{{ids[videoURL], "url", "http://x/"}, {ids[videoURL], "hasAuthorization", "true"}, {"../log", "fileName", "x"}, {"", "fileName", "x"}} {
		if _, err := app.EditLog(tc[0], tc[1], tc[2]); err == nil || errors.As(err, &ae) {
			t.Errorf("EditLog(%q, %q) reached the engine: %v", tc[0], tc[1], err)
		}
	}

	if n, err := app.DeleteLog([]string{ids[videoURL], logbook.ID("http://gone.example/")}); err != nil || n != 1 {
		t.Fatalf("DeleteLog = %d, %v; want 1 deleted, the unknown one ignored", n, err)
	}
	if _, err := app.DeleteLog([]string{"../x"}); err == nil || errors.As(err, &ae) {
		t.Errorf("DeleteLog took a path: %v", err)
	}
	if _, err := app.DeleteLog(nil); err == nil {
		t.Error("DeleteLog of nothing")
	}
	if log, _ := app.Log(); len(log) != 2 {
		t.Fatalf("after delete: %d entries", len(log))
	}
	if err := app.ClearLog(); err != nil {
		t.Fatal(err)
	}
	if log, err := app.Log(); err != nil || len(log) != 0 || log == nil {
		t.Fatalf("after clear: %#v, %v; want an empty list", log, err)
	}
}

// Import asks for a file, and reports what was added, what was there already, the cookies left out,
// and every problem of a list it refuses.
func TestReviewImport(t *testing.T) {
	app, _, _ := reviewApp(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "list.json")
	var opened string
	app.openPath = func(kind, pattern string) (string, error) { opened = kind + " " + pattern; return file, nil }

	write := func(text string) {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"format":"hubdownload.list","version":1,"includesCredentials":true,"items":[
		{"url":"http://example.com/a.mp4","headers":{"Cookie":"sid=1"}},
		{"url":"http://example.com/b.mp4","headers":{"Authorization":"Bearer x"}},
		{"url":"` + videoURL + `"}]}`)
	r, err := app.ImportLog()
	if err != nil || r.Canceled || r.Refused != "" || r.File != "list.json" || r.Added != 2 || r.Already != 1 || r.CredentialsLeftOut != 1 {
		t.Fatalf("ImportLog = %+v, %v", r, err)
	}
	if opened != "HubDownload list *.json" {
		t.Errorf("the dialog was for %q", opened)
	}
	log, _ := app.Log()
	if len(log) != 5 {
		t.Fatalf("%d entries after the import", len(log))
	}
	for _, e := range log {
		if e.Headers["Cookie"] != "" || e.Headers["Authorization"] != "" {
			t.Errorf("a credential reached the log: %+v", e)
		}
	}

	write(`{"format":"hubdownload.list","version":1,"items":[{"url":"ftp://x/a"},{"url":"http://ok.example/b.mp4"}]}`)
	r, err = app.ImportLog()
	if err != nil || r.Refused == "" || len(r.Problems) == 0 || r.Problems[0].Item != 0 || r.Added != 0 {
		t.Fatalf("a bad list: %+v, %v; want refused, with its problems by item", r, err)
	}
	write(`not json`)
	if r, err = app.ImportLog(); err != nil || r.Refused == "" {
		t.Fatalf("not JSON: %+v, %v", r, err)
	}

	app.openPath = func(string, string) (string, error) { return "", nil }
	if r, err = app.ImportLog(); err != nil || !r.Canceled {
		t.Fatalf("canceled: %+v, %v", r, err)
	}
	app.openPath = func(string, string) (string, error) { return filepath.Join(dir, "missing.json"), nil }
	if _, err = app.ImportLog(); err == nil {
		t.Error("a missing file was imported")
	}
}

// Export saves a list file: without credentials it holds none, even though Chrome would give
// them; with them, the token comes from Chrome and the cookies too.
func TestReviewExport(t *testing.T) {
	app, c, ids := reviewApp(t)
	asked := chromeAnswers(t, c, map[string]string{clipURL: "Bearer from-chrome"}, map[string]string{clipURL: "sid=chrome-cookie"})
	waitFor(t, func() bool { return app.Status().Browser })
	dir := t.TempDir()
	app.savePath = func(name, kind, pattern string) (string, error) {
		if !strings.HasPrefix(name, "hubdownload-list-") || kind != "HubDownload list" || pattern != "*.json" {
			t.Errorf("save dialog for %q %q %q", name, kind, pattern)
		}
		return filepath.Join(dir, strings.TrimSuffix(name, ".json")), nil // no extension: .json is added
	}
	all := []string{ids[clipURL], ids[videoURL], ids[listURL]}

	plain, err := app.ExportLog(all, false)
	if err != nil || plain.Count != 3 || !strings.HasSuffix(plain.Path, ".json") || strings.Contains(plain.Path, "credentials") {
		t.Fatalf("plain ExportLog = %+v, %v", plain, err)
	}
	text, _ := os.ReadFile(plain.Path)
	if strings.Contains(string(text), "from-chrome") || strings.Contains(string(text), "chrome-cookie") || !strings.Contains(string(text), `"includesCredentials": false`) {
		t.Fatalf("the plain export has credentials:\n%s", text)
	}
	if asked.Load() != 0 {
		t.Errorf("a plain export asked Chrome for %d tokens", asked.Load())
	}

	with, err := app.ExportLog(all, true)
	if err != nil || !strings.HasSuffix(with.Path, "-with-credentials.json") || len(with.Recapture) != 0 {
		t.Fatalf("ExportLog with credentials = %+v, %v", with, err)
	}
	text, _ = os.ReadFile(with.Path)
	if !strings.Contains(string(text), "Bearer from-chrome") || !strings.Contains(string(text), "sid=chrome-cookie") {
		t.Fatalf("the export with credentials lacks Chrome's token or cookie:\n%s", text)
	}
	if asked.Load() == 0 {
		t.Error("Chrome was never asked for the token")
	}

	app.savePath = func(string, string, string) (string, error) { return "", nil }
	if r, err := app.ExportLog(all, true); err != nil || r.Path != "" {
		t.Errorf("canceled export = %+v, %v", r, err)
	}
	var ae *client.APIError
	if _, err := app.ExportLog([]string{"../x"}, false); err == nil || errors.As(err, &ae) {
		t.Errorf("ExportLog took a path: %v", err)
	}
}

// When Chrome no longer has a token, the export goes without it and names the entry.
func TestReviewExportNamesWhatNeedsRecapture(t *testing.T) {
	app, c, ids := reviewApp(t)
	chromeAnswers(t, c, map[string]string{}, map[string]string{}) // Chrome restarted: no tokens
	waitFor(t, func() bool { return app.Status().Browser })
	dir := t.TempDir()
	app.savePath = func(name, _, _ string) (string, error) { return filepath.Join(dir, name), nil }
	r, err := app.ExportLog([]string{ids[clipURL], ids[videoURL]}, true)
	if err != nil || len(r.Recapture) != 1 || r.Recapture[0] != ids[clipURL] {
		t.Fatalf("ExportLog = %+v, %v; want the token entry named for re-capture", r, err)
	}
}

// Download selected makes a batch with the dialog's settings; settings the engine refuses come
// back with their field.
func TestReviewDownload(t *testing.T) {
	app, c, ids := reviewApp(t)
	defaults, err := app.Settings()
	if err != nil || defaults.MaxActiveFiles == 0 {
		t.Fatalf("Settings = %+v, %v", defaults, err)
	}
	folder := t.TempDir()
	settings := map[string]any{"folder": folder, "maxActiveFiles": 2, "connectionsPerFile": 1, "cookies": "none", "resolve": "off"}
	r, err := app.DownloadLog([]string{ids[videoURL], ids[listURL]}, settings, "")
	if err != nil || r.BatchID == "" || r.Files != 2 {
		t.Fatalf("DownloadLog = %+v, %v", r, err)
	}
	b, err := c.Batch(r.BatchID)
	if err != nil || b.Settings.Folder != folder || b.Settings.MaxActiveFiles != 2 {
		t.Fatalf("the batch = %+v, %v; want the dialog's settings", b.Settings, err)
	}
	settings["maxActiveFiles"] = 0
	if _, err := app.DownloadLog([]string{ids[videoURL]}, settings, ""); err == nil || !strings.Contains(err.Error(), "maxActiveFiles") {
		t.Errorf("refused settings: %v; want the field named", err)
	}
	var ae *client.APIError
	if _, err := app.DownloadLog([]string{"nope"}, settings, ""); err == nil || errors.As(err, &ae) {
		t.Errorf("DownloadLog took a bad id: %v", err)
	}
}
