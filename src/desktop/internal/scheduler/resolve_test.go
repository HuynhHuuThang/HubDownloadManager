// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/download"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// fakeTab answers resolves like the relay and the extension would. answer runs once per resolve;
// it may call needsYou and may block until ctx ends.
type fakeTab struct {
	mu          sync.Mutex
	connected   bool
	answer      func(ctx context.Context, url string, needsYou func()) (Resolved, error)
	opened      []string
	requests    []ResolveRequest
	openedAt    []time.Time
	inFlight    int
	maxInFlight int
}

func (f *fakeTab) Connected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected
}

func (f *fakeTab) Resolve(ctx context.Context, req ResolveRequest, needsYou func()) (Resolved, error) {
	url := req.URL
	f.mu.Lock()
	f.opened = append(f.opened, url)
	f.requests = append(f.requests, req)
	f.openedAt = append(f.openedAt, time.Now())
	f.inFlight++
	f.maxInFlight = max(f.maxInFlight, f.inFlight)
	answer := f.answer
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.inFlight--
		f.mu.Unlock()
	}()
	return answer(ctx, url, needsYou)
}

func (f *fakeTab) timesOpened() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.opened)
}

// waitOpened polls until n resolves have started: the fake tab isn't a scheduler change, so
// wait's change channel doesn't wake for it.
func (f *fakeTab) waitOpened(t *testing.T, n int) {
	t.Helper()
	poll(t, fmt.Sprintf("%d resolves start", n), func() bool { return f.timesOpened() >= n })
}

func poll(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !cond(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
	}
}

// resolverAnswering answers every resolve with one status.
func resolverAnswering(status string) func(context.Context, string, func()) (Resolved, error) {
	return func(context.Context, string, func()) (Resolved, error) { return Resolved{Status: status}, nil }
}

// finds answers every resolve with media.
func finds(m Media) func(context.Context, string, func()) (Resolved, error) {
	return func(context.Context, string, func()) (Resolved, error) {
		return Resolved{Status: ResolveFound, Media: m}, nil
	}
}

func (e *env) openResolver(c CookieSource, r Resolver) *Scheduler {
	e.t.Helper()
	opts := quick
	opts.Cookies, opts.Resolver = c, r
	s, err := New(e.store, opts)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(s.Close)
	return s
}

// site is a page with a player on it and the file it plays, which wants the page as Referer.
func (e *env) site() (page, media string, content []byte) {
	content = testserver.Bytes(200 << 10)
	page = e.srv.Handle("/watch/1", &testserver.File{Content: []byte("<!doctype html><video>"), ContentType: "text/html; charset=utf-8"})
	media = e.srv.Handle("/cdn/clip.mp4", &testserver.File{Content: content, ContentType: "video/mp4", RequireReferer: page})
	return page, media, content
}

func browserResolve(b *store.BatchSettings) { b.Resolve = "browser" }

// Spec contract 8: a page link in a resolve: browser batch downloads the file the browser found,
// with that request's Referer and User-Agent, and keeps the page. The job file holds no cookie.
func TestResolveDownloadsTheFoundFile(t *testing.T) {
	e := newEnv(t, 1)
	page, media, content := e.site()
	tab := &fakeTab{connected: true, answer: finds(Media{URL: media, ContentType: "video/mp4", Size: int64(len(content)),
		Headers: map[string]string{"referer": page, "User-Agent": "Chrome/1 test", "Cookie": "sid=never-saved"}})}
	l := list(page)
	l.Items[0].Headers = map[string]string{"Referer": "https://search.example/", "X-Keep": "1"}
	j := e.runOneJob(e.openResolver(nil, tab), l, browserResolve)
	if j.State != store.StateDone {
		t.Fatalf("job %s: %s", j.State, j.Error)
	}
	assertContent(t, j.Path, content)
	if tab.timesOpened() != 1 || tab.opened[0] != page {
		t.Fatalf("opened %q, want the page once", tab.opened)
	}
	it := j.Item
	if it.URL != media || it.Page != page || it.ContentType != "video/mp4" {
		t.Fatalf("item url %q page %q type %q", it.URL, it.Page, it.ContentType)
	}
	want := map[string]string{"Referer": page, "User-Agent": "Chrome/1 test", "X-Keep": "1"}
	if fmt.Sprint(it.Headers) != fmt.Sprint(want) {
		t.Fatalf("headers %v, want %v", it.Headers, want)
	}
	if !j.Resolved || j.Note != "" || j.Error != "" || j.HTTPStatus != 0 {
		t.Fatalf("record %+v", j)
	}
	noSecretOnDisk(t, e.store.Dir(), "sid=never-saved")
}

