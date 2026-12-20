// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// A resolve's round trip: the poll hands it out as kind "resolve", "needs-you" answers reach the
// waiting job before the final one, and the media is read even with fields the engine doesn't know.
func TestResolveRoundTrip(t *testing.T) {
	b := quickBridge()
	polled := make(chan []bridgeRequest, 1)
	go func() { polled <- b.poll(context.Background()) }()
	waitFor(t, "connected", b.Connected)

	var notes atomic.Int32
	type result struct {
		res scheduler.Resolved
		err error
	}
	got := make(chan result, 1)
	go func() {
		res, err := b.Resolve(context.Background(), scheduler.ResolveRequest{URL: "https://site.example/watch/1"}, func() { notes.Add(1) })
		got <- result{res, err}
	}()
	reqs := <-polled
	if len(reqs) != 1 || reqs[0].Kind != "resolve" || reqs[0].URL != "https://site.example/watch/1" || !strings.HasPrefix(reqs[0].ID, "r") {
		t.Fatalf("poll gave %+v", reqs)
	}
	id := reqs[0].ID
	b.answer([]bridgeReply{{ID: id, Status: "needs-you"}})
	waitFor(t, "the note", func() bool { return notes.Load() == 1 })
	b.answer([]bridgeReply{{ID: id, Status: "needs-you"}}) // still waiting for the final answer
	waitFor(t, "the second note", func() bool { return notes.Load() == 2 })
	b.answer([]bridgeReply{{ID: id, Status: "found", Media: json.RawMessage(
		`{"url":"https://cdn.example/v.mp4?sig=1","contentType":"video/mp4","size":1234,"headers":{"Referer":"https://site.example/watch/1"},"frameId":3}`)}})
	r := <-got
	m := r.res.Media
	if r.err != nil || r.res.Status != "found" || m.URL != "https://cdn.example/v.mp4?sig=1" || m.Size != 1234 ||
		m.ContentType != "video/mp4" || m.Headers["Referer"] != "https://site.example/watch/1" {
		t.Fatalf("Resolve = %+v, %v", r.res, r.err)
	}
	b.answer([]bridgeReply{{ID: id, Status: "found"}}) // answered already: ignored
	if left := pendingCount(b); left != 0 {
		t.Fatalf("%d requests left behind", left)
	}
}

func pendingCount(b *Bridge) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.queue) + len(b.pending)
}

// keepAnswering is a relay that polls until ctx ends and answers each resolve with answer(id).
func keepAnswering(ctx context.Context, b *Bridge, answer func(id string) bridgeReply) {
	for ctx.Err() == nil {
		for _, r := range b.poll(ctx) {
			if r.Kind == "resolve" {
				b.answer([]bridgeReply{answer(r.ID)})
			}
		}
	}
}

func TestResolveFinalAnswers(t *testing.T) {
	for name, tc := range map[string]struct {
		reply  bridgeReply
		status string
		err    string
	}{
		"none":            {bridgeReply{Status: "none"}, "none", ""},
		"playlist":        {bridgeReply{Status: "playlist"}, "playlist", ""},
		"closed":          {bridgeReply{Status: "closed"}, "closed", ""},
		"unknown":         {bridgeReply{Status: "odd"}, "odd", ""}, // the scheduler says it doesn't know it
		"found, no media": {bridgeReply{Status: "found"}, "", "didn't say where"},
		"found, bad JSON": {bridgeReply{Status: "found", Media: json.RawMessage(`"x"`)}, "", "didn't say where"},
		"found, no url":   {bridgeReply{Status: "found", Media: json.RawMessage(`{"size":1}`)}, "", "didn't say where"},
	} {
		b := quickBridge()
		ctx, stop := context.WithCancel(context.Background())
		go keepAnswering(ctx, b, func(id string) bridgeReply { r := tc.reply; r.ID = id; return r })
		waitFor(t, "connected", b.Connected)
		res, err := b.Resolve(context.Background(), scheduler.ResolveRequest{URL: "https://x/"}, func() {})
		stop()
		if res.Status != tc.status || (tc.err == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%s: %+v, %v", name, res, err)
		}
	}
}

