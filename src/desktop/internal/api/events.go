// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/logbook"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// jobEvent is the data of a `job` event: what a downloads page shows. GET /jobs/{id} has the rest.
type jobEvent struct {
	ID          string         `json:"id"`
	BatchID     string         `json:"batchId"`
	State       store.JobState `json:"state"`
	Path        string         `json:"path,omitempty"`
	Size        int64          `json:"size"`
	Received    int64          `json:"received"`
	Speed       int64          `json:"speed"` // bytes per second
	Connections int            `json:"connections"`
	Attempts    int            `json:"attempts"`
	Requests    int            `json:"requests"`
	Steals      int            `json:"steals"`
	Category    string         `json:"category"`
	HTTPStatus  int            `json:"httpStatus"`
	// These are sent when empty too: a client lays the event over the job it has, so a retried
	// job's old error must be overwritten.
	Error      string        `json:"error"`
	Note       string        `json:"note"`     // a resolving job waiting for the user (contract 8)
	OpenSite   string        `json:"openSite"` // the page whose cookies a failed job needs
	FinishedAt *time.Time    `json:"finishedAt"`
	Pieces     *store.Pieces `json:"pieces,omitempty"` // a stream job's pieces (spec v2 contract 9)
}

func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

type removed struct {
	ID      string `json:"id"`
	BatchID string `json:"batchId,omitempty"`
	Removed bool   `json:"removed"`
}

// hub turns scheduler events into SSE events for every connected client.
//
//   - Job events go straight into the queues, in the scheduler's order (onEvent runs under the
//     scheduler's lock). Progress comes at most every 0.5 s per job (scheduler.Options).
//   - Batch summaries cost a pass over the batch's jobs, so they aren't made per job event:
//     a job event marks its batch dirty, and one flusher goroutine sends the dirty batches'
//     summaries every EventsEvery. One goroutine makes every summary, so a client can never get
//     an older summary after a newer one.
type hub struct {
	sched   *scheduler.Scheduler
	every   time.Duration
	size    int
	stop    func()      // unsubscribes
	browser func() bool // whether a relay is connected (Bridge.Connected)

	mu      sync.Mutex
	clients map[*client]bool
	joining []*client       // new clients that still need every batch's summary
	dirty   map[string]bool // batches whose summary changed since the last flush
	gone    map[string]bool // removed batches: a summary computed before the removal must not follow it
	closed  bool
	kick    chan struct{} // flush the joiners now
	done    chan struct{}
	wg      sync.WaitGroup
	lost    int // progress events dropped by clients that have left
}

func newHub(sched *scheduler.Scheduler, every time.Duration, size int, browser func() bool) *hub {
	h := &hub{
		sched: sched, every: every, size: size, browser: browser, clients: map[*client]bool{}, dirty: map[string]bool{},
		gone: map[string]bool{}, kick: make(chan struct{}, 1), done: make(chan struct{}),
	}
	h.stop = sched.Subscribe(h.onEvent)
	h.wg.Go(h.flushLoop)
	return h
}

// onEvent runs under the scheduler's lock: it only encodes and queues. The lock order is always
// scheduler, then hub.
func (h *hub) onEvent(ev scheduler.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.clients) == 0 {
		return // a client that joins later gets a fresh snapshot
	}
	switch ev.Kind {
	case scheduler.JobChanged:
		j := ev.Job
		h.pushAll(&sse{name: "job", key: "job:" + j.ID, coalesce: !ev.StateChanged, droppable: !ev.StateChanged, data: encode(jobEvent{
			ID: j.ID, BatchID: j.BatchID, State: j.State, Path: j.Path, Size: j.Size, Received: j.Received,
			Speed: ev.Live.Speed, Connections: ev.Live.Connections, Attempts: j.Attempts, Requests: j.Requests,
			Steals: j.Steals, Category: j.Category, HTTPStatus: j.HTTPStatus, Error: j.Error, Note: j.Note, OpenSite: j.OpenSite,
			FinishedAt: timeOrNil(j.FinishedAt), Pieces: j.Pieces,
		})})
		h.dirty[ev.BatchID] = true
	case scheduler.JobRemoved:
		h.pushAll(&sse{name: "job", key: "job:" + ev.Job.ID, data: encode(removed{ID: ev.Job.ID, BatchID: ev.BatchID, Removed: true})})
		h.dirty[ev.BatchID] = true
	case scheduler.BatchAdded:
		h.dirty[ev.BatchID] = true
	case scheduler.BatchRemoved:
		h.gone[ev.BatchID] = true
		delete(h.dirty, ev.BatchID)
		h.pushAll(&sse{name: "batch", key: "batch:" + ev.BatchID, data: encode(removed{ID: ev.BatchID, Removed: true})})
	}
}

// pushAll queues ev for every client. Callers hold mu.
func (h *hub) pushAll(ev *sse) {
	for c := range h.clients {
		c.push(ev)
	}
}