// T18d: the batch's posterClick reaches the browser with the page to open; without it, no click.
func TestResolvePassesPosterClick(t *testing.T) {
	e := newEnv(t, 1)
	page, media, _ := e.site()
	tab := &fakeTab{connected: true, answer: finds(Media{URL: media, Headers: map[string]string{"Referer": page}})}
	s := e.openResolver(nil, tab)
	e.runOneJob(s, list(page), browserResolve)
	e.runOneJob(s, list(page), func(b *store.BatchSettings) { b.Resolve, b.PosterClick = "browser", true })
	if len(tab.requests) != 2 || tab.requests[0] != (ResolveRequest{URL: page}) ||
		tab.requests[1] != (ResolveRequest{URL: page, PosterClick: true}) {
		t.Fatalf("requests %+v", tab.requests)
	}
}

// An item that has a page (a captured file link that expired) opens the page, not the file.
func TestResolveOpensTheItemsPage(t *testing.T) {
	e := newEnv(t, 1)
	page, media, _ := e.site()
	expired := e.srv.Handle("/cdn/expired.mp4", &testserver.File{Content: []byte("x"), RequireCookie: "never=sent"})
	tab := &fakeTab{connected: true, answer: finds(Media{URL: media, Headers: map[string]string{"Referer": page}})}
	l := list(expired)
	l.Items[0].Page = page
	j := e.runOneJob(e.openResolver(nil, tab), l, browserResolve)
	if j.State != store.StateDone || tab.opened[0] != page || j.Item.Page != page {
		t.Fatalf("job %s (%s), opened %q, page %q", j.State, j.Error, tab.opened, j.Item.Page)
	}
}

// Without the setting, a page link fails as before and the browser is never asked.
func TestResolveIsOptIn(t *testing.T) {
	e := newEnv(t, 1)
	page, _, _ := e.site()
	tab := &fakeTab{connected: true, answer: resolverAnswering(ResolveNone)}
	for _, mode := range []string{"off", ""} { // "" is a batch saved before T18b
		j := e.runOneJob(e.openResolver(nil, tab), list(page), func(b *store.BatchSettings) { b.Resolve = mode })
		if j.State != store.StateFailed || !strings.Contains(j.Error, "the link is a web page") {
			t.Fatalf("resolve %q: job %s: %s", mode, j.State, j.Error)
		}
	}
	if tab.timesOpened() != 0 {
		t.Fatalf("the browser was asked %d times", tab.timesOpened())
	}
}

func TestOnlySomeFailuresAreResolved(t *testing.T) {
	status := func(code int, challenge bool) error {
		return fmt.Errorf("probe h: %w", &download.StatusError{Code: code, Status: fmt.Sprint(code), Challenge: challenge})
	}
	for err, want := range map[error]bool{
		fmt.Errorf("probe h: %w", download.ErrWebPage): true,
		status(401, false): true, status(403, false): true, status(410, false): true,
		status(503, true): true, // the bot check
		fmt.Errorf("%w (%w)", ErrNeedsBrowser, status(403, false)): true,
		status(404, false): false, status(500, false): false, status(503, false): false, status(429, false): false,
		errors.New("connection reset"): false, errors.New("size mismatch"): false,
	} {
		if got := resolvable(err); got != want {
			t.Errorf("resolvable(%v) = %v, want %v", err, got, want)
		}
	}
}