// No browser: at once. One that never answers: "timeout" after ResolveWait. A canceled job (paused)
// stops waiting. A relay that goes away fails the resolve with ErrNoBrowser.
func TestResolveWithoutAnAnswer(t *testing.T) {
	b := quickBridge()
	if _, err := b.Resolve(context.Background(), scheduler.ResolveRequest{URL: "https://x/"}, func() {}); !errors.Is(err, ErrNoBrowser) {
		t.Fatalf("no browser: %v", err)
	}

	b.ResolveWait = 60 * time.Millisecond
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		for ctx.Err() == nil {
			b.poll(ctx) // takes requests, never answers
		}
	}()
	waitFor(t, "connected", b.Connected)
	if res, err := b.Resolve(context.Background(), scheduler.ResolveRequest{URL: "https://x/"}, func() {}); err != nil || res.Status != "timeout" {
		t.Fatalf("silence: %+v, %v", res, err)
	}
	jobCtx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	b.ResolveWait = time.Minute
	if _, err := b.Resolve(jobCtx, scheduler.ResolveRequest{URL: "https://x/"}, func() {}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
	waitFor(t, "the cancels to be polled", func() bool { return pendingCount(b) == 0 })

	stop() // the relay goes away; the grace period passes
	start := time.Now()
	if _, err := b.Resolve(context.Background(), scheduler.ResolveRequest{URL: "https://x/"}, func() {}); !errors.Is(err, ErrNoBrowser) || time.Since(start) > 2*time.Second {
		t.Fatalf("relay gone: %v after %v", err, time.Since(start))
	}
}

// T18d: a resolve that may click a poster says so in the poll; others (and cookies) don't.
func TestPosterClickInThePoll(t *testing.T) {
	b := quickBridge()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	polls := make(chan []bridgeRequest, 4)
	go func() {
		for ctx.Err() == nil {
			if reqs := b.poll(ctx); len(reqs) > 0 {
				polls <- reqs
			}
		}
	}()
	waitFor(t, "connected", b.Connected)
	for _, click := range []bool{true, false} {
		go b.Resolve(ctx, scheduler.ResolveRequest{URL: "https://site.example/p", PosterClick: click}, func() {})
		reqs := <-polls
		raw, _ := json.Marshal(reqs[0])
		want := `{"id":"` + reqs[0].ID + `","kind":"resolve","url":"https://site.example/p"` + map[bool]string{true: `,"click":true}`, false: `}`}[click]
		if string(raw) != want {
			t.Fatalf("click %v: %s, want %s", click, raw, want)
		}
	}
}

// T18c: a resolve the relay already has and the engine stops waiting for (the job was paused) is
// canceled in the next poll, with the same id and no url, so the browser closes its tab. A cancel
// expects no answer; a late answer to the resolve is ignored. One the relay never saw just goes.
func TestCancelReachesTheRelay(t *testing.T) {
	b := quickBridge()
	polled := make(chan []bridgeRequest, 1)
	go func() { polled <- b.poll(context.Background()) }()
	waitFor(t, "connected", b.Connected)

	jobCtx, pause := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := b.Resolve(jobCtx, scheduler.ResolveRequest{URL: "https://site.example/watch"}, func() {})
		done <- err
	}()
	reqs := <-polled
	if len(reqs) != 1 || reqs[0].Kind != "resolve" {
		t.Fatalf("poll gave %+v", reqs)
	}
	id := reqs[0].ID
	pause()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("paused: %v", err)
	}
	reqs = b.poll(context.Background())
	if len(reqs) != 1 || reqs[0] != (bridgeRequest{ID: id, Kind: "cancel"}) {
		t.Fatalf("poll after the pause gave %+v", reqs)
	}
	if raw, _ := json.Marshal(reqs[0]); string(raw) != `{"id":"`+id+`","kind":"cancel"}` {
		t.Fatalf("a cancel on the wire: %s", raw)
	}
	b.answer([]bridgeReply{{ID: id, Status: "closed"}}) // the tab's answer, late: nobody waits
	if left := pendingCount(b); left != 0 {
		t.Fatalf("%d requests left behind", left)
	}

	// The engine's own wait running out cancels too: the extension may still have the tab open.
	b.ResolveWait = 30 * time.Millisecond
	go func() { polled <- b.poll(context.Background()) }()
	got := make(chan scheduler.Resolved, 1)
	go func() {
		res, _ := b.Resolve(context.Background(), scheduler.ResolveRequest{URL: "https://site.example/slow"}, func() {})
		got <- res
	}()
	reqs = <-polled
	if res := <-got; res.Status != "timeout" || len(reqs) != 1 {
		t.Fatalf("silence: %+v after %+v", res, reqs)
	}
	if again := b.poll(context.Background()); len(again) != 1 || again[0] != (bridgeRequest{ID: reqs[0].ID, Kind: "cancel"}) {
		t.Fatalf("poll after the timeout gave %+v", again)
	}

	// Canceled before any relay took it (still in the grace period after the last poll): nothing to tell.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		b.Resolve(ctx, scheduler.ResolveRequest{URL: "https://site.example/other"}, func() {})
		done <- nil
	}()
	waitFor(t, "queued", func() bool { return pendingCount(b) == 1 })
	cancel()
	<-done
	if left := pendingCount(b); left != 0 {
		t.Fatalf("an unseen resolve left %d requests", left)
	}
}

