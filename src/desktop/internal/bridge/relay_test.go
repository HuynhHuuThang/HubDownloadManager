// SPDX-License-Identifier: GPL-3.0-or-later

package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
)

// fakeEngine records the calls the relay makes and answers them.
type fakeEngine struct {
	mu     sync.Mutex
	calls  []string // "POST /batches {...}"
	raw    func(method, path string, body []byte) (int, string, []byte, error)
	poll   func(ctx context.Context) (int, string, []byte, error) // POST /bridge/poll, when set
	events chan client.Event                                      // a stream: Events reads it until it is closed
}

func (f *fakeEngine) SendRaw(ctx context.Context, method, path string, body []byte) (int, string, []byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, method+" "+path+" "+string(body))
	f.mu.Unlock()
	if f.poll != nil && path == "/bridge/poll" {
		return f.poll(ctx)
	}
	if f.raw == nil {
		return 200, "application/json", []byte(`{"ok":true}`), nil
	}
	return f.raw(method, path, body)
}

func (f *fakeEngine) Events(ctx context.Context, fn func(client.Event) error) error {
	f.mu.Lock()
	events := f.events
	f.mu.Unlock()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev, ok := <-events:
			if !ok {
				return client.ErrStreamClosed
			}
			if err := fn(ev); err != nil {
				return err
			}
		}
	}
}

func (f *fakeEngine) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// chrome plays Chrome: it runs a relay over two pipes, sends it messages and reads its answers.
type chrome struct {
	t      *testing.T
	in     *io.PipeWriter // to the relay's stdin
	out    chan map[string]any
	done   chan error
	log    *bytes.Buffer
	mu     sync.Mutex
	starts []bool // the start argument of every Connect call
}