// A 404 is never resolved, even with the setting.
func TestA404IsNotResolved(t *testing.T) {
	e := newEnv(t, 1)
	tab := &fakeTab{connected: true, answer: resolverAnswering(ResolveNone)}
	j := e.runOneJob(e.openResolver(nil, tab), list(e.srv.URL+"/nothing-here"), browserResolve)
	if j.State != store.StateFailed || j.HTTPStatus != 404 || tab.timesOpened() != 0 {
		t.Fatalf("job %s %d (%s), opened %d", j.State, j.HTTPStatus, j.Error, tab.timesOpened())
	}
}

// A 403 that the browser's cookies didn't fix, and a bot check, are resolved too.
func TestRefusalsAndBotChecksAreResolved(t *testing.T) {
	e := newEnv(t, 1)
	_, media, content := e.site()
	members := e.srv.Handle("/members/page", &testserver.File{Content: []byte("x"), RequireCookie: "sid=good"})
	check := e.srv.Handle("/checked/page", &testserver.File{Content: []byte("x"), Challenge: 503})
	tab := &fakeTab{connected: true, answer: finds(Media{URL: media, Headers: map[string]string{"Referer": e.srv.URL + "/watch/1"}})}
	s := e.openResolver(&fakeBrowser{connected: true, answers: []string{"sid=stale"}}, tab)
	for _, u := range []string{members, check} {
		j := e.runOneJob(s, list(u), browserResolve)
		if j.State != store.StateDone {
			t.Fatalf("%s: job %s: %s", u, j.State, j.Error)
		}
		assertContent(t, j.Path, content)
	}
	if tab.timesOpened() != 2 {
		t.Fatalf("opened %d tabs", tab.timesOpened())
	}
}

// Each final answer other than found fails the job with the spec's message.
func TestResolveAnswersThatFail(t *testing.T) {
	e := newEnv(t, 1)
	page, _, _ := e.site()
	for status, want := range map[string]string{
		ResolveNone:     "no media file found on the page",
		ResolvePlaylist: "this extension is too old to hand it over",
		ResolveStream:   "stream, not downloadable",
		ResolveClosed:   "the tab was closed",
		ResolveTimeout:  "resolve timed out",
		"exploded":      `an answer HubDownload doesn't know: "exploded"`,
	} {
		tab := &fakeTab{connected: true, answer: resolverAnswering(status)}
		j := e.runOneJob(e.openResolver(nil, tab), list(page), browserResolve)
		if j.State != store.StateFailed || !strings.Contains(j.Error, want) || tab.timesOpened() != 1 {
			t.Errorf("%s: job %s: %q (opened %d)", status, j.State, j.Error, tab.timesOpened())
		}
	}
}

// With no browser connected (or none at all), the job fails at once with "needs the browser". A
// browser that goes away mid-resolve gives the same message, with the reason.
func TestResolveNeedsTheBrowser(t *testing.T) {
	e := newEnv(t, 1)
	page, _, _ := e.site()
	for name, r := range map[string]Resolver{
		"none":         nil,
		"disconnected": &fakeTab{connected: false, answer: resolverAnswering(ResolveNone)},
		"went away": &fakeTab{connected: true, answer: func(context.Context, string, func()) (Resolved, error) {
			return Resolved{}, errors.New("no browser is connected")
		}},
	} {
		j := e.runOneJob(e.openResolver(nil, r), list(page), browserResolve)
		if j.State != store.StateFailed || !strings.HasPrefix(j.Error, "needs the browser: open Chrome with HubDownload installed") {
			t.Errorf("%s: job %s: %q", name, j.State, j.Error)
		}
	}
}

