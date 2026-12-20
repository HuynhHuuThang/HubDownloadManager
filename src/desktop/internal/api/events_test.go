// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/stream"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// listen serves e's scheduler over real HTTP on 127.0.0.1 and returns the base URL. change
// adjusts the Config.
func (e *env) listen(change func(*Config)) string {
	e.t.Helper()
	ts := httptest.NewUnstartedServer(nil)
	ts.Listener = smallBuffers{ts.Listener}
	cfg := Config{Token: testToken, Port: ts.Listener.Addr().(*net.TCPAddr).Port, Version: "test", Started: time.Now()}
	if change != nil {
		change(&cfg)
	}
	e.api.Close()
	e.api, e.port = New(e.sched, cfg), cfg.Port
	ts.Config.Handler = e.api
	ts.Start()
	e.t.Cleanup(ts.Close)
	e.t.Cleanup(e.api.Close) // first: it ends the event streams, which ts.Close waits for
	return ts.URL
}

// smallBuffers gives accepted connections a small send buffer, so a client that stops reading
// blocks the server's writes after kilobytes rather than megabytes.
type smallBuffers struct{ net.Listener }

func (l smallBuffers) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if tc, ok := c.(*net.TCPConn); ok {
		tc.SetWriteBuffer(16 << 10)
	}
	return c, err
}

type event struct {
	name string
	data json.RawMessage
}

// openEvents opens /v1/events and sends what arrives to the returned channel, which closes when the
// stream ends.
func openEvents(t *testing.T, base string) <-chan event {
	t.Helper()
	return openEventsAs(t, base, "")
}

// openEventsAs is openEvents for a named client ("app": the desktop app's stream, T39).
func openEventsAs(t *testing.T, base, name string) <-chan event {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	path := "/v1/events"
	if name != "" {
		path += "?client=" + name
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", base+path, nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("events: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	out := make(chan event, 100_000)
	go func() {
		defer close(out)
		defer resp.Body.Close()
		var ev event
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				ev.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				ev.data = json.RawMessage(strings.TrimPrefix(line, "data: "))
			case line == "" && ev.name != "":
				out <- ev
				ev = event{}
			}
		}
	}()
	return out
}

type jobEv struct {
	ID          string         `json:"id"`
	BatchID     string         `json:"batchId"`
	State       store.JobState `json:"state"`
	Received    int64          `json:"received"`
	Speed       int64          `json:"speed"`
	Connections int            `json:"connections"`
	Removed     bool           `json:"removed"`
}

func (e *env) post(base, path string, body any) *http.Response {
	e.t.Helper()
	data, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", base+path, bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp
}

