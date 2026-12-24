// SPDX-License-Identifier: GPL-3.0-or-later

package bridge

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// polls hands out the given poll replies one per poll, then blocks like an idle long poll.
func polls(replies ...string) func(ctx context.Context) (int, string, []byte, error) {
	var mu sync.Mutex
	return func(ctx context.Context) (int, string, []byte, error) {
		mu.Lock()
		if len(replies) > 0 {
			r := replies[0]
			replies = replies[1:]
			mu.Unlock()
			return 200, "application/json", []byte(r), nil
		}
		mu.Unlock()
		<-ctx.Done()
		return 0, "", nil, ctx.Err()
	}
}

func (f *fakeEngine) replies() []string {
	var out []string
	for _, c := range f.callLog() {
		if body, ok := strings.CutPrefix(c, "POST /bridge/reply "); ok {
			out = append(out, body)
		}
	}
	return out
}

// T16: once the extension offers cookies, the relay polls the engine, asks the extension for
// each request, and posts the answers back. Neither the cookies nor the URL's query reach the log.
func TestProvidingCookies(t *testing.T) {
	eng := &fakeEngine{poll: polls(`{"requests":[{"id":"c1","kind":"cookies","url":"https://cdn.example/v.mp4?sig=SECRET-QUERY"},{"id":"c2","kind":"cookies","url":"https://other.example/a"}]}`)}
	c := newChrome(t, &Relay{Version: "test"}, always(eng))
	c.send(map[string]any{"id": 1, "type": "provide"})
	if m := c.next(); m["type"] != "providing" || m["id"] != 1.0 {
		t.Fatalf("provide: %v", m)
	}
	first, second := c.nextOf("cookie-request"), c.nextOf("cookie-request")
	if first["id"] != "c1" || first["url"] != "https://cdn.example/v.mp4?sig=SECRET-QUERY" || second["id"] != "c2" {
		t.Fatalf("requests %v %v", first, second)
	}
	c.send(map[string]any{"type": "cookie-reply", "id": "c1", "cookie": "sid=SECRET-COOKIE"})
	c.send(map[string]any{"type": "cookie-reply", "id": "c2", "error": "no host permission"})
	waitUntil(t, "both answers posted", func() bool { return len(eng.replies()) == 2 })
	got := strings.Join(eng.replies(), " ")
	if !strings.Contains(got, `{"replies":[{"id":"c1","cookie":"sid=SECRET-COOKIE"}]}`) ||
		!strings.Contains(got, `{"replies":[{"id":"c2","cookie":"","error":"no host permission"}]}`) {
		t.Fatalf("posted %s", got)
	}

	// An answer to a request this relay never forwarded (or answered twice) goes nowhere.
	c.send(map[string]any{"id": 9, "type": "cookie-reply", "id2": "x"})
	c.send(map[string]any{"type": "cookie-reply", "id": "c1", "cookie": "again"})
	if m := c.nextOf("error"); errorCode(m) != "unknown_request" {
		t.Fatalf("stray answer: %v", m)
	}
	if m := c.nextOf("error"); errorCode(m) != "unknown_request" {
		t.Fatalf("second answer: %v", m)
	}
	if len(eng.replies()) != 2 {
		t.Fatalf("stray answers were posted: %q", eng.replies())
	}

	// A second provide doesn't start a second poll loop.
	c.send(map[string]any{"id": 2, "type": "provide"})
	c.nextOf("providing")
	time.Sleep(50 * time.Millisecond)
	if n := strings.Count(strings.Join(eng.callLog(), "\n"), "/bridge/poll"); n != 2 {
		t.Fatalf("%d polls, want the first (answered) and one waiting", n)
	}

	c.in.Close()
	<-c.done
	c.done <- nil
	if log := c.log.String(); strings.Contains(log, "SECRET") {
		t.Fatalf("the log holds a secret:\n%s", log)
	} else if !strings.Contains(log, "cdn.example") {
		t.Fatalf("the log doesn't name the host asked about:\n%s", log)
	}
}

