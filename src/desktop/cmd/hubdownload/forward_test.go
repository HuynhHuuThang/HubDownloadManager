// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
)

// page collects what a forwarder sends to the window's page.
type page struct {
	mu     sync.Mutex
	groups [][]pageEvent
}

func (p *page) emit(evs []pageEvent) {
	p.mu.Lock()
	p.groups = append(p.groups, evs)
	p.mu.Unlock()
}

// events is every event sent so far, in order.
func (p *page) events() []pageEvent {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []pageEvent
	for _, g := range p.groups {
		out = append(out, g...)
	}
	return out
}

func (p *page) count(name string) int {
	n := 0
	for _, ev := range p.events() {
		if ev.Name == name {
			n++
		}
	}
	return n
}

// sawBatch reports whether a `batch` event for id came after the latest reload.
func (p *page) sawBatchAfterReload(id string) bool {
	evs := p.events()
	last := -1
	for i, ev := range evs {
		if ev.Name == "reload" {
			last = i
		}
	}
	if last < 0 {
		return false
	}
	for _, ev := range evs[last+1:] {
		var b struct {
			ID string `json:"id"`
		}
		if ev.Name == "batch" && json.Unmarshal(ev.Data, &b) == nil && b.ID == id {
			return true
		}
	}
	return false
}

// runForwarder runs a forwarder on l. stop ends it; tests defer it, so it ends before the
// engines' cleanups stop them (or it would start them again). ended waits for it to end by itself.
func runForwarder(t *testing.T, l *link) (p *page, stop, ended func()) {
	p = &page{}
	f := &forwarder{link: l, emit: p.emit, every: 10 * time.Millisecond, retry: 50 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		f.run(ctx)
		close(done)
	}()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Error("the forwarder didn't stop")
			}
		})
	}
	t.Cleanup(stop)
	return p, stop, func() {
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("the forwarder didn't stop by itself")
		}
	}
}

func addBatch(t *testing.T, dir string) string {
	t.Helper()
	c, err := client.Connect(dir)
	if err != nil {
		t.Fatal(err)
	}
	settings, _ := json.Marshal(map[string]any{"folder": t.TempDir()})
	r, err := c.AddBatch(client.AddRequest{List: json.RawMessage(`{"items":[{"url":"http://127.0.0.1:1/a.bin"}]}`), Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	return r.BatchID
}

// The page first hears "reload" (the stream is open: load now), then the engine's events.
func TestForwarderReloadsThenPassesEvents(t *testing.T) {
	f := newFakeEngine(t)
	l := f.link()
	p, stop, _ := runForwarder(t, l)
	defer stop()
	waitFor(t, func() bool { return p.count("reload") == 1 })
	if evs := p.events(); evs[0].Name != "reload" || evs[0].Data != nil {
		t.Fatalf("first event = %+v, want a bare reload", evs[0])
	}
	id := addBatch(t, f.dir)
	waitFor(t, func() bool { return p.sawBatchAfterReload(id) })
	if f.starts.Load() != 1 {
		t.Errorf("%d engines started", f.starts.Load())
	}
}

// When the engine goes away, the forwarder finds (or starts) it again, and the page reloads.
func TestForwarderReloadsAfterTheEngineRestarts(t *testing.T) {
	f := newFakeEngine(t)
	l := f.link()
	p, stop, _ := runForwarder(t, l)
	defer stop()
	waitFor(t, func() bool { return p.count("reload") == 1 })
	stopEngine(t, f.dir) // the forwarder may start the next one at once
	waitFor(t, func() bool { return p.count("reload") == 2 })
	if f.starts.Load() != 2 {
		t.Errorf("%d engines started, want 2", f.starts.Load())
	}
	id := addBatch(t, f.dir)
	waitFor(t, func() bool { return p.sawBatchAfterReload(id) })
}

// Exit stops the engine for good: the forwarder ends instead of starting it again.
func TestForwarderEndsOnExit(t *testing.T) {
	f := newFakeEngine(t)
	l := f.link()
	p, stop, ended := runForwarder(t, l)
	defer stop()
	waitFor(t, func() bool { return p.count("reload") == 1 })
	if err := l.Stop(10 * time.Second); err != nil {
		t.Fatal(err)
	}
	ended()
	if f.starts.Load() != 1 {
		t.Errorf("%d engines started after Exit", f.starts.Load())
	}
}

// Events go to the page in groups; a page that is too far behind gets one reload instead.
func TestForwarderGroupsAndCaps(t *testing.T) {
	p := &page{}
	f := &forwarder{emit: p.emit}
	f.send()
	if len(p.groups) != 0 {
		t.Fatal("an empty send reached the page")
	}
	for i := range 3 {
		f.add(pageEvent{Name: "job", Data: json.RawMessage(fmt.Sprintf(`{"id":"j%d"}`, i))})
	}
	f.send()
	if len(p.groups) != 1 || len(p.groups[0]) != 3 || string(p.groups[0][2].Data) != `{"id":"j2"}` {
		t.Fatalf("groups = %+v", p.groups)
	}
	for range maxQueued + 10 {
		f.add(pageEvent{Name: "job", Data: json.RawMessage(`{}`)})
	}
	f.send()
	if last := p.groups[len(p.groups)-1]; len(last) != 1 || last[0].Name != "reload" {
		t.Fatalf("after too many events, the page got %d events (%s…), want one reload", len(last), last[0].Name)
	}
	f.add(pageEvent{Name: "batch", Data: json.RawMessage(`{}`)})
	f.send()
	if last := p.groups[len(p.groups)-1]; len(last) != 1 || last[0].Name != "batch" {
		t.Fatalf("after the reload, the page got %+v", last)
	}
}

// watch sees every event as it comes, the reload first, while the page still gets them too.
func TestForwarderWatch(t *testing.T) {
	f := newFakeEngine(t)
	var mu sync.Mutex
	var seen []pageEvent
	p := &page{}
	fw := &forwarder{link: f.link(), emit: p.emit, every: 10 * time.Millisecond, retry: 50 * time.Millisecond,
		watch: func(ev pageEvent) {
			mu.Lock()
			seen = append(seen, ev)
			mu.Unlock()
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
	watched := func(name string) int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, ev := range seen {
			if ev.Name == name {
				n++
			}
		}
		return n
	}
	waitFor(t, func() bool { return watched("reload") == 1 })
	id := addBatch(t, f.dir)
	waitFor(t, func() bool { return watched("batch") > 0 && p.sawBatchAfterReload(id) })
	mu.Lock()
	first := seen[0].Name
	mu.Unlock()
	if first != "reload" {
		t.Fatalf("watch first saw %q", first)
	}
}
