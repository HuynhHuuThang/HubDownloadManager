// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func quickBridge() *Bridge {
	b := NewBridge()
	b.PollWait, b.AnswerWait, b.Grace = time.Second, time.Second, 50*time.Millisecond
	return b
}

// changes records what the bridge reported to the event hub.
type changes struct {
	mu   sync.Mutex
	seen []bool
}

func (c *changes) add(up bool) { c.mu.Lock(); c.seen = append(c.seen, up); c.mu.Unlock() }
func (c *changes) get() []bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]bool(nil), c.seen...)
}

func TestCookiesWithoutABrowser(t *testing.T) {
	b := quickBridge()
	start := time.Now()
	if _, err := b.Cookies(context.Background(), "https://x/"); !errors.Is(err, ErrNoBrowser) {
		t.Fatalf("Cookies: %v, want ErrNoBrowser", err)
	}
	if time.Since(start) > 100*time.Millisecond || b.Connected() {
		t.Fatal("it waited, or claims a browser")
	}
}

// The relay's round trip: a poll hands out the request, the answer reaches the waiting job.
func TestPollAndAnswer(t *testing.T) {
	b := quickBridge()
	var ch changes
	b.setOnChange(ch.add)
	polled := make(chan []bridgeRequest, 1)
	go func() { polled <- b.poll(context.Background()) }()
	waitFor(t, "connected", b.Connected)

	got := make(chan string, 1)
	go func() {
		c, err := b.Cookies(context.Background(), "https://cdn.example/v.mp4?sig=1")
		if err != nil {
			c = "error: " + err.Error()
		}
		got <- c
	}()
	reqs := <-polled
	if len(reqs) != 1 || reqs[0].Kind != "cookies" || reqs[0].URL != "https://cdn.example/v.mp4?sig=1" || reqs[0].ID == "" {
		t.Fatalf("poll gave %+v", reqs)
	}
	b.answer([]bridgeReply{{ID: "unknown", Cookie: "x=1"}, {ID: reqs[0].ID, Cookie: "sid=abc"}})
	if c := <-got; c != "sid=abc" {
		t.Fatalf("Cookies = %q", c)
	}
	if s := ch.get(); len(s) != 1 || !s[0] {
		t.Fatalf("changes %v, want [true]", s)
	}
}

func TestBrowserErrorsAndSilence(t *testing.T) {
	b := quickBridge()
	b.AnswerWait = 80 * time.Millisecond
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() { // a relay that keeps polling but answers only the first request, with an error
		first := true
		for ctx.Err() == nil {
			for _, r := range b.poll(ctx) {
				if first {
					b.answer([]bridgeReply{{ID: r.ID, Error: "cookies permission denied"}})
					first = false
				}
			}
		}
	}()
	waitFor(t, "connected", b.Connected)
	if _, err := b.Cookies(context.Background(), "https://x/"); err == nil || !strings.Contains(err.Error(), "cookies permission denied") {
		t.Fatalf("browser error: %v", err)
	}
	if _, err := b.Cookies(context.Background(), "https://x/"); err == nil || !strings.Contains(err.Error(), "didn't answer") {
		t.Fatalf("no answer: %v", err)
	}
	ctx2, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := b.Cookies(ctx2, "https://x/"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled job: %v", err)
	}
	b.mu.Lock()
	left := len(b.queue) + len(b.pending)
	b.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d requests left behind", left)
	}
}