// "needs-you" sets the note (sent as a state change, never dropped) and the job keeps waiting;
// the final answer clears it.
func TestNeedsYou(t *testing.T) {
	e := newEnv(t, 1)
	page, media, content := e.site()
	release := make(chan struct{})
	tab := &fakeTab{connected: true, answer: func(ctx context.Context, _ string, needsYou func()) (Resolved, error) {
		needsYou()
		needsYou() // repeated: one note
		select {
		case <-release:
		case <-ctx.Done():
			return Resolved{}, ctx.Err()
		}
		return Resolved{Status: ResolveFound, Media: Media{URL: media, Headers: map[string]string{"Referer": page}}}, nil
	}}
	s := e.openResolver(nil, tab)
	var notes []string
	var mu sync.Mutex
	stop := s.Subscribe(func(ev Event) {
		if ev.Kind == JobChanged && ev.Job.Note != "" && ev.StateChanged {
			mu.Lock()
			notes = append(notes, ev.Job.Note)
			mu.Unlock()
		}
	})
	defer stop()
	b := e.add(s, list(page), e.settings(browserResolve))
	wait(t, s, "the job needs the user", func() bool { return jobOf(t, s, b.JobIDs[0]).Note != "" })
	j := jobOf(t, s, b.JobIDs[0])
	sum, _ := s.Batch(b.ID)
	if j.State != store.StateResolving || j.Note != NoteNeedsYou || sum.NeedsYou != 1 || sum.Finished {
		t.Fatalf("job %s note %q; summary needsYou %d finished %v", j.State, j.Note, sum.NeedsYou, sum.Finished)
	}
	close(release)
	finished(t, s, b.ID)
	j = jobOf(t, s, b.JobIDs[0])
	if j.State != store.StateDone || j.Note != "" {
		t.Fatalf("job %s note %q (%s)", j.State, j.Note, j.Error)
	}
	assertContent(t, j.Path, content)
	mu.Lock()
	defer mu.Unlock()
	if len(notes) != 1 || notes[0] != NoteNeedsYou {
		t.Fatalf("note events %q", notes)
	}
}

// At most one resolve at a time; the others wait in resolving, oldest first.
func TestOneResolveAtATime(t *testing.T) {
	e := newEnv(t, 3)
	_, media, _ := e.site()
	var pages []string
	for i := range 3 {
		pages = append(pages, e.srv.Handle(fmt.Sprintf("/watch/p%d", i), &testserver.File{Content: []byte("<p>"), ContentType: "text/html"}))
	}
	tab := &fakeTab{connected: true, answer: func(ctx context.Context, url string, _ func()) (Resolved, error) {
		time.Sleep(30 * time.Millisecond) // long enough for the others to pile up
		return Resolved{Status: ResolveFound, Media: Media{URL: media, Headers: map[string]string{"Referer": e.srv.URL + "/watch/1"}}}, nil
	}}
	s := e.openResolver(nil, tab)
	b := e.add(s, list(pages...), e.settings(browserResolve))
	sum := finished(t, s, b.ID)
	if sum.Counts[store.StateDone] != 3 {
		t.Fatalf("summary %+v", sum.Counts)
	}
	if tab.maxInFlight != 1 || tab.timesOpened() != 3 {
		t.Fatalf("at most %d resolves at once, %d in all", tab.maxInFlight, tab.timesOpened())
	}
	// The three probes run at once, so whichever fails first is resolved first, with nothing waiting yet.
	// The ones that piled up behind it wait their turn oldest first (T25: this test assumed p0's probe always
	// failed first, and once in a while it didn't).
	index := map[string]int{}
	for i, p := range pages {
		index[p] = i
	}
	seen := map[string]bool{}
	for _, u := range tab.opened {
		if _, ok := index[u]; !ok || seen[u] {
			t.Fatalf("opened %q, want each page once", tab.opened)
		}
		seen[u] = true
	}
	if rest := tab.opened[1:]; index[rest[0]] > index[rest[1]] {
		t.Fatalf("opened %q: the two that waited weren't taken oldest first", tab.opened)
	}
}

