// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
)

// pageEvent is one engine event as the window's page gets it: {name, data}. The page also gets
// "reload", which has no data: load everything again (the stream has just (re)started, or the
// page fell behind).
type pageEvent struct {
	Name string          `json:"name"`
	Data json.RawMessage `json:"data,omitempty"`
}

// maxQueued caps the events waiting for the next send. Past it they are dropped and the page is
// told to reload instead, so a page that can't keep up never makes the app hold more and more.
const maxQueued = 5000

// forwarder passes the engine's event stream (GET /events) to the window's page, which can't
// open it itself (the page never has the token, and the engine refuses requests with an Origin).
//
// The page subscribes, then loads, then applies the events on top (contract 4). The app keeps
// one stream open, and every time it opens (at start, and after the engine restarted) the page
// is told to reload, once the engine has accepted the subscription: from then on no event is
// missed. Events go to the page in groups, every `every`: 20 downloads each sending progress
// twice a second is then 10 messages a second instead of 40.
type forwarder struct {
	link  *link
	emit  func(events []pageEvent) // to the page (the app's Event.Emit in the real app)
	watch func(ev pageEvent)       // optional: each event as it comes, for the notifications and the tray (T38)
	every time.Duration            // how often queued events go out
	retry time.Duration            // the wait before opening the stream again

	mu     sync.Mutex
	queue  []pageEvent
	behind bool // events were dropped: the next send is a reload
}

// run keeps the stream open until ctx ends or the app exits.
func (f *forwarder) run(ctx context.Context) {
	tick := time.NewTicker(f.every)
	defer tick.Stop()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				f.send()
			}
		}
	}()
	for ctx.Err() == nil {
		c, err := f.link.connect()
		if errors.Is(err, errStopping) {
			return
		}
		if err == nil {
			f.stream(ctx, c)
			f.link.forget(c) // gone, or it closed the stream: look for the engine again
		}
		select {
		case <-ctx.Done():
		case <-time.After(f.retry):
		}
	}
}

// stream reads one event stream until it ends.
func (f *forwarder) stream(ctx context.Context, c *client.Client) {
	c.EventsAs(ctx, "app", func() { // as the app: POST /ui/show reaches it with `show` events
		f.mu.Lock()
		f.queue, f.behind = f.queue[:0], false
		f.mu.Unlock()
		f.add(pageEvent{Name: "reload"})
	}, func(ev client.Event) error {
		f.add(pageEvent{Name: ev.Name, Data: ev.Data})
		return nil
	})
}

// add queues ev for the page, and gives it to watch first. watch sees every event, even those a
// page that fell behind won't get one by one.
func (f *forwarder) add(ev pageEvent) {
	if f.watch != nil {
		f.watch(ev)
	}
	f.enqueue(ev)
}

func (f *forwarder) enqueue(ev pageEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.behind {
		return
	}
	if len(f.queue) >= maxQueued {
		f.queue, f.behind = f.queue[:0], true
		return
	}
	f.queue = append(f.queue, ev)
}

// send passes what is queued to the page, if anything.
func (f *forwarder) send() {
	f.mu.Lock()
	out := f.queue
	if f.behind {
		out = []pageEvent{{Name: "reload"}}
	}
	f.queue, f.behind = nil, false
	f.mu.Unlock()
	if len(out) > 0 {
		f.emit(out)
	}
}