// A cancel waiting in the queue when the relay goes away doesn't stop the others failing.
func TestCancelWhenTheRelayGoes(t *testing.T) {
	b := quickBridge()
	polled := make(chan []bridgeRequest, 1)
	go func() { polled <- b.poll(context.Background()) }()
	waitFor(t, "connected", b.Connected)
	jobCtx, pause := context.WithCancel(context.Background())
	done := make(chan error, 2)
	go func() {
		_, err := b.Resolve(jobCtx, scheduler.ResolveRequest{URL: "https://x/1"}, func() {})
		done <- err
	}()
	<-polled
	pause()
	<-done // a cancel is queued now; no relay polls again
	go func() {
		_, err := b.Resolve(context.Background(), scheduler.ResolveRequest{URL: "https://x/2"}, func() {})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrNoBrowser) {
			t.Fatalf("relay gone: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the resolve waited for a relay that had gone")
	}
}

// Cookie and resolve requests can't answer each other: a cookie answer to a resolve has no status.
func TestKindsStayApart(t *testing.T) {
	b := quickBridge()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() {
		for ctx.Err() == nil {
			for _, r := range b.poll(ctx) {
				b.answer([]bridgeReply{{ID: r.ID, Cookie: "sid=1"}}) // a cookie answer, whatever was asked
			}
		}
	}()
	waitFor(t, "connected", b.Connected)
	if c, err := b.Cookies(context.Background(), "https://x/"); c != "sid=1" || err != nil {
		t.Fatalf("Cookies = %q, %v", c, err)
	}
	if res, err := b.Resolve(context.Background(), scheduler.ResolveRequest{URL: "https://x/"}, func() {}); err != nil || res.Status != "" || res.Media.URL != "" {
		t.Fatalf("Resolve took a cookie answer: %+v, %v", res, err)
	}
}

// Through the API, end to end: a resolve: browser batch with a page link, a relay that polls and
// answers over HTTP, the file the browser found downloaded, and the report row with both addresses.
func TestResolveThroughTheAPI(t *testing.T) {
	bridge := quickBridge()
	opts := quick
	opts.Cookies, opts.Resolver = bridge, bridge
	e := newEnvWith(t, 1, opts)
	events := openEvents(t, e.listen(func(c *Config) { c.Bridge = bridge }))

	content := testserver.Bytes(64 << 10)
	page := e.srv.Handle("/watch/1", &testserver.File{Content: []byte("<!doctype html>"), ContentType: "text/html"})
	media := e.srv.Handle("/cdn/v.mp4", &testserver.File{Content: content, ContentType: "video/mp4", RequireReferer: page})

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var asked, clicks atomic.Int32
	go func() { // the relay, over HTTP
		for ctx.Err() == nil {
			w := e.do("POST", "/v1/bridge/poll", map[string]any{})
			for _, r := range decode[map[string][]bridgeRequest](t, w)["requests"] {
				var reply map[string]any
				switch r.Kind {
				case "cookies":
					reply = map[string]any{"id": r.ID, "cookie": ""}
				case "resolve":
					asked.Add(1)
					if r.Click {
						clicks.Add(1)
					}
					e.do("POST", "/v1/bridge/reply", map[string]any{"replies": []any{map[string]any{"id": r.ID, "status": "needs-you"}}})
					reply = map[string]any{"id": r.ID, "status": "found", "media": map[string]any{
						"url": media, "contentType": "video/mp4", "size": len(content),
						"headers": map[string]string{"Referer": page, "User-Agent": "Chrome/1", "Cookie": "sid=not-kept"}}}
				}
				e.do("POST", "/v1/bridge/reply", map[string]any{"replies": []any{reply}})
			}
		}
	}()
	waitFor(t, "connected", bridge.Connected)

	w := e.do("POST", "/v1/batches", map[string]any{
		"list":     map[string]any{"items": []map[string]string{{"url": page}}},
		"settings": map[string]any{"resolve": "browser", "posterClick": true, "folder": e.folder},
	})
	expectStatus(t, w, 201)
	added := decode[struct {
		BatchID string   `json:"batchId"`
		JobIDs  []string `json:"jobIds"`
	}](t, w)
	e.wait("the batch finishes", func() bool {
		sum, err := e.sched.Batch(added.BatchID)
		return err == nil && sum.Finished
	})
	j := decode[store.JobRecord](t, e.do("GET", "/v1/jobs/"+added.JobIDs[0], nil))
	if clicks.Load() != 1 {
		t.Fatal("the batch's posterClick didn't reach the poll")
	}
	if j.State != store.StateDone || j.Item.URL != media || j.Item.Page != page || asked.Load() != 1 {
		t.Fatalf("job %s (%s): url %q page %q, resolves %d", j.State, j.Error, j.Item.URL, j.Item.Page, asked.Load())
	}
	rep := decode[struct {
		Rows []reportRow `json:"rows"`
	}](t, e.do("GET", "/v1/batches/"+added.BatchID+"/report", nil))
	if len(rep.Rows) != 1 || rep.Rows[0].URL != media || rep.Rows[0].Page != page || rep.Rows[0].State != store.StateDone {
		t.Fatalf("report %+v", rep.Rows)
	}
	expectStatus(t, e.do("GET", "/v1/jobs?state=resolving", nil), 200)
	next(t, events, "the job event with the note", func(ev event) bool {
		return ev.name == "job" && strings.Contains(string(ev.data), `"state":"resolving"`) &&
			strings.Contains(string(ev.data), `"note":"needs you: finish the check or sign in in the Chrome tab, then play the video"`)
	})
	w = e.do("GET", "/v1/batches/"+added.BatchID+"/report?format=csv", nil)
	rows, err := csv.NewReader(bytes.NewReader(w.Body.Bytes()[3:])).ReadAll()
	if err != nil || len(rows) != 2 || rows[0][2] != "page" || rows[1][1] != media || rows[1][2] != page {
		t.Fatalf("CSV %q, %v", rows, err)
	}
	noValueOnDisk(t, e.store.Dir(), "sid=not-kept")
}

