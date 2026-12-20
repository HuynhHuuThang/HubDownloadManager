// SPDX-License-Identifier: GPL-3.0-or-later

package api

import "sync"

// sse is one Server-Sent Event, encoded once and shared by every client's queue.
type sse struct {
	name string // the SSE event name: job, batch or browser
	data []byte // one line of JSON
	// key names what the event is about ("job:<id>", "batch:<id>", "browser"). A new event
	// replaces a waiting coalesce event with the same key: only the newest numbers matter.
	key       string
	coalesce  bool // progress or a summary: a newer one with the same key makes it pointless
	droppable bool // job progress: may be dropped when the client is far behind
}

// client is one /events connection's queue. The scheduler pushes into it while holding its own
// lock, so push never blocks and never waits for the network: the queue absorbs the difference,
// up to size live events. Past that it drops job progress, oldest first. A client so far behind
// that only state changes are left overflows; it gets an overflow event and must reconnect.
type client struct {
	size int
	app  bool // the desktop app's stream (GET /events?client=app): POST /ui/show reaches it

	mu       sync.Mutex
	queue    []*entry          // in order; entries can be dead (replaced or dropped)
	live     int               // entries in queue that aren't dead
	pending  map[string]*entry // the waiting coalesce entry per key
	overflow bool
	dropped  int // progress events thrown away, for tests and logs

	wake   chan struct{} // has a value when there is something to take
	closed chan struct{} // closed when the server shuts down
}

type entry struct {
	ev   *sse
	dead bool
}

func newClient(size int) *client {
	return &client{size: size, pending: map[string]*entry{}, wake: make(chan struct{}, 1), closed: make(chan struct{})}
}

func (c *client) push(ev *sse) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.overflow {
		return
	}
	if old := c.pending[ev.key]; old != nil {
		c.kill(old)
	}
	if c.live >= c.size && !c.dropOldest() {
		c.overflow, c.queue, c.live, c.pending = true, nil, 0, map[string]*entry{}
		c.signal()
		return
	}
	e := &entry{ev: ev}
	c.queue = append(c.queue, e)
	c.live++
	if ev.coalesce {
		c.pending[ev.key] = e
	}
	if len(c.queue) > 2*c.size { // dead entries pile up while nobody takes; drop them
		c.compact()
	}
	c.signal()
}

// take returns the waiting events in order, and whether the client overflowed.
func (c *client) take() ([]*sse, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*sse, 0, c.live)
	for _, e := range c.queue {
		if !e.dead {
			out = append(out, e.ev)
		}
	}
	c.queue, c.live = c.queue[:0], 0
	clear(c.pending)
	return out, c.overflow
}

// kill marks a waiting entry dead. Callers hold mu.
func (c *client) kill(e *entry) {
	e.dead = true
	c.live--
	if c.pending[e.ev.key] == e {
		delete(c.pending, e.ev.key)
	}
}

// dropOldest kills the oldest waiting job progress, and reports whether there was one. Callers hold mu.
func (c *client) dropOldest() bool {
	for _, e := range c.queue {
		if !e.dead && e.ev.droppable {
			c.kill(e)
			c.dropped++
			return true
		}
	}
	return false
}

func (c *client) compact() {
	live := c.queue[:0]
	for _, e := range c.queue {
		if !e.dead {
			live = append(live, e)
		}
	}
	clear(c.queue[len(live):]) // let the dead entries' events be collected
	c.queue = live
}

func (c *client) signal() {
	select {
	case c.wake <- struct{}{}:
	default: // a wake-up is already waiting
	}
}