func newChrome(t *testing.T, r *Relay, connect func(start bool) (Engine, error)) *chrome {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &chrome{t: t, in: inW, out: make(chan map[string]any, 1000), done: make(chan error, 1), log: &bytes.Buffer{}}
	r.Connect = func(start bool) (Engine, error) {
		c.mu.Lock()
		c.starts = append(c.starts, start)
		c.mu.Unlock()
		return connect(start)
	}
	if r.Log == nil {
		r.Log = slog.New(slog.NewTextHandler(&syncWriter{w: c.log}, nil))
	}
	if r.Retry == 0 {
		r.Retry = 20 * time.Millisecond
	}
	go func() {
		c.done <- r.Run(context.Background(), inR, outW)
		outW.Close()
	}()
	go func() {
		for {
			msg, err := ReadMessage(outR, MaxOut)
			if err != nil {
				close(c.out)
				return
			}
			if len(msg) > MaxOut {
				t.Errorf("a %d-byte message reached Chrome", len(msg))
			}
			var m map[string]any
			if err := json.Unmarshal(msg, &m); err != nil {
				t.Errorf("not JSON: %q", msg)
			}
			c.out <- m
		}
	}()
	t.Cleanup(func() {
		inW.Close()
		select {
		case <-c.done:
		case <-time.After(5 * time.Second):
			t.Error("the relay didn't stop after Chrome closed the pipe")
		}
	})
	return c
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

func (c *chrome) send(v any) {
	c.t.Helper()
	data, _ := json.Marshal(v)
	if _, err := c.in.Write(frame(string(data))); err != nil {
		c.t.Fatal(err)
	}
}

// next returns the next message the relay sent.
func (c *chrome) next() map[string]any {
	c.t.Helper()
	select {
	case m, ok := <-c.out:
		if !ok {
			c.t.Fatal("the relay closed its stdout")
		}
		return m
	case <-time.After(5 * time.Second):
		c.t.Fatal("no message from the relay")
	}
	return nil
}

// nextOf skips messages until one of type typ.
func (c *chrome) nextOf(typ string) map[string]any {
	c.t.Helper()
	for {
		if m := c.next(); m["type"] == typ {
			return m
		}
	}
}

func always(e Engine) func(bool) (Engine, error) {
	return func(bool) (Engine, error) { return e, nil }
}

func errorCode(m map[string]any) string {
	e, _ := m["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

func TestAPIRequestsPassThrough(t *testing.T) {
	eng := &fakeEngine{raw: func(method, path string, body []byte) (int, string, []byte, error) {
		if path == "/batches" && method == "POST" {
			return 201, "application/json", []byte(`{"batchId":"b1","jobIds":["j1"],"warnings":[]}`), nil
		}
		return 400, "application/json", []byte(`{"error":{"code":"invalid_request","message":"no"}}`), nil
	}}
	c := newChrome(t, &Relay{Version: "test"}, always(eng))

	c.send(map[string]any{"id": 7, "type": "api", "method": "POST", "path": "/batches", "body": map[string]any{"list": map[string]any{"items": []any{}}}})
	m := c.next()
	if m["type"] != "reply" || m["id"] != 7.0 || m["status"] != 201.0 || m["contentType"] != "application/json" {
		t.Fatalf("reply %v", m)
	}
	if body, _ := m["body"].(map[string]any); body["batchId"] != "b1" {
		t.Fatalf("reply body %v, want the engine's JSON as an object", m["body"])
	}
	if got := eng.callLog(); len(got) != 1 || got[0] != `POST /batches {"list":{"items":[]}}` {
		t.Fatalf("engine saw %q", got)
	}

	// Error statuses are replies too: the extension shows the engine's own message.
	c.send(map[string]any{"id": "x", "type": "api", "method": "GET", "path": "/jobs?state=nope"})
	m = c.next()
	if m["type"] != "reply" || m["id"] != "x" || m["status"] != 400.0 {
		t.Fatalf("error reply %v", m)
	}
	if got := eng.callLog(); got[1] != "GET /jobs?state=nope " {
		t.Fatalf("GET with a query: engine saw %q", got[1])
	}
}

// Replies above Chrome's 1 MB limit arrive as parts that join back into the exact reply.
func TestBigRepliesComeInParts(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`[`)
	for i := 0; sb.Len() < 3<<20; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(`{"file":"vidéo ✓ <&> \"quoted\" ` + strings.Repeat("é", 50) + `"}`)
	}
	sb.WriteString(`]`)
	big := sb.String()
	eng := &fakeEngine{raw: func(string, string, []byte) (int, string, []byte, error) {
		return 200, "application/json", []byte(big), nil
	}}
	c := newChrome(t, &Relay{Version: "test"}, always(eng))
	c.send(map[string]any{"id": 1, "type": "api", "method": "GET", "path": "/jobs"})

	var joined strings.Builder
	parts := 0
	for {
		m := c.next()
		if m["id"] != 1.0 {
			t.Fatalf("message for another id: %v", m)
		}
		if m["type"] == "reply-part" {
			joined.WriteString(m["text"].(string))
			parts++
			continue
		}
		if m["type"] != "reply" || m["status"] != 200.0 || m["parts"] != float64(parts) || m["body"] != nil {
			t.Fatalf("final reply %v after %d parts", m, parts)
		}
		break
	}
	if parts < 3 || joined.String() != big {
		t.Fatalf("%d parts joined into %d bytes, want the %d-byte reply", parts, joined.Len(), len(big))
	}
}

// The relay passes only API calls through: never its own bridge endpoints, the event stream
// (that is `subscribe`), or anything that isn't a path below /v1.
func TestRefusedRequests(t *testing.T) {
	eng := &fakeEngine{}
	c := newChrome(t, &Relay{Version: "test"}, always(eng))
	for i, bad := range []map[string]any{
		{"method": "GET", "path": "/bridge/poll"},
		{"method": "POST", "path": "/jobs/j1/open"}, // the window's only: a program would run
		{"method": "POST", "path": "/jobs/j1/trash"},
		{"method": "POST", "path": "/jobs/j1/%74rash?x=1"},
		{"method": "POST", "path": "/bridge/reply"},
		{"method": "GET", "path": "/events"},
		{"method": "GET", "path": "/batches/../bridge/poll"},
		{"method": "GET", "path": "/batches/%2e%2e/bridge/poll"},
		{"method": "GET", "path": "http://evil.example/x"},
		{"method": "GET", "path": "//evil.example/x"},
		{"method": "GET", "path": "batches"},
		{"method": "GET", "path": "/batches\\..\\x"},
		{"method": "GET", "path": "/batches#frag"},
		{"method": "PATCH", "path": "/settings"},
		{"method": "get", "path": "/batches"},
		{"method": "GET", "path": ""},
		{"method": "POST", "path": "/ui/settings"}, // gone; was the app's
		{"method": "GET", "path": "/pages"},
		{"method": "GET", "path": "/pages/other"},
		{"method": "GET", "path": "/pages/settings/x"},
		{"method": "POST", "path": "/ui"},
		{"method": "POST", "path": "/ui/show/x"},
		{"method": "POST", "path": "/ui/show/../settings"},
		{"method": "POST", "path": "/shutdown"},
	} {
		bad["id"], bad["type"] = i, "api"
		c.send(bad)
		m := c.next()
		if m["type"] != "error" || m["id"] != float64(i) || errorCode(m) != "bad_request" {
			t.Errorf("%v: %v, want a bad_request error", bad, m)
		}
	}
	if got := eng.callLog(); len(got) != 0 {
		t.Fatalf("the engine was called: %q", got)
	}
}

func TestBadMessagesDontStopTheRelay(t *testing.T) {
	c := newChrome(t, &Relay{Version: "test", MaxMessage: 100}, always(&fakeEngine{}))
	c.in.Write(frame(`{not json`))
	if m := c.next(); m["type"] != "error" || errorCode(m) != "bad_message" || m["id"] != nil {
		t.Fatalf("broken JSON: %v", m)
	}
	c.send(map[string]any{"id": 2, "type": "dance"})
	if m := c.next(); m["type"] != "error" || errorCode(m) != "unknown_type" || m["id"] != 2.0 {
		t.Fatalf("unknown type: %v", m)
	}
	c.send(map[string]any{"id": 3, "type": "api", "path": "/x", "pad": strings.Repeat("p", 200)})
	if m := c.next(); m["type"] != "error" || errorCode(m) != "too_large" {
		t.Fatalf("over MaxMessage: %v", m)
	}
	c.send(map[string]any{"id": 4, "type": "api", "method": "GET", "path": "/batches"})
	if m := c.next(); m["type"] != "reply" || m["id"] != 4.0 {
		t.Fatalf("after the bad messages: %v", m)
	}
}

func TestHello(t *testing.T) {
	eng := &fakeEngine{raw: func(method, path string, _ []byte) (int, string, []byte, error) {
		return 200, "application/json", []byte(`{"version":"1.2.3","uptime":5,"browserConnected":false}`), nil
	}}
	c := newChrome(t, &Relay{Version: "9.9.9"}, always(eng))
	c.send(map[string]any{"id": 1, "type": "hello"})
	m := c.next()
	engine, _ := m["engine"].(map[string]any)
	if m["type"] != "hello" || m["id"] != 1.0 || m["relay"] != "9.9.9" || engine["version"] != "1.2.3" {
		t.Fatalf("hello: %v", m)
	}
	if got := eng.callLog(); len(got) != 1 || got[0] != "GET /health " {
		t.Fatalf("engine saw %q", got)
	}
}

func TestEngineUnavailable(t *testing.T) {
	down := errors.New("the engine didn't start within 15s")
	c := newChrome(t, &Relay{Version: "test"}, func(bool) (Engine, error) { return nil, down })
	for i, msg := range []map[string]any{
		{"type": "hello"},
		{"type": "api", "method": "GET", "path": "/batches"},
	} {
		msg["id"] = i
		c.send(msg)
		m := c.next()
		e, _ := m["error"].(map[string]any)
		if m["type"] != "error" || m["id"] != float64(i) || e["code"] != "engine_unavailable" || !strings.Contains(e["message"].(string), "15s") {
			t.Fatalf("%v: %v", msg["type"], m)
		}
	}
	for _, start := range c.starts {
		if !start {
			t.Fatal("a request connected without starting the engine")
		}
	}
}

// A request that got no answer drops the engine, so the next request connects (and starts) anew.
// The failed request itself isn't sent again: the engine may have acted on it.
func TestLostEngineIsFoundAgain(t *testing.T) {
	broken := &fakeEngine{raw: func(string, string, []byte) (int, string, []byte, error) {
		return 0, "", nil, errors.New("the engine stopped answering: connection refused")
	}}
	good := &fakeEngine{}
	var mu sync.Mutex
	n := 0
	c := newChrome(t, &Relay{Version: "test"}, func(bool) (Engine, error) {
		mu.Lock()
		defer mu.Unlock()
		if n++; n == 1 {
			return broken, nil
		}
		return good, nil
	})
	c.send(map[string]any{"id": 1, "type": "api", "method": "POST", "path": "/batches", "body": map[string]any{}})
	if m := c.next(); errorCode(m) != "engine_unavailable" {
		t.Fatalf("lost engine: %v", m)
	}
	c.send(map[string]any{"id": 2, "type": "api", "method": "GET", "path": "/batches"})
	if m := c.next(); m["type"] != "reply" {
		t.Fatalf("second request: %v", m)
	}
	if len(broken.callLog()) != 1 || len(good.callLog()) != 1 {
		t.Fatalf("calls: broken %q, good %q", broken.callLog(), good.callLog())
	}
}

// subscribe forwards the engine's events, says when the engine goes away and comes back, and
// reconnects without starting the engine again (the user may have stopped it on purpose).
func TestSubscribeForwardsEvents(t *testing.T) {
	first := &fakeEngine{events: make(chan client.Event, 10)}
	second := &fakeEngine{events: make(chan client.Event, 10)}
	var mu sync.Mutex
	n := 0
	c := newChrome(t, &Relay{Version: "test"}, func(bool) (Engine, error) {
		mu.Lock()
		defer mu.Unlock()
		switch n++; {
		case n == 1:
			return first, nil
		case n <= 3:
			return nil, errors.New("not running") // two failed reconnects
		default:
			return second, nil
		}
	})
	c.send(map[string]any{"id": 1, "type": "subscribe"})
	if m := c.next(); m["type"] != "subscribed" || m["id"] != 1.0 {
		t.Fatalf("subscribe: %v", m)
	}
	if m := c.nextOf("engine"); m["connected"] != true {
		t.Fatalf("engine state %v", m)
	}
	first.events <- client.Event{Name: "job", Data: json.RawMessage(`{"id":"j1","state":"done"}`)}
	m := c.next()
	data, _ := m["data"].(map[string]any)
	if m["type"] != "event" || m["event"] != "job" || data["state"] != "done" {
		t.Fatalf("event %v", m)
	}
	close(first.events) // the engine stopped
	if m := c.next(); m["type"] != "engine" || m["connected"] != false {
		t.Fatalf("after the stream ended: %v", m)
	}
	// Failed reconnects don't repeat "connected: false"; the next message is the reconnect.
	if m := c.next(); m["type"] != "engine" || m["connected"] != true {
		t.Fatalf("after reconnecting: %v", m)
	}
	second.events <- client.Event{Name: "batch", Data: json.RawMessage(`{"id":"b1"}`)}
	if m := c.next(); m["event"] != "batch" {
		t.Fatalf("event after reconnecting: %v", m)
	}
	c.mu.Lock()
	starts := append([]bool(nil), c.starts...)
	c.mu.Unlock()
	if len(starts) != 4 || !starts[0] || starts[1] || starts[2] || starts[3] {
		t.Fatalf("Connect(start) calls %v, want [true false false false]", starts)
	}

	// A second subscribe doesn't start a second stream.
	c.send(map[string]any{"id": 2, "type": "subscribe"})
	if m := c.next(); m["type"] != "subscribed" {
		t.Fatalf("second subscribe: %v", m)
	}
	second.events <- client.Event{Name: "job", Data: json.RawMessage(`{"id":"j2"}`)}
	c.next()
	select {
	case m := <-c.out:
		t.Fatalf("an event came twice: %v", m)
	case <-time.After(100 * time.Millisecond):
	}
}

// A slow request doesn't hold up the others.
func TestRequestsRunConcurrently(t *testing.T) {
	release := make(chan struct{})
	eng := &fakeEngine{raw: func(_, path string, _ []byte) (int, string, []byte, error) {
		if path == "/batches/slow/report" {
			<-release
		}
		return 200, "application/json", []byte(`{}`), nil
	}}
	c := newChrome(t, &Relay{Version: "test"}, always(eng))
	c.send(map[string]any{"id": "slow", "type": "api", "method": "GET", "path": "/batches/slow/report"})
	c.send(map[string]any{"id": "fast", "type": "api", "method": "GET", "path": "/batches"})
	if m := c.next(); m["id"] != "fast" {
		t.Fatalf("first reply %v, want the fast one", m)
	}
	close(release)
	if m := c.next(); m["id"] != "slow" {
		t.Fatalf("second reply %v", m)
	}
}

// The relay log has the method, the path and the status, never a body: lists can carry cookies.
func TestLogHasNoBodies(t *testing.T) {
	eng := &fakeEngine{raw: func(string, string, []byte) (int, string, []byte, error) {
		return 201, "application/json", []byte(`{"echo":"SECRET-REPLY"}`), nil
	}}
	c := newChrome(t, &Relay{Version: "test"}, always(eng))
	c.send(map[string]any{"id": 1, "type": "api", "method": "POST", "path": "/batches",
		"body": map[string]any{"list": map[string]any{"items": []any{map[string]any{"url": "https://x/?sig=SECRET-QUERY", "headers": map[string]any{"Cookie": "SECRET-COOKIE"}}}}}})
	c.next()
	c.in.Close()
	<-c.done
	c.done <- nil // for the cleanup
	log := c.log.String()
	if !strings.Contains(log, "POST") || !strings.Contains(log, "/batches") || !strings.Contains(log, "201") {
		t.Fatalf("the log doesn't show the request:\n%s", log)
	}
	if strings.Contains(log, "SECRET") {
		t.Fatalf("a body reached the log:\n%s", log)
	}
}

// When Chrome closes the pipe, the relay stops, event stream and all.
func TestStopsWhenChromeCloses(t *testing.T) {
	eng := &fakeEngine{events: make(chan client.Event)}
	c := newChrome(t, &Relay{Version: "test"}, always(eng))
	c.send(map[string]any{"id": 1, "type": "subscribe"})
	c.nextOf("engine")
	c.in.Close()
	select {
	case err := <-c.done:
		if err != nil {
			t.Fatalf("Run: %v, want nil after a clean close", err)
		}
		c.done <- nil
	case <-time.After(5 * time.Second):
		t.Fatal("the relay is still running")
	}
}

// T39: the popup's Review log and All downloads call POST /ui/show through the relay.
func TestUIShowPassesThrough(t *testing.T) {
	eng := &fakeEngine{raw: func(method, path string, body []byte) (int, string, []byte, error) {
		return 202, "application/json", []byte(`{"app":"started"}`), nil
	}}
	c := newChrome(t, &Relay{Version: "test"}, always(eng))
	c.send(map[string]any{"id": 7, "type": "api", "method": "POST", "path": "/ui/show", "body": map[string]string{"page": "review"}})
	if m := c.next(); m["type"] != "reply" || m["id"] != 7.0 || m["status"] != 202.0 {
		t.Fatalf("reply %v", m)
	}
	if got := eng.callLog(); len(got) != 1 || !strings.HasPrefix(got[0], "POST /ui/show") {
		t.Fatalf("the engine got %q", got)
	}
}

// Spec contract 15.5: the receiver reads the Pagination Controller's settings and adds its
// activity lines through the relay.
func TestPagesRoutesPassThrough(t *testing.T) {
	eng := &fakeEngine{raw: func(method, path string, body []byte) (int, string, []byte, error) {
		return 200, "application/json", []byte(`{}`), nil
	}}
	c := newChrome(t, &Relay{Version: "test"}, always(eng))
	c.send(map[string]any{"id": 1, "type": "api", "method": "GET", "path": "/pages/settings"})
	c.send(map[string]any{"id": 2, "type": "api", "method": "PUT", "path": "/pages/settings", "body": map[string]any{"settleS": 3}})
	c.send(map[string]any{"id": 3, "type": "api", "method": "POST", "path": "/pages/activity", "body": map[string]any{"at": 1, "dir": "in"}})
	for range 3 {
		if m := c.next(); m["type"] != "reply" {
			t.Fatalf("reply %v", m)
		}
	}
	if got := eng.callLog(); len(got) != 3 {
		t.Fatalf("the engine got %q", got)
	}
}