// noValueOnDisk fails if any file under dir holds one of values.
func noValueOnDisk(t *testing.T, dir string, values ...string) {
	t.Helper()
	filepath.Walk(dir, func(path string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return nil
		}
		data, _ := os.ReadFile(path)
		for _, v := range values {
			if bytes.Contains(data, []byte(v)) {
				t.Errorf("%s holds %q", path, v)
			}
		}
		return nil
	})
}

// The engine as Run starts it asks the bridge to resolve: a relay polling over real HTTP gets the
// request, and its answer decides the job.
func TestRunWiresTheResolver(t *testing.T) {
	srv := testserver.New()
	t.Cleanup(srv.Close)
	page := srv.Handle("/watch/1", &testserver.File{Content: []byte("<p>"), ContentType: "text/html"})
	info := startRun(t, t.TempDir(), 0).listening(t)
	call := func(method, path string, body any) *http.Response {
		data, _ := json.Marshal(body)
		req, _ := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", info.Port, path), bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+info.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() { // the relay: no cookies, and every resolve "closed"
		for ctx.Err() == nil {
			resp := call("POST", "/v1/bridge/poll", map[string]any{})
			var polled struct{ Requests []bridgeRequest }
			json.NewDecoder(resp.Body).Decode(&polled)
			resp.Body.Close()
			for _, r := range polled.Requests {
				reply := map[string]any{"id": r.ID, "cookie": ""}
				if r.Kind == "resolve" {
					reply = map[string]any{"id": r.ID, "status": "closed"}
				}
				call("POST", "/v1/bridge/reply", map[string]any{"replies": []any{reply}}).Body.Close()
			}
		}
	}()
	resp := call("POST", "/v1/batches", map[string]any{
		"list":     map[string]any{"items": []map[string]string{{"url": page}}},
		"settings": map[string]any{"resolve": "browser", "folder": t.TempDir()},
	})
	var added struct{ JobIDs []string }
	json.NewDecoder(resp.Body).Decode(&added)
	resp.Body.Close()
	if len(added.JobIDs) != 1 {
		t.Fatalf("POST /batches: %d", resp.StatusCode)
	}
	var j store.JobRecord
	waitFor(t, "the job fails", func() bool {
		resp := call("GET", "/v1/jobs/"+added.JobIDs[0], nil)
		defer resp.Body.Close()
		json.NewDecoder(resp.Body).Decode(&j)
		return j.State == store.StateFailed
	})
	if j.Error != "the tab was closed" {
		t.Fatalf("the job failed with %q, want the relay's answer", j.Error)
	}
}