// next waits for an event that pass accepts, failing after 20 s or when the stream ends.
func next(t *testing.T, events <-chan event, what string, pass func(event) bool) []event {
	t.Helper()
	var skipped []event
	deadline := time.After(20 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatalf("the stream ended while waiting for %s", what)
			}
			skipped = append(skipped, ev)
			if pass(ev) {
				return skipped
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// T12: an SSE client receives every state change, in order, with progress in between.
func TestEventsStreamStateChangesInOrder(t *testing.T) {
	e := newEnvWith(t, 1, scheduler.Options{Download: quick.Download, ProgressEvery: 50 * time.Millisecond})
	base := e.listen(func(c *Config) { c.EventsEvery = 50 * time.Millisecond })
	events := openEvents(t, base)
	first := next(t, events, "the browser event", func(event) bool { return true })
	if first[0].name != "browser" || string(first[0].data) != `{"connected":false}` {
		t.Fatalf("first event %s %s, want browser", first[0].name, first[0].data)
	}

	url := e.srv.Handle("/a.bin", &testserver.File{Content: testserver.Bytes(1 << 20), BytesPerSecond: 256 * 1024}) // 4 connections: about 1 s
	resp := e.post(base, "/v1/batches", map[string]any{"list": listOf(url), "settings": map[string]any{"minPartSize": 65536}})
	if resp.StatusCode != 201 {
		t.Fatalf("POST /batches: %d", resp.StatusCode)
	}
	var b added
	json.NewDecoder(resp.Body).Decode(&b)
	resp.Body.Close()

	var states []store.JobState
	progress := 0
	seen := next(t, events, "the job is done", func(ev event) bool {
		if ev.name != "job" {
			return false
		}
		var j jobEv
		json.Unmarshal(ev.data, &j)
		if len(states) == 0 || states[len(states)-1] != j.State {
			states = append(states, j.State)
		} else if j.State == store.StateDownloading && j.Speed > 0 && j.Connections > 0 {
			progress++
		}
		return j.State == store.StateDone
	})
	want := []store.JobState{store.StateProbing, store.StateDownloading, store.StateVerifying, store.StateDone}
	if fmt.Sprint(states) != fmt.Sprint(want) {
		t.Fatalf("states %v, want %v", states, want)
	}
	if progress < 5 {
		t.Fatalf("%d progress events with speed and connections in about a second", progress)
	}
	sawBatch := false
	for _, ev := range seen {
		sawBatch = sawBatch || ev.name == "batch" && strings.Contains(string(ev.data), b.BatchID)
	}
	if !sawBatch {
		t.Fatal("no batch event for the new batch")
	}
	next(t, events, "the finished batch", func(ev event) bool {
		var sum scheduler.Summary
		json.Unmarshal(ev.data, &sum)
		return ev.name == "batch" && sum.ID == b.BatchID && sum.Finished && sum.Counts[store.StateDone] == 1
	})

	// Removals are events too.
	req, _ := http.NewRequest("DELETE", base+"/v1/batches/"+b.BatchID, nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 204 {
		t.Fatalf("DELETE: %v %v", resp, err)
	}
	next(t, events, "the removed batch", func(ev event) bool {
		return ev.name == "batch" && string(ev.data) == `{"id":"`+b.BatchID+`","removed":true}`
	})
}

// A new client gets the batches that already exist, so it can draw them without waiting.
func TestNewClientGetsEveryBatch(t *testing.T) {
	e := newEnv(t, 1)
	base := e.listen(nil)
	b := e.addBatch(map[string]any{"list": listOf(e.slow("/a.bin"))})
	// Paused, so nothing changes any more: only the snapshot can tell the new client about it.
	expectStatus(t, e.do("POST", "/v1/batches/"+b.BatchID+"/pause", nil), 200)
	e.wait("the batch is paused", func() bool { s, _ := e.sched.Batch(b.BatchID); return s.Counts[store.StatePaused] == 1 })
	time.Sleep(50 * time.Millisecond) // past the flush that carries the pause
	events := openEvents(t, base)
	next(t, events, "the existing batch", func(ev event) bool {
		return ev.name == "batch" && strings.Contains(string(ev.data), `"id":"`+b.BatchID+`"`)
	})
}

// T12: a slow client doesn't slow the downloads. A client that never reads fills its socket and
// then its queue; it loses progress events, the scheduler doesn't wait for it, and a client that
// does read still sees every state change.
func TestSlowClientDoesNotSlowDownloads(t *testing.T) {
	e := newEnvWith(t, 8, scheduler.Options{Download: quick.Download, ProgressEvery: 2 * time.Millisecond})
	base := e.listen(func(c *Config) { c.EventQueue = 16; c.EventsEvery = 5 * time.Millisecond })

	stalled, err := net.Dial("tcp", strings.TrimPrefix(base, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer stalled.Close()
	stalled.(*net.TCPConn).SetReadBuffer(4096)
	fmt.Fprintf(stalled, "GET /v1/events HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\n\r\n", strings.TrimPrefix(base, "http://"), testToken)
	// Read up to the first event, so the client has surely joined; then never read again.
	br := bufio.NewReader(stalled)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "event: browser") {
			break
		}
	}

	reader := openEvents(t, base)
	file := &testserver.File{Content: testserver.Bytes(512 * 1024), BytesPerSecond: 512 * 1024}
	var urls []string
	for i := range 24 {
		urls = append(urls, e.srv.Handle(fmt.Sprintf("/f%d.bin", i), file))
	}
	start := time.Now()
	b := e.addBatch(map[string]any{"list": listOf(urls...), "settings": map[string]any{"maxActiveFiles": 8, "minPartSize": 65536}})
	e.wait("the batch finishes", func() bool { s, _ := e.sched.Batch(b.BatchID); return s.Finished })
	took := time.Since(start)
	// 24 files of 512 KiB, 8 at a time, each at 4 × 512 KiB/s: about 0.75 s of transfer.
	if took > 10*time.Second {
		t.Fatalf("the batch took %v with a stalled client", took)
	}

	done := map[string]bool{}
	next(t, reader, "every job done", func(ev event) bool {
		var j jobEv
		if ev.name == "job" && json.Unmarshal(ev.data, &j) == nil && j.State == store.StateDone {
			done[j.ID] = true
		}
		return len(done) == len(urls)
	})
	if d := e.api.hub.dropped(); d == 0 {
		t.Fatal("the stalled client lost no events; the test didn't fill its queue")
	} else {
		t.Logf("batch took %v; the stalled client lost %d progress events", took, d)
	}
}

func TestEventsNeedTheToken(t *testing.T) {
	e := newEnv(t, 1)
	expectError(t, e.do("GET", "/v1/events", nil, func(r *http.Request) { r.Header.Del("Authorization") }), 401, "unauthorized")
	expectError(t, e.do("POST", "/v1/events", nil), 405, "method_not_allowed")
}

// Closing the server ends the streams, so a shutdown doesn't wait for clients to hang up.
func TestCloseEndsStreams(t *testing.T) {
	e := newEnv(t, 1)
	base := e.listen(nil)
	events := openEvents(t, base)
	next(t, events, "the browser event", func(event) bool { return true })
	e.api.Close()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-events:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("the stream is still open after Close")
		}
	}
}

// A stream job's pieces reach clients: in its job events as they come, and in GET /jobs.
func TestStreamPiecesInEventsAndJobs(t *testing.T) {
	e := newEnvWith(t, 1, scheduler.Options{Download: quick.Download, ProgressEvery: 50 * time.Millisecond, Join: failingJoin{}})
	base := e.listen(func(c *Config) { c.EventsEvery = 50 * time.Millisecond })
	events := openEvents(t, base)
	st := e.srv.HLS("/s", testserver.Split(testserver.Bytes(80_000), 8), nil, testserver.File{BytesPerSecond: 40_000})
	resp := e.post(base, "/v1/batches", map[string]any{"list": listOf(st.URL), "settings": map[string]any{"connectionsPerFile": 2}})
	var b added
	json.NewDecoder(resp.Body).Decode(&b)
	resp.Body.Close()

	type piecesEv struct {
		State  store.JobState `json:"state"`
		Pieces *store.Pieces  `json:"pieces"`
	}
	midway := false
	next(t, events, "the job ends", func(ev event) bool {
		var j piecesEv
		if ev.name != "job" || json.Unmarshal(ev.data, &j) != nil {
			return false
		}
		midway = midway || j.Pieces != nil && j.Pieces.Total == 8 && j.Pieces.Done > 0 && j.Pieces.Done < 8
		return j.State == store.StateFailed // the join fails here: every piece is in, and stays
	})
	if !midway {
		t.Error("no job event showed the pieces part way")
	}
	w := e.do("GET", "/v1/jobs/"+b.JobIDs[0], nil)
	if got := decode[store.JobRecord](t, w); got.Pieces == nil || *got.Pieces != (store.Pieces{Done: 8, Total: 8}) || got.Stream == nil {
		t.Fatalf("GET /jobs: %s", w.Body.String())
	}
}

// failingJoin has ffmpeg, as far as the scheduler can tell, but every join fails: the pieces stay.
type failingJoin struct{}

func (failingJoin) Check() error { return nil }
func (failingJoin) Join(context.Context, stream.JoinRequest) (string, int64, error) {
	return "", 0, errors.New("join failed")
}