// Without an engine the loop keeps trying, and starts the engine only the first time.
func TestProvideRetries(t *testing.T) {
	eng := &fakeEngine{poll: polls(`{"requests":[{"id":"c1","kind":"cookies","url":"https://x/"}]}`)}
	var mu sync.Mutex
	n := 0
	var starts []bool
	c := newChrome(t, &Relay{Version: "test"}, func(start bool) (Engine, error) {
		mu.Lock()
		defer mu.Unlock()
		starts = append(starts, start)
		if n++; n <= 2 {
			return nil, context.DeadlineExceeded
		}
		return eng, nil
	})
	c.send(map[string]any{"id": 1, "type": "provide"})
	if m := c.nextOf("cookie-request"); m["id"] != "c1" {
		t.Fatalf("request %v", m)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(starts) != 3 || !starts[0] || starts[1] || starts[2] {
		t.Fatalf("Connect(start) calls %v, want [true false false]", starts)
	}
}

// While the app isn't running, relay.log says so once, not every 2 s: 85 % of it was that one line. It says when the
// engine is back, and a different error is news.
func TestRepeatedPollErrorIsLoggedOnce(t *testing.T) {
	ask := `{"requests":[{"id":"c1","kind":"cookies","url":"https://x/"}]}`
	eng := &fakeEngine{poll: polls(ask, ask)}
	var mu sync.Mutex
	n := 0
	c := newChrome(t, &Relay{Version: "test", Retry: time.Millisecond}, func(bool) (Engine, error) {
		mu.Lock()
		defer mu.Unlock()
		n++
		switch {
		case n <= 5:
			return nil, errors.New("the engine isn't running")
		case n == 6:
			return nil, errors.New("the engine refused")
		}
		return eng, nil
	})
	c.send(map[string]any{"id": 1, "type": "provide"})
	c.nextOf("cookie-request")
	c.nextOf("cookie-request") // the first poll is over, and logged
	c.in.Close()
	<-c.done
	c.done <- nil // for the cleanup
	text := c.log.String()
	if got := strings.Count(text, "isn't running"); got != 1 {
		t.Errorf("the same error is logged %d times, want 1:\n%s", got, text)
	}
	if !strings.Contains(text, "the engine refused") || !strings.Contains(text, `"cookie poll works again" failures=6`) {
		t.Errorf("want the other error, and that it works again after 6 failures:\n%s", text)
	}
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// T18b: resolve requests go to the extension as resolve-request, and its answers go back to the
// engine with their status and media. "needs-you" keeps the request open for the final answer.
// The media address never reaches the log; the status does.
func TestForwardingResolves(t *testing.T) {
	eng := &fakeEngine{poll: polls(`{"requests":[{"id":"r1","kind":"resolve","url":"https://site.example/watch?v=SECRET-PAGE"},{"id":"x1","kind":"later","url":"https://x/"}]}`)}
	c := newChrome(t, &Relay{Version: "test"}, always(eng))
	c.send(map[string]any{"id": 1, "type": "provide"})
	c.nextOf("providing")
	if m := c.nextOf("resolve-request"); m["id"] != "r1" || m["url"] != "https://site.example/watch?v=SECRET-PAGE" {
		t.Fatalf("request %v", m)
	}
	c.send(map[string]any{"type": "resolve-reply", "id": "r1", "status": "needs-you"})
	c.send(map[string]any{"type": "cookie-reply", "id": "r1", "cookie": "sid=1"}) // the wrong kind
	if m := c.nextOf("error"); errorCode(m) != "unknown_request" {
		t.Fatalf("cookie answer to a resolve: %v", m)
	}
	c.send(map[string]any{"type": "resolve-reply", "id": "r1", "status": "found",
		"media": map[string]any{"url": "https://cdn.example/v.mp4?sig=SECRET-MEDIA", "size": 5, "headers": map[string]string{"Referer": "https://site.example/"}}})
	waitUntil(t, "both answers posted", func() bool { return len(eng.replies()) == 2 })
	got := eng.replies()
	if got[0] != `{"replies":[{"id":"r1","status":"needs-you"}]}` ||
		got[1] != `{"replies":[{"id":"r1","status":"found","media":{"headers":{"Referer":"https://site.example/"},"size":5,"url":"https://cdn.example/v.mp4?sig=SECRET-MEDIA"}}]}` {
		t.Fatalf("posted %q", got)
	}
	c.send(map[string]any{"type": "resolve-reply", "id": "r1", "status": "found"}) // answered already
	if m := c.nextOf("error"); errorCode(m) != "unknown_request" {
		t.Fatalf("second final answer: %v", m)
	}

	c.in.Close()
	<-c.done
	c.done <- nil
	log := c.log.String()
	if strings.Contains(log, "SECRET") {
		t.Fatalf("the log holds an address:\n%s", log)
	}
	if !strings.Contains(log, "resolve request") || !strings.Contains(log, "site.example") || !strings.Contains(log, "status=found") {
		t.Fatalf("the log doesn't say what was resolved:\n%s", log)
	}
}

// T18d: a resolve's click reaches the extension only when it is true, and only on a resolve.
func TestForwardingPosterClick(t *testing.T) {
	eng := &fakeEngine{poll: polls(`{"requests":[{"id":"r1","kind":"resolve","url":"https://a.example/","click":true},` +
		`{"id":"r2","kind":"resolve","url":"https://b.example/"},{"id":"c3","kind":"cookies","url":"https://c.example/","click":true}]}`)}
	c := newChrome(t, &Relay{Version: "test"}, always(eng))
	c.send(map[string]any{"id": 1, "type": "provide"})
	c.nextOf("providing")
	if m := c.nextOf("resolve-request"); m["id"] != "r1" || m["click"] != true {
		t.Fatalf("first %v", m)
	}
	if m := c.nextOf("resolve-request"); m["id"] != "r2" || m["click"] != nil {
		t.Fatalf("second %v", m)
	}
	if m := c.nextOf("cookie-request"); m["id"] != "c3" || m["click"] != nil {
		t.Fatalf("cookies %v", m)
	}
}

// T18c: the engine's cancel reaches the extension as resolve-cancel, only for a resolve this relay
// forwarded and that is still open; the tab's answer after it is refused. Other cancels are dropped.
func TestForwardingCancels(t *testing.T) {
	eng := &fakeEngine{poll: polls(
		`{"requests":[{"id":"r1","kind":"resolve","url":"https://site.example/a"},{"id":"r2","kind":"resolve","url":"https://site.example/b"}]}`,
		`{"requests":[{"id":"r9","kind":"cancel"},{"id":"c3","kind":"cancel"},{"id":"r1","kind":"cancel"}]}`,
	)}
	c := newChrome(t, &Relay{Version: "test"}, always(eng))
	c.send(map[string]any{"id": 1, "type": "provide"})
	c.nextOf("providing")
	c.nextOf("resolve-request")
	c.nextOf("resolve-request")
	if m := c.nextOf("resolve-cancel"); m["id"] != "r1" || len(m) != 2 {
		t.Fatalf("cancel %v", m)
	}
	c.send(map[string]any{"type": "resolve-reply", "id": "r1", "status": "closed"})
	if m := c.nextOf("error"); errorCode(m) != "unknown_request" {
		t.Fatalf("answer to a canceled resolve: %v", m)
	}
	c.send(map[string]any{"type": "resolve-reply", "id": "r2", "status": "none"}) // r2 still open
	waitUntil(t, "r2 answered", func() bool { return len(eng.replies()) == 1 })
	if got := eng.replies(); got[0] != `{"replies":[{"id":"r2","status":"none"}]}` {
		t.Fatalf("posted %q", got)
	}
	c.in.Close()
	<-c.done
	c.done <- nil
	if log := c.log.String(); strings.Count(log, "resolve cancel") != 1 {
		t.Fatalf("the log should name the one cancel:\n%s", log)
	}
}

// Spec v2 contract 11: a token request goes to the extension as a token-request, and its answer
// back as {id, token}; the value never reaches the relay's log. A token answer to a cookie request
// (or the other way round) goes nowhere.
func TestProvidingTokens(t *testing.T) {
	eng := &fakeEngine{poll: polls(`{"requests":[{"id":"t1","kind":"token","url":"https://api.example/v.mp4?sig=SECRET-QUERY"},{"id":"c2","kind":"cookies","url":"https://other.example/a"}]}`)}
	logged := &lockedLog{}
	c := newChrome(t, &Relay{Version: "test", Log: slog.New(slog.NewTextHandler(logged, nil))}, always(eng))
	c.send(map[string]any{"id": 1, "type": "provide"})
	c.nextOf("providing")
	if m := c.nextOf("token-request"); m["id"] != "t1" || m["url"] != "https://api.example/v.mp4?sig=SECRET-QUERY" {
		t.Fatalf("request %v", m)
	}
	c.nextOf("cookie-request")
	c.send(map[string]any{"type": "token-reply", "id": "c2", "token": "Bearer WRONG-KIND"})
	if m := c.nextOf("error"); errorCode(m) != "unknown_request" {
		t.Fatalf("a token answer to a cookie request: %v", m)
	}
	c.send(map[string]any{"type": "token-reply", "id": "t1", "token": "Bearer SECRET-TOKEN"})
	waitUntil(t, "the answer posted", func() bool { return len(eng.replies()) == 1 })
	if got := eng.replies()[0]; got != `{"replies":[{"id":"t1","token":"Bearer SECRET-TOKEN"}]}` {
		t.Fatalf("posted %s", got)
	}
	if strings.Contains(logged.String(), "SECRET") {
		t.Fatalf("the log holds a secret:\n%s", logged.String())
	}
}

// lockedLog is a log the relay's goroutines write while the test reads it.
type lockedLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// An engine from before Settings moved into the app may still hand the relay a "settings" request
// (T39's Open Settings in Chrome). The extension has no Settings page now: the relay drops the
// request like any kind it doesn't know, and sends Chrome nothing.
func TestOldSettingsRequestIsDropped(t *testing.T) {
	eng := &fakeEngine{poll: polls(`{"requests":[{"id":"s4","kind":"settings"},{"id":"c5","kind":"cookies","url":"https://a.example/x"}]}`)}
	c := newChrome(t, &Relay{Version: "test"}, always(eng))
	c.send(map[string]any{"id": 1, "type": "provide"})
	c.nextOf("providing")
	if m := c.next(); m["type"] != "cookie-request" || m["id"] != "c5" {
		t.Fatalf("the first message after providing: %v, want the cookie request", m)
	}
}