// Opening the tab is a request to the page's host for the limiter: with a 300 ms delay, it can't
// follow the page's own probe sooner.
func TestOpeningTheTabIsPaced(t *testing.T) {
	e := newEnv(t, 1)
	page, media, _ := e.site()
	tab := &fakeTab{connected: true, answer: finds(Media{URL: media, Headers: map[string]string{"Referer": page}})}
	j := e.runOneJob(e.openResolver(nil, tab), list(page), func(b *store.BatchSettings) {
		b.Resolve, b.DelayMs = "browser", store.DelayRange{Min: 300, Max: 300}
	})
	if j.State != store.StateDone {
		t.Fatalf("job %s: %s", j.State, j.Error)
	}
	probe := e.srv.Requests("/watch/1")[0].At
	if gap := tab.openedAt[0].Sub(probe); gap < 280*time.Millisecond {
		t.Fatalf("the tab opened %v after the page's probe; want at least 300 ms", gap)
	}
	if first := e.srv.Requests("/cdn/clip.mp4")[0].At; first.Sub(tab.openedAt[0]) < 280*time.Millisecond {
		t.Fatalf("the media's probe came %v after the tab", first.Sub(tab.openedAt[0]))
	}
}

// Once per attempt: when the found address fails the same way, the job fails; retry may resolve again.
func TestResolveOncePerAttempt(t *testing.T) {
	e := newEnv(t, 1)
	page, _, _ := e.site()
	other := e.srv.Handle("/watch/2", &testserver.File{Content: []byte("<p>"), ContentType: "text/html"})
	tab := &fakeTab{connected: true, answer: finds(Media{URL: other})} // another web page
	s := e.openResolver(nil, tab)
	b := e.add(s, list(page), e.settings(browserResolve))
	finished(t, s, b.ID)
	j := jobOf(t, s, b.JobIDs[0])
	if j.State != store.StateFailed || !strings.Contains(j.Error, "the link is a web page") || tab.timesOpened() != 1 {
		t.Fatalf("job %s (%s), opened %d", j.State, j.Error, tab.timesOpened())
	}
	if err := s.Retry(j.ID); err != nil {
		t.Fatal(err)
	}
	finished(t, s, b.ID)
	if tab.timesOpened() != 2 || tab.opened[1] != page {
		t.Fatalf("after retry: opened %q, want the page again", tab.opened)
	}
}

// blocking answers nothing until the resolve's context ends, and counts how often that happened.
type blocking struct {
	mu      sync.Mutex
	stopped int
}

func (b *blocking) answer(ctx context.Context, _ string, _ func()) (Resolved, error) {
	<-ctx.Done()
	b.mu.Lock()
	b.stopped++
	b.mu.Unlock()
	return Resolved{}, ctx.Err()
}

func (b *blocking) waitStopped(t *testing.T, n int) {
	t.Helper()
	poll(t, fmt.Sprintf("%d resolves stop", n), func() bool { return b.count() >= n })
}

func (b *blocking) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stopped
}

// Pause, cancel and forget stop a resolve; the job keeps the state they gave it.
func TestActionsStopAResolve(t *testing.T) {
	e := newEnv(t, 1)
	page, _, _ := e.site()
	stuck := &blocking{}
	tab := &fakeTab{connected: true, answer: stuck.answer}
	s := e.openResolver(nil, tab)
	for i, act := range []struct {
		name string
		do   func(id string) error
		want store.JobState
	}{
		{"pause", s.Pause, store.StatePaused},
		{"cancel", s.Cancel, store.StateCanceled},
		{"forget", s.Forget, ""},
	} {
		b := e.add(s, list(page), e.settings(browserResolve))
		id := b.JobIDs[0]
		tab.waitOpened(t, i+1)
		if err := s.Resume(id); err != nil { // resuming a resolving job is a no-op
			t.Fatal(err)
		}
		if err := act.do(id); err != nil {
			t.Fatalf("%s: %v", act.name, err)
		}
		stuck.waitStopped(t, i+1)
		time.Sleep(20 * time.Millisecond) // resolveDone must not undo the action
		j, err := s.Job(id)
		switch {
		case act.want == "" && !errors.Is(err, store.ErrNotFound):
			t.Fatalf("forget: the job is still there: %v", err)
		case act.want != "" && (j.State != act.want || j.Note != ""):
			t.Fatalf("%s: job %s note %q", act.name, j.State, j.Note)
		}
	}
	if tab.maxInFlight != 1 {
		t.Fatalf("%d resolves at once", tab.maxInFlight)
	}
}

