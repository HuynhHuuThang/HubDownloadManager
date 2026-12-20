// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
)

// The engine starts the app with --page= for Chrome's popup (T39): the window opens on that page.
func TestPageArg(t *testing.T) {
	cases := map[string][]string{
		"review":    {"--page=review"},
		"downloads": {"--tray", "--page=downloads"},
		"settings":  {"--page=settings"},
		"":          {"--page=options"},
	}
	for want, args := range cases {
		if got := pageArg(args); got != want {
			t.Errorf("pageArg(%q) = %q, want %q", args, got, want)
		}
	}
	for _, args := range [][]string{nil, {"--tray"}, {"--page"}, {"--page="}, {"page=review"}, {"--page=../review"}} {
		if got := pageArg(args); got != "" {
			t.Errorf("pageArg(%q) = %q, want none", args, got)
		}
	}
	if startURL([]string{"--page=review"}) != "/review.html" || startURL([]string{"--page=downloads"}) != "/index.html" ||
		startURL([]string{"--page=settings"}) != "/settings.html" ||
		startURL([]string{"--tray"}) != "/" || startURL(nil) != "/" {
		t.Error("startURL")
	}
}

func TestShowPage(t *testing.T) {
	ev := func(name, data string) pageEvent { return pageEvent{Name: name, Data: json.RawMessage(data)} }
	cases := map[string]pageEvent{
		"review":    ev("show", `{"page":"review"}`),
		"downloads": ev("show", `{"page":"downloads"}`),
		"settings":  ev("show", `{"page":"settings"}`),
	}
	for want, e := range cases {
		if got := showPage(e); got != want {
			t.Errorf("showPage(%s) = %q, want %q", e.Data, got, want)
		}
	}
	for _, e := range []pageEvent{ev("show", `{"page":"options"}`), ev("show", `not json`), ev("batch", `{"page":"review"}`), {Name: "reload"}} {
		if got := showPage(e); got != "" {
			t.Errorf("showPage(%s %s) = %q, want none", e.Name, e.Data, got)
		}
	}
}

// The app's event stream is the app's: POST /ui/show reaches it as a `show` event, which the
// forwarder's watch gets.
func TestForwarderIsTheApp(t *testing.T) {
	f := newFakeEngine(t)
	var mu sync.Mutex
	pages := []string{}
	fw := &forwarder{link: f.link(), emit: (&page{}).emit, every: 10 * time.Millisecond, retry: 50 * time.Millisecond,
		watch: func(ev pageEvent) {
			if p := showPage(ev); p != "" {
				mu.Lock()
				pages = append(pages, p)
				mu.Unlock()
			}
		}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		fw.run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	var c *client.Client
	waitFor(t, func() bool {
		var err error
		c, err = client.Connect(f.dir)
		return err == nil
	})
	// Until the stream is open, no app is connected: the fake engine can't start one (501).
	waitFor(t, func() bool {
		app, err := c.ShowPage("review")
		return err == nil && app == "connected"
	})
	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(pages) > 0 && pages[len(pages)-1] == "review"
	})
}
