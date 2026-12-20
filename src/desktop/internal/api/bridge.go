// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
)

// ErrNoBrowser: no relay is polling, so no browser can give cookies (spec contract 2).
var ErrNoBrowser = errors.New("no browser is connected")

// Bridge is the engine's end of the relay's channel (spec contract 4, /bridge/poll and
// /bridge/reply). The engine can't call the relay, so the relay calls in: it long-polls for
// requests ("cookies for this URL?", "find the media on this page", spec contracts 2 and 8),
// asks the extension, and posts the answers back.
//
// A browser counts as connected while a relay is polling, and for Grace after its last poll
// ended, which covers the moment between one poll and the next. When that lapses, waiting
// requests fail at once instead of waiting for an answer that can't come.
//
// Cookie values pass through in memory only: nothing here logs or saves them.
type Bridge struct {
	PollWait   time.Duration // how long a poll waits for requests; default 25 s (spec contract 4)
	AnswerWait time.Duration // how long a cookie request waits for its answer; default 10 s
	// ResolveWait is how long a resolve waits for its final answer; default 11 min. The
	// extension gives up after 10 (and says "timeout"); this covers an extension that never does.
	ResolveWait time.Duration
	Grace       time.Duration // connected this long after the last poll; default 5 s

	mu        sync.Mutex
	queue     []*bridgeTask          // not handed to a relay yet
	pending   map[string]*bridgeTask // handed out, waiting for the answer
	polls     int                    // polls in progress
	connected bool
	lapse     *time.Timer   // ends the grace period
	wake      chan struct{} // closed and replaced when the queue gets a request
	closed    chan struct{}
	onChange  func(connected bool)
	next      uint64
}

// The kinds of request a relay gets. A cancel names a resolve the relay already has, which the
// engine stopped waiting for (the job was paused, canceled or forgotten): the browser closes its tab.
const (
	kindCookies = "cookies"
	kindResolve = "resolve"
	kindCancel  = "cancel"
	// kindToken asks for a kept Authorization value (spec v2 contract 11): Chrome keeps the tokens log
	// mode captured in its session memory, and answers by exact URL.
	kindToken = "token"
)

// answered says whether a request of kind waits for the relay's answer.
func answered(kind string) bool { return kind != kindCancel }

type bridgeTask struct {
	id, kind, url string
	click         bool            // resolve only: the batch allows one poster click
	done          chan taskResult // buffered: an answer never blocks the relay's request; nil for a cancel
	needsYou      chan struct{}   // resolve only, buffered: the browser asked for the user
}

type taskResult struct {
	cookie   string // or the token, for a token request
	resolved scheduler.Resolved
	err      error
}