// A paused resolve resolves again after resume, since the page still isn't a file.
func TestResumeAfterPauseResolvesAgain(t *testing.T) {
	e := newEnv(t, 1)
	page, media, _ := e.site()
	stuck := &blocking{}
	tab := &fakeTab{connected: true, answer: stuck.answer}
	s := e.openResolver(nil, tab)
	b := e.add(s, list(page), e.settings(browserResolve))
	id := b.JobIDs[0]
	tab.waitOpened(t, 1)
	s.Pause(id)
	wait(t, s, "the job pauses", func() bool { return jobOf(t, s, id).State == store.StatePaused })
	tab.mu.Lock()
	tab.answer = finds(Media{URL: media, Headers: map[string]string{"Referer": page}})
	tab.mu.Unlock()
	s.Resume(id)
	finished(t, s, b.ID)
	if j := jobOf(t, s, id); j.State != store.StateDone || tab.timesOpened() != 2 {
		t.Fatalf("job %s (%s), opened %d", j.State, j.Error, tab.timesOpened())
	}
}

// Stopping the engine mid-resolve leaves the job resolving; the next start asks the browser
// again, with the old note gone.
func TestRestartWhileResolving(t *testing.T) {
	e := newEnv(t, 1)
	page, media, _ := e.site()
	stuck := &blocking{}
	tab := &fakeTab{connected: true, answer: func(ctx context.Context, url string, needsYou func()) (Resolved, error) {
		needsYou()
		return stuck.answer(ctx, url, needsYou)
	}}
	s := e.openResolver(nil, tab)
	b := e.add(s, list(page), e.settings(browserResolve))
	id := b.JobIDs[0]
	wait(t, s, "the job needs the user", func() bool { return jobOf(t, s, id).Note != "" })
	s.Close()
	saved := mustJobs(t, e.store)
	if saved[0].State != store.StateResolving {
		t.Fatalf("saved as %s", saved[0].State)
	}

	tab2 := &fakeTab{connected: true, answer: finds(Media{URL: media, Headers: map[string]string{"Referer": page}})}
	s2 := e.openResolver(nil, tab2)
	if j := jobOf(t, s2, id); j.Note != "" && j.State == store.StateResolving {
		t.Fatalf("the note survived the restart: %q", j.Note)
	}
	finished(t, s2, b.ID)
	if j := jobOf(t, s2, id); j.State != store.StateDone || tab2.timesOpened() != 1 {
		t.Fatalf("job %s (%s), opened %d", j.State, j.Error, tab2.timesOpened())
	}
}

// What the browser sends is checked: only http(s) addresses, no header injection.
func TestUnusableAnswersFail(t *testing.T) {
	e := newEnv(t, 1)
	page, media, _ := e.site()
	for m, want := range map[*Media]string{
		{URL: "ftp://a.example/v.mp4"}:    "isn't an http or https address",
		{URL: "blob:https://a.example/1"}: "isn't an http or https address",
		{URL: "not a url\x7f"}:            "isn't an http or https address",
		{URL: media, Headers: map[string]string{"Referer": page + "\r\nX-Evil: 1"}}: "Referer header with control characters",
	} {
		tab := &fakeTab{connected: true, answer: finds(*m)}
		j := e.runOneJob(e.openResolver(nil, tab), list(page), browserResolve)
		if j.State != store.StateFailed || !strings.Contains(j.Error, want) {
			t.Errorf("%q: job %s: %q", m.URL, j.State, j.Error)
		}
	}
}