// Between two polls the browser still counts as connected; once Grace passes without one, it
// doesn't, and a request waiting for an answer fails at once.
func TestGraceBetweenPolls(t *testing.T) {
	b := quickBridge()
	b.PollWait = 10 * time.Millisecond
	var ch changes
	b.setOnChange(ch.add)
	b.poll(context.Background()) // returns empty after PollWait
	time.Sleep(20 * time.Millisecond)
	if !b.Connected() {
		t.Fatal("disconnected within the grace period")
	}
	b.poll(context.Background()) // the next poll, in time
	if s := ch.get(); len(s) != 1 {
		t.Fatalf("changes %v: a poll within the grace period reported again", s)
	}

	// A request handed out, then the relay vanishes before answering.
	b.AnswerWait = 5 * time.Second
	go func() {
		time.Sleep(5 * time.Millisecond)
		b.poll(context.Background()) // takes the request, never answers
	}()
	start := time.Now()
	_, err := b.Cookies(context.Background(), "https://x/")
	if !errors.Is(err, ErrNoBrowser) || time.Since(start) > 2*time.Second {
		t.Fatalf("after the relay vanished: %v after %v, want ErrNoBrowser within the grace period", err, time.Since(start))
	}
	waitFor(t, "disconnected", func() bool { return !b.Connected() })
	// The bridge calls onChange after it changes its state, without its lock, so the "false" may
	// arrive a moment after Connected says so (it did once, under the full parallel gate).
	waitFor(t, "the disconnect reported", func() bool { return len(ch.get()) >= 2 })
	if s := ch.get(); len(s) != 2 || s[1] {
		t.Fatalf("changes %v, want [true false]", s)
	}
}

func TestCloseEndsPolls(t *testing.T) {
	b := quickBridge()
	b.PollWait = time.Minute
	done := make(chan struct{})
	go func() { b.poll(context.Background()); close(done) }()
	waitFor(t, "connected", b.Connected)
	b.close()
	b.close() // twice is fine
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the poll outlived close")
	}
}

// Through the API: the relay's endpoints, /health and the browser event.
func TestBridgeEndpoints(t *testing.T) {
	e := newEnv(t, 1)
	bridge := quickBridge()
	events := openEvents(t, e.listen(func(c *Config) { c.Bridge = bridge }))

	if h := decode[map[string]any](t, e.do("GET", "/v1/health", nil)); h["browserConnected"] != false {
		t.Fatalf("health before any poll: %v", h)
	}
	if ev := next(t, events, "an event", func(event) bool { return true })[0]; ev.name != "browser" || string(ev.data) != `{"connected":false}` {
		t.Fatalf("first event %s %s", ev.name, ev.data)
	}
	browser := func(want string) {
		t.Helper()
		next(t, events, "browser "+want, func(ev event) bool { return ev.name == "browser" && string(ev.data) == want })
	}

	polled := make(chan map[string][]bridgeRequest, 1)
	go func() {
		w := e.do("POST", "/v1/bridge/poll", map[string]any{})
		polled <- decode[map[string][]bridgeRequest](t, w)
	}()
	waitFor(t, "connected", bridge.Connected)
	if h := decode[map[string]any](t, e.do("GET", "/v1/health", nil)); h["browserConnected"] != true {
		t.Fatalf("health while polling: %v", h)
	}
	browser(`{"connected":true}`)

	got := make(chan string, 1)
	go func() {
		c, err := bridge.Cookies(context.Background(), "https://x/v.mp4")
		got <- c + errorText(err)
	}()
	reqs := (<-polled)["requests"]
	if len(reqs) != 1 || reqs[0].URL != "https://x/v.mp4" {
		t.Fatalf("poll reply %+v", reqs)
	}
	w := e.do("POST", "/v1/bridge/reply", map[string]any{"replies": []map[string]string{{"id": reqs[0].ID, "cookie": "sid=1"}}})
	expectStatus(t, w, 204)
	if c := <-got; c != "sid=1" {
		t.Fatalf("Cookies = %q", c)
	}

	// An idle poll returns an empty list, not null.
	if w := e.do("POST", "/v1/bridge/poll", map[string]any{}); !strings.Contains(w.Body.String(), `"requests":[]`) {
		t.Fatalf("idle poll: %s", w.Body.String())
	}
	browser(`{"connected":false}`) // after the grace period

	// The bridge endpoints need the token like every other, and take only their own shape.
	expectError(t, e.do("POST", "/v1/bridge/poll", map[string]any{}, func(r *http.Request) { r.Header.Del("Authorization") }), 401, "unauthorized")
	expectError(t, e.do("POST", "/v1/bridge/reply", map[string]any{"nope": 1}), 400, "invalid_request")
	expectError(t, e.do("GET", "/v1/bridge/poll", nil), 405, "method_not_allowed")
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return " error: " + err.Error()
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}