// bridgeRequest is one request in a /bridge/poll reply.
type bridgeRequest struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`            // "cookies", "resolve" or "cancel"
	URL   string `json:"url,omitempty"`   // none for a cancel
	Click bool   `json:"click,omitempty"` // a resolve that may click a page-filling poster (T18d)
}

// bridgeReply is one answer in a /bridge/reply body. For cookies: the Cookie header value for the
// URL (empty when the browser has none), or why there is none. For a resolve: its status, and
// with "found" the media request. Media is read leniently: the extension may send more fields.
type bridgeReply struct {
	ID     string          `json:"id"`
	Cookie string          `json:"cookie"`
	Token  string          `json:"token,omitempty"` // a token request's answer: "" when Chrome has none
	Error  string          `json:"error,omitempty"`
	Status string          `json:"status,omitempty"`
	Media  json.RawMessage `json:"media,omitempty"`
}

// bridgeMedia is a found media request: {url, contentType, size, headers}.
type bridgeMedia struct {
	URL         string            `json:"url"`
	ContentType string            `json:"contentType"`
	Size        int64             `json:"size"`
	Headers     map[string]string `json:"headers"`
}

func NewBridge() *Bridge {
	return &Bridge{pending: map[string]*bridgeTask{}, wake: make(chan struct{}), closed: make(chan struct{})}
}

func (b *Bridge) pollWait() time.Duration    { return cmp.Or(b.PollWait, 25*time.Second) }
func (b *Bridge) answerWait() time.Duration  { return cmp.Or(b.AnswerWait, 10*time.Second) }
func (b *Bridge) resolveWait() time.Duration { return cmp.Or(b.ResolveWait, 11*time.Minute) }
func (b *Bridge) grace() time.Duration       { return cmp.Or(b.Grace, 5*time.Second) }

// Connected says whether a browser can answer right now.
func (b *Bridge) Connected() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.connected
}

// setOnChange sets who hears about connects and disconnects (the event hub). It is called
// outside the lock, after the change.
func (b *Bridge) setOnChange(f func(bool)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.onChange = f
}

// ask queues a request for the next poll. Cookie ids start with "c", resolve ids with "r".
func (b *Bridge) ask(kind, url string, click bool) (*bridgeTask, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.connected {
		return nil, ErrNoBrowser
	}
	b.next++
	t := &bridgeTask{id: kind[:1] + strconv.FormatUint(b.next, 10), kind: kind, url: url, click: click, done: make(chan taskResult, 1)}
	if kind == kindResolve {
		t.needsYou = make(chan struct{}, 1)
	}
	b.queue = append(b.queue, t)
	close(b.wake)
	b.wake = make(chan struct{})
	return t, nil
}

// Cookies asks the browser for the Cookie header it would send to url.
func (b *Bridge) Cookies(ctx context.Context, url string) (string, error) {
	t, err := b.ask(kindCookies, url, false)
	if err != nil {
		return "", err
	}
	timer := time.NewTimer(b.answerWait())
	defer timer.Stop()
	select {
	case res := <-t.done:
		return res.cookie, res.err
	case <-ctx.Done():
		b.drop(t)
		return "", ctx.Err()
	case <-timer.C:
		b.drop(t)
		return "", fmt.Errorf("the browser didn't answer the cookie request within %v", b.answerWait())
	}
}

// Token asks the browser for the Authorization value it kept for url: "" when it has none (it was
// never captured, or Chrome was restarted since). It is used at once and never saved.
func (b *Bridge) Token(ctx context.Context, url string) (string, error) {
	t, err := b.ask(kindToken, url, false)
	if err != nil {
		return "", err
	}
	timer := time.NewTimer(b.answerWait())
	defer timer.Stop()
	select {
	case res := <-t.done:
		return res.cookie, res.err
	case <-ctx.Done():
		b.drop(t)
		return "", ctx.Err()
	case <-timer.C:
		b.drop(t)
		return "", fmt.Errorf("the browser didn't answer the token request within %v", b.answerWait())
	}
}

// Resolve asks the browser to open req.URL and find the media it plays (scheduler.Resolver). It
// waits for the final answer; "needs-you" answers before it call needsYou. With no answer
// within ResolveWait, the answer is "timeout".
func (b *Bridge) Resolve(ctx context.Context, req scheduler.ResolveRequest, needsYou func()) (scheduler.Resolved, error) {
	t, err := b.ask(kindResolve, req.URL, req.PosterClick)
	if err != nil {
		return scheduler.Resolved{}, err
	}
	timer := time.NewTimer(b.resolveWait())
	defer timer.Stop()
	for {
		select {
		case res := <-t.done:
			return res.resolved, res.err
		case <-t.needsYou:
			needsYou()
		case <-ctx.Done():
			b.cancel(t)
			return scheduler.Resolved{}, ctx.Err()
		case <-timer.C:
			b.cancel(t)
			return scheduler.Resolved{Status: scheduler.ResolveTimeout}, nil
		}
	}
}

// cancel forgets a resolve nobody waits for any more. When a relay already has it, the next poll
// tells the relay so (kind "cancel", the same id), and the browser closes the tab; one still in the
// queue was never seen, so it just goes.
func (b *Bridge) cancel(r *bridgeTask) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, handedOut := b.pending[r.id]; !handedOut {
		b.removeQueued(r)
		return
	}
	delete(b.pending, r.id)
	b.queue = append(b.queue, &bridgeTask{id: r.id, kind: kindCancel})
	close(b.wake)
	b.wake = make(chan struct{})
}

// drop forgets a request nobody waits for any more.
func (b *Bridge) drop(r *bridgeTask) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.pending, r.id)
	b.removeQueued(r)
}

// removeQueued takes r out of the queue. Callers hold mu.
func (b *Bridge) removeQueued(r *bridgeTask) {
	for i, q := range b.queue {
		if q == r {
			b.queue = append(b.queue[:i], b.queue[i+1:]...)
			return
		}
	}
}

// poll is one relay's long poll: it returns the waiting requests as soon as there are any, or
// none after PollWait.
func (b *Bridge) poll(ctx context.Context) []bridgeRequest {
	b.mu.Lock()
	b.polls++
	if b.lapse != nil {
		b.lapse.Stop()
		b.lapse = nil
	}
	changed := !b.connected
	b.connected = true
	b.mu.Unlock()
	if changed {
		b.changed(true)
	}
	defer b.pollEnded()

	timeout := time.NewTimer(b.pollWait())
	defer timeout.Stop()
	for {
		b.mu.Lock()
		if len(b.queue) > 0 {
			out := make([]bridgeRequest, 0, len(b.queue))
			for _, r := range b.queue {
				if answered(r.kind) {
					b.pending[r.id] = r
				}
				out = append(out, bridgeRequest{ID: r.id, Kind: r.kind, URL: r.url, Click: r.click})
			}
			b.queue = nil
			b.mu.Unlock()
			return out
		}
		wake := b.wake
		b.mu.Unlock()
		select {
		case <-wake:
		case <-timeout.C:
			return nil
		case <-ctx.Done():
			return nil
		case <-b.closed:
			return nil
		}
	}
}

// pollEnded starts the grace period when the last poll ends.
func (b *Bridge) pollEnded() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.polls--; b.polls > 0 {
		return
	}
	b.lapse = time.AfterFunc(b.grace(), b.disconnect)
}

// disconnect ends the grace period: no relay came back, so the waiting requests fail now.
func (b *Bridge) disconnect() {
	b.mu.Lock()
	if b.polls > 0 || !b.connected {
		b.mu.Unlock()
		return
	}
	b.connected, b.lapse = false, nil
	waiting := append(b.queue, mapValues(b.pending)...)
	b.queue, b.pending = nil, map[string]*bridgeTask{}
	b.mu.Unlock()
	for _, r := range waiting {
		if r.done != nil { // a cancel has nobody waiting; with the relay gone there is no tab to close
			r.done <- taskResult{err: ErrNoBrowser}
		}
	}
	b.changed(false)
}

func mapValues(m map[string]*bridgeTask) []*bridgeTask {
	out := make([]*bridgeTask, 0, len(m))
	for _, r := range m {
		out = append(out, r)
	}
	return out
}

func (b *Bridge) changed(connected bool) {
	b.mu.Lock()
	f := b.onChange
	b.mu.Unlock()
	if f != nil {
		f(connected)
	}
}

// answer delivers the relay's answers. Answers to requests that timed out, or that this engine
// never made, are ignored.
func (b *Bridge) answer(replies []bridgeReply) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, rep := range replies {
		r, ok := b.pending[rep.ID]
		if !ok {
			continue
		}
		if r.kind == kindResolve && rep.Status == scheduler.ResolveNeedsYou {
			select { // the final answer comes later; one waiting note is enough
			case r.needsYou <- struct{}{}:
			default:
			}
			continue
		}
		delete(b.pending, rep.ID)
		if r.kind == kindResolve {
			r.done <- resolveResult(rep)
			continue
		}
		res := taskResult{cookie: rep.Cookie}
		if r.kind == kindToken {
			res = taskResult{cookie: rep.Token}
		}
		if rep.Error != "" {
			what := "cookies"
			if r.kind == kindToken {
				what = "the token"
			}
			res = taskResult{err: fmt.Errorf("the browser couldn't give %s: %s", what, rep.Error)}
		}
		r.done <- res
	}
}

// resolveResult reads a resolve's final answer. A "found" without a readable media request is an
// answer HubDownload can't use, so it fails the job rather than waiting for one that won't come.
func resolveResult(rep bridgeReply) taskResult {
	res := scheduler.Resolved{Status: rep.Status}
	if rep.Status != scheduler.ResolveFound {
		return taskResult{resolved: res}
	}
	var m bridgeMedia
	if len(rep.Media) == 0 || json.Unmarshal(rep.Media, &m) != nil || m.URL == "" {
		return taskResult{err: errors.New("the browser said it found the media but didn't say where")}
	}
	res.Media = scheduler.Media{URL: m.URL, ContentType: m.ContentType, Size: m.Size, Headers: m.Headers}
	return taskResult{resolved: res}
}

// close ends the polls in progress, so stopping the engine doesn't wait 25 s for them.
func (b *Bridge) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	select {
	case <-b.closed:
	default:
		close(b.closed)
	}
}

// bridgePoll is POST /bridge/poll: {} → {requests: [{id, kind, url}]}, possibly empty. A cancel is
// {id, kind: "cancel"}, with no url.
func (s *Server) bridgePoll(w http.ResponseWriter, r *http.Request) {
	var body struct{}
	if !readJSON(w, r, &body) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"requests": orEmpty(s.bridge.poll(r.Context()))})
}

// bridgeAnswer is POST /bridge/reply: {replies: [{id, cookie, error?} or {id, status, media?}]} → 204.
func (s *Server) bridgeAnswer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Replies []bridgeReply `json:"replies"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	s.bridge.answer(body.Replies)
	w.WriteHeader(http.StatusNoContent)
}