// The item's list fields survive a resolve: its file name and folder still apply.
func TestResolveKeepsTheItemsName(t *testing.T) {
	e := newEnv(t, 1)
	page, media, content := e.site()
	tab := &fakeTab{connected: true, answer: finds(Media{URL: media, Headers: map[string]string{"Referer": page}})}
	l := &listformat.List{Format: listformat.Format, Version: listformat.Version,
		Items: []listformat.Item{{URL: page, FileName: "lecture-1.mp4", Folder: "course"}}}
	j := e.runOneJob(e.openResolver(nil, tab), l, browserResolve)
	if j.State != store.StateDone || !strings.HasSuffix(j.Path, `course\lecture-1.mp4`) && !strings.HasSuffix(j.Path, "course/lecture-1.mp4") {
		t.Fatalf("job %s at %q (%s)", j.State, j.Path, j.Error)
	}
	assertContent(t, j.Path, content)
}

// A media request with no Referer gets none: the page's own Referer doesn't describe it.
func TestPageHeadersDontFollowTheMedia(t *testing.T) {
	e := newEnv(t, 1)
	page, _, _ := e.site()
	content := testserver.Bytes(32 << 10)
	open := e.srv.Handle("/cdn/open.mp4", &testserver.File{Content: content, ContentType: "video/mp4"})
	tab := &fakeTab{connected: true, answer: finds(Media{URL: open, Headers: map[string]string{"User-Agent": "Chrome/1"}})}
	l := list(page)
	l.Items[0].Headers = map[string]string{"Referer": "https://search.example/", "User-Agent": "Old/1"}
	j := e.runOneJob(e.openResolver(nil, tab), l, browserResolve)
	if j.State != store.StateDone || fmt.Sprint(j.Item.Headers) != "map[User-Agent:Chrome/1]" {
		t.Fatalf("job %s (%s), headers %v", j.State, j.Error, j.Item.Headers)
	}
	if r := e.srv.Requests("/cdn/open.mp4"); len(r) == 0 || r[0].Referer != "" {
		t.Fatalf("the media request carried Referer %q", r[0].Referer)
	}
}

// Progress on the old address belongs to a different file: taking the media drops it, .part included.
func TestTakingTheMediaDropsOldProgress(t *testing.T) {
	e := newEnv(t, 1)
	_, media, _ := e.site()
	s := e.openResolver(nil, nil)
	b := e.add(s, list(e.srv.URL+"/gone"), e.settings(nil)) // a 404: fails, nothing resolved
	finished(t, s, b.ID)
	old := filepath.Join(e.folder, "old.mp4")
	if err := os.WriteFile(old+".part", []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	j := s.jobs[b.JobIDs[0]]
	j.rec.Path, j.rec.Size, j.rec.Received, j.rec.Validator = old, 100, 4, `"etag"`
	j.rec.Segments = []store.Segment{{Start: 4, Written: 4, End: 99}}
	err := s.useMedia(j, Media{URL: media})
	rec := j.rec
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if rec.Path != "" || rec.Size != -1 || rec.Received != 0 || rec.Validator != "" || rec.Segments != nil {
		t.Fatalf("progress kept: %+v", rec)
	}
	if _, err := os.Stat(old + ".part"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the old .part is still there: %v", err)
	}
}

// A note is only for a job that waits: a resolve that fails after "needs-you" clears it.
func TestFailureClearsTheNote(t *testing.T) {
	e := newEnv(t, 1)
	page, _, _ := e.site()
	tab := &fakeTab{connected: true, answer: func(_ context.Context, _ string, needsYou func()) (Resolved, error) {
		needsYou()
		time.Sleep(20 * time.Millisecond)
		return Resolved{Status: ResolveClosed}, nil
	}}
	j := e.runOneJob(e.openResolver(nil, tab), list(page), browserResolve)
	if j.State != store.StateFailed || j.Error != "the tab was closed" || j.Note != "" {
		t.Fatalf("job %s %q note %q", j.State, j.Error, j.Note)
	}
}
