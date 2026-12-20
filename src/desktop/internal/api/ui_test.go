// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"encoding/json"
	"errors"
	"io"
	"sync"
	"testing"
)

// startedApps records what a test engine's StartApp was asked.
type startedApps struct {
	mu    sync.Mutex
	pages []string
	err   error
}

func (s *startedApps) start(page string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pages = append(s.pages, page)
	return s.err
}

func (s *startedApps) asked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.pages...)
}

func appReply(t *testing.T, e *env, base, page string) string {
	t.Helper()
	resp := e.post(base, "/v1/ui/show", map[string]string{"page": page})
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 202 {
		t.Fatalf("POST /ui/show %s: %d %s", page, resp.StatusCode, data)
	}
	var out struct {
		App string `json:"app"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out.App
}

// With no app connected, POST /ui/show starts it on the page; once the app's stream is open, the
// page goes to it as a `show` event instead (spec v2 contract 12). Other streams don't count.
func TestUIShow(t *testing.T) {
	e := newEnv(t, 1)
	apps := &startedApps{}
	base := e.listen(func(c *Config) { c.StartApp = apps.start })

	plain := openEvents(t, base) // hubdl, or a page: not the app
	next(t, plain, "the browser event", func(ev event) bool { return ev.name == "browser" })
	if got := appReply(t, e, base, "review"); got != "started" {
		t.Fatalf("app = %q, want started", got)
	}
	if got := apps.asked(); len(got) != 1 || got[0] != "review" {
		t.Fatalf("StartApp asked %v", got)
	}

	app := openEventsAs(t, base, "app")
	next(t, app, "the browser event", func(ev event) bool { return ev.name == "browser" })
	if got := appReply(t, e, base, "downloads"); got != "connected" {
		t.Fatalf("app = %q, want connected", got)
	}
	next(t, app, "the show event", func(ev event) bool {
		var s showEvent
		return ev.name == "show" && json.Unmarshal(ev.data, &s) == nil && s.Page == "downloads"
	})
	if got := apps.asked(); len(got) != 1 {
		t.Fatalf("StartApp asked again: %v", got)
	}
	// The plain stream never hears it: the next thing it gets is the batch added after.
	e.addBatch(map[string]any{"list": listOf(e.slow("/a.bin"))})
	for _, ev := range next(t, plain, "the batch", func(ev event) bool { return ev.name == "batch" }) {
		if ev.name == "show" {
			t.Fatal("a stream that isn't the app's got a show event")
		}
	}
}

func TestUIShowRefuses(t *testing.T) {
	e := newEnv(t, 1)
	for _, body := range []any{map[string]string{"page": "options"}, map[string]string{"page": ""}, map[string]any{"page": 1}, "not json"} {
		expectError(t, e.do("POST", "/v1/ui/show", body), 400, "invalid_request")
	}
	expectError(t, e.do("GET", "/v1/ui/show", nil), 405, "method_not_allowed")
	expectError(t, e.do("POST", "/v1/ui/show", map[string]string{"page": "review"}), 501, "not_implemented") // no StartApp

	apps := &startedApps{err: errors.New("hubdownload.exe isn't next to hubdl.exe")}
	base := e.listen(func(c *Config) { c.StartApp = apps.start })
	resp := e.post(base, "/v1/ui/show", map[string]string{"page": "review"})
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var reply errorReply
	if json.Unmarshal(data, &reply) != nil || resp.StatusCode != 503 || reply.Error.Code != "app_unavailable" ||
		reply.Error.Message != "can't start the HubDownload app: hubdownload.exe isn't next to hubdl.exe" {
		t.Fatalf("%d %s", resp.StatusCode, data)
	}
}

// POST /ui/settings is gone: Settings are the app's own page now, and Chrome has none to open.
func TestUISettingsIsGone(t *testing.T) {
	e := newEnv(t, 1)
	expectError(t, e.do("POST", "/v1/ui/settings", map[string]any{}), 404, "not_found")
}