// browserChanged tells every client the browser's state. It sends the state as it is now, not
// as the caller saw it: two quick changes come from different goroutines (a poll, the grace
// timer) and could arrive in either order, but the last event sent is always the true one.
func (h *hub) browserChanged() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.closed {
		h.pushAll(browserEvent(h.browser()))
	}
}

// logChanged tells every client what changed in the review log (spec v2 contract 11). Every one
// counts: they are never merged or dropped.
func (h *hub) logChanged(c logbook.Change) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || len(h.clients) == 0 {
		return
	}
	if c.Added == nil {
		c.Added = []logbook.Entry{}
	}
	if c.Changed == nil {
		c.Changed = []logbook.Entry{}
	}
	if c.Removed == nil {
		c.Removed = []string{}
	}
	h.pushAll(&sse{name: "log", key: "log", data: encode(c)})
}

// browserEvent says whether a browser can give cookies. A newer one replaces a waiting one.
func browserEvent(connected bool) *sse {
	return &sse{name: "browser", key: "browser", coalesce: true, data: encode(map[string]bool{"connected": connected})}
}

func batchEvent(sum scheduler.Summary) *sse {
	return &sse{name: "batch", key: "batch:" + sum.ID, coalesce: true, data: encode(sum)}
}

func encode(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err) // only our own types are encoded; they always encode
	}
	return data
}

func (h *hub) flushLoop() {
	t := time.NewTicker(h.every)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			h.flush(true)
		case <-h.kick:
			h.flush(false)
		case <-h.done:
			return
		}
	}
}

// flush sends summaries: of every batch to the joiners, and, when tick is set, of the dirty
// batches to everyone. The summaries are computed without the hub's lock, since the scheduler's
// lock comes first.
func (h *hub) flush(tick bool) {
	h.mu.Lock()
	joining := h.joining
	h.joining = nil
	var dirty map[string]bool
	if tick {
		dirty, h.dirty = h.dirty, map[string]bool{}
	}
	h.mu.Unlock()

	var all []scheduler.Summary
	if len(joining) > 0 {
		all = h.sched.Batches()
	}
	var changed []scheduler.Summary
	for id := range dirty {
		if sum, err := h.sched.Batch(id); err == nil {
			changed = append(changed, sum)
		}
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	for _, sum := range changed {
		if !h.gone[sum.ID] {
			h.pushAll(batchEvent(sum))
		}
	}
	for _, c := range joining {
		if !h.clients[c] {
			continue // left already
		}
		for _, sum := range all {
			if !h.gone[sum.ID] {
				c.push(batchEvent(sum))
			}
		}
	}
}

// join adds a client: it gets the browser state, then every batch's summary, then live events.
func (h *hub) join(app bool) (*client, error) {
	c := newClient(h.size)
	c.app = app
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, errors.New("the engine is shutting down")
	}
	// Under mu, like browserChanged: a change after this read reaches c, which is in clients by then.
	c.push(browserEvent(h.browser()))
	h.clients[c] = true
	h.joining = append(h.joining, c)
	select {
	case h.kick <- struct{}{}:
	default:
	}
	return c, nil
}

func (h *hub) leave(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.clients[c] {
		delete(h.clients, c)
		c.mu.Lock()
		h.lost += c.dropped
		c.mu.Unlock()
	}
}

// dropped counts the progress events clients have lost so far.
func (h *hub) dropped() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := h.lost
	for c := range h.clients {
		c.mu.Lock()
		n += c.dropped
		c.mu.Unlock()
	}
	return n
}

// close ends every stream and stops the flusher. It is safe to call twice.
func (h *hub) close() {
	h.stop()
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	for c := range h.clients {
		close(c.closed)
	}
	h.mu.Unlock()
	close(h.done)
	h.wg.Wait()
}

// keepAlive is how often an idle stream gets a comment line, so clients and the server notice
// a dead connection.
const keepAlive = 15 * time.Second

// writeTimeout ends a stream whose client stopped reading for this long.
const writeTimeout = 30 * time.Second

// events is GET /events: Server-Sent Events until the client hangs up or the engine stops.
// Clients open it first, then load GET /batches and /jobs, and apply events on top.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	c, err := s.hub.join(r.URL.Query().Get("client") == "app")
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "shutting_down", err.Error(), nil)
		return
	}
	defer s.hub.leave(c)
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	ping := time.NewTicker(s.cfg.KeepAlive)
	defer ping.Stop()
	for {
		evs, overflow := c.take()
		rc.SetWriteDeadline(time.Now().Add(writeTimeout))
		for _, ev := range evs {
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.name, ev.data); err != nil {
				return
			}
		}
		if overflow {
			fmt.Fprint(w, "event: overflow\ndata: {\"message\":\"too far behind; reconnect and reload\"}\n\n")
		}
		if err := rc.Flush(); err != nil || overflow {
			return
		}
		select {
		case <-c.wake:
		case <-ping.C:
			rc.SetWriteDeadline(time.Now().Add(writeTimeout))
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		case <-c.closed:
			return
		case <-r.Context().Done():
			return
		}
	}
}
