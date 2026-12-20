// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// fakeBrowser answers cookie requests like the relay would: answers in order, the last repeating.
type fakeBrowser struct {
	mu        sync.Mutex
	connected bool
	answers   []string
	err       error
	asked     []string // the URLs asked about
}

func (f *fakeBrowser) Connected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected
}

func (f *fakeBrowser) Cookies(ctx context.Context, url string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, url)
	if f.err != nil {
		return "", f.err
	}
	answer := f.answers[0]
	if len(f.answers) > 1 {
		f.answers = f.answers[1:]
	}
	return answer, nil
}

func (f *fakeBrowser) timesAsked() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.asked)
}

func (e *env) openBrowser(c CookieSource) *Scheduler {
	e.t.Helper()
	opts := quick
	opts.Cookies = c
	s, err := New(e.store, opts)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(s.Close)
	return s
}

// members is a file that needs the cookie sid=good, like the POC's demo site.
func (e *env) members() (url string, content []byte) {
	content = testserver.Bytes(300 << 10)
	return e.srv.Handle("/members/v.mp4", &testserver.File{Content: content, RequireCookie: "sid=good"}), content
}

// runOneJob runs one job of a one-item list to its end and returns its record.
func (e *env) runOneJob(s *Scheduler, l *listformat.List, change func(*store.BatchSettings)) store.JobRecord {
	e.t.Helper()
	b := e.add(s, l, e.settings(change))
	finished(e.t, s, b.ID)
	j, err := s.Job(b.JobIDs[0])
	if err != nil {
		e.t.Fatal(err)
	}
	return j
}

func cookiesSent(srv *testserver.Server) []string {
	var out []string
	for _, r := range srv.Requests("/members/v.mp4") {
		out = append(out, r.Cookie)
	}
	return out
}

// Spec contract 2, step 2: with a browser connected, its live cookies go with the download.
func TestLiveCookies(t *testing.T) {
	e := newEnv(t, 1)
	url, content := e.members()
	browser := &fakeBrowser{connected: true, answers: []string{"sid=good; theme=dark"}}
	s := e.openBrowser(browser)
	j := e.runOneJob(s, list(url), nil)
	if j.State != store.StateDone {
		t.Fatalf("job %s: %s", j.State, j.Error)
	}
	if got, _ := os.ReadFile(j.Path); !bytes.Equal(got, content) {
		t.Fatal("wrong bytes")
	}
	if browser.timesAsked() != 1 || browser.asked[0] != url {
		t.Fatalf("asked %q, want once for %s", browser.asked, url)
	}
	for _, c := range cookiesSent(e.srv) {
		if c != "sid=good; theme=dark" {
			t.Fatalf("a request carried Cookie %q", c)
		}
	}
	noSecretOnDisk(t, e.store.Dir(), "sid=good")
}

// A 401 or 403 with live cookies: ask the browser again and try once more, resuming.
func TestFreshCookiesAfter403(t *testing.T) {
	e := newEnv(t, 1)
	url, _ := e.members()
	browser := &fakeBrowser{connected: true, answers: []string{"sid=stale", "sid=good"}}
	j := e.runOneJob(e.openBrowser(browser), list(url), nil)
	if j.State != store.StateDone || browser.timesAsked() != 2 {
		t.Fatalf("job %s (%s), asked %d times; want done after asking twice", j.State, j.Error, browser.timesAsked())
	}
	sent := cookiesSent(e.srv)
	if sent[0] != "sid=stale" || e.srv.Requests("/members/v.mp4")[0].Status != 403 || sent[1] != "sid=good" {
		t.Fatalf("requests carried %q", sent)
	}
	if j.Requests != len(sent) {
		t.Fatalf("the job counts %d requests, the server saw %d", j.Requests, len(sent))
	}
}

// Asking again gives the same cookies: sending them again would get the same 403, so it doesn't.
func TestSameCookiesAreNotTriedTwice(t *testing.T) {
	e := newEnv(t, 1)
	url, _ := e.members()
	browser := &fakeBrowser{connected: true, answers: []string{"sid=stale"}}
	j := e.runOneJob(e.openBrowser(browser), list(url), nil)
	if j.State != store.StateFailed || j.HTTPStatus != 403 || !plain403(j.Error) || j.OpenSite != "" {
		t.Fatalf("job %s %d %q", j.State, j.HTTPStatus, j.Error)
	}
	if n := len(e.srv.Requests("/members/v.mp4")); browser.timesAsked() != 2 || n != 1 {
		t.Fatalf("asked %d times, %d requests; want 2 and 1", browser.timesAsked(), n)
	}
}

// Chrome is connected but has no cookie for the site (a session cookie dies with Chrome, so the user
// hasn't been there since it started): the 403 says so, keeps its status for the report, isn't sent
// twice, and the job names the page to open in Chrome: the page the link was found on. A retry clears
// it. A cookie Chrome has but the server refuses gets neither.
func TestNoCookieInChrome(t *testing.T) {
	e := newEnv(t, 1)
	url, _ := e.members()
	browser := &fakeBrowser{connected: true, answers: []string{""}}
	s := e.openBrowser(browser)
	l := list(url)
	l.Items[0].Page = "https://members.example/watch?v=1"
	j := e.runOneJob(s, l, nil)
	want := "server answered 403 Forbidden: " + ErrNoCookie.Error()
	if j.State != store.StateFailed || j.HTTPStatus != 403 || !strings.HasSuffix(j.Error, want) || strings.Contains(j.Error, "needs browser") {
		t.Fatalf("job %s %d %q, want it to end %q", j.State, j.HTTPStatus, j.Error, want)
	}
	if j.OpenSite != "https://members.example/watch?v=1" {
		t.Fatalf("open site %q, want the item's page", j.OpenSite)
	}
	if n := len(e.srv.Requests("/members/v.mp4")); n != 1 {
		t.Fatalf("%d requests, want 1", n)
	}
	if err := s.Retry(j.ID); err != nil {
		t.Fatal(err)
	}
	if j, _ = s.Job(j.ID); j.OpenSite != "" {
		t.Fatalf("after retry, open site %q", j.OpenSite)
	}

	// The list's cookie refused, and Chrome has none either.
	needsDPAPI(t)
	e = newEnv(t, 1)
	url, _ = e.members()
	s = e.openBrowser(&fakeBrowser{connected: true, answers: []string{""}})
	b := e.add(s, withCookie(url, "sid=expired"), e.settings(nil))
	finished(t, s, b.ID)
	if j, _ := s.Job(b.JobIDs[0]); j.State != store.StateFailed || !strings.HasSuffix(j.Error, want) || j.OpenSite == "" {
		t.Fatalf("list cookie refused: job %s %q, open site %q", j.State, j.Error, j.OpenSite)
	}
	// As before the hint: Chrome's answer differs from the list's cookie, so it tries once more without one.
	if sent := cookiesSent(e.srv); len(sent) != 2 || sent[0] != "sid=expired" || sent[1] != "" {
		t.Fatalf("list cookie refused: requests carried %q", sent)
	}
}

// The page to open: the item's page when it is http or https, else the file's own site.
func TestSiteToOpen(t *testing.T) {
	for _, c := range []struct{ page, url, want string }{
		{"http://127.0.0.1:8765/", "http://127.0.0.1:8765/videos/demo.mp4", "http://127.0.0.1:8765/"},
		{"", "https://cdn.example/a/b.mp4?sig=1", "https://cdn.example/"},
		{"javascript:alert(1)", "https://cdn.example/b.mp4", "https://cdn.example/"},
		{"file:///C:/x.html", "ftp://host/x.mp4", ""},
	} {
		if got := siteToOpen(listformat.Item{Page: c.page, URL: c.url}); got != c.want {
			t.Errorf("page %q url %q: %q, want %q", c.page, c.url, got, c.want)
		}
	}
}

// T16 acceptance: with no browser, a cookie-protected file fails with the exact message, and
// keeps its status for the report.
func TestNoBrowser(t *testing.T) {
	for _, source := range []CookieSource{nil, &fakeBrowser{}} {
		e := newEnv(t, 1)
		url, _ := e.members()
		j := e.runOneJob(e.openBrowser(source), list(url), nil)
		if j.State != store.StateFailed || j.HTTPStatus != 403 || !strings.HasPrefix(j.Error, "needs browser cookies: open Chrome with HubDownload installed") {
			t.Fatalf("source %T: job %s %d %q", source, j.State, j.HTTPStatus, j.Error)
		}
		if !strings.Contains(j.Error, "403 Forbidden") {
			t.Fatalf("the error hides the server's answer: %q", j.Error)
		}
		if u := j.Item.URL; j.OpenSite != u[:strings.Index(u, "/members/")+1] {
			t.Fatalf("open site %q for %s, want its site", j.OpenSite, u)
		}
	}
}

// --cookies browser: without a browser the job fails before sending anything.
func TestBrowserModeNeedsTheBrowser(t *testing.T) {
	e := newEnv(t, 1)
	url, _ := e.members()
	j := e.runOneJob(e.openBrowser(&fakeBrowser{}), list(url), func(b *store.BatchSettings) { b.Cookies = "browser" })
	if j.State != store.StateFailed || !strings.HasPrefix(j.Error, "needs browser cookies: open Chrome with HubDownload installed") {
		t.Fatalf("job %s %q", j.State, j.Error)
	}
	if n := len(e.srv.Requests("/members/v.mp4")); n != 0 {
		t.Fatalf("%d requests sent", n)
	}

	// A browser that can't answer is a failure too, with its reason.
	e = newEnv(t, 1)
	url, _ = e.members()
	broken := &fakeBrowser{connected: true, err: errors.New("the browser didn't answer the cookie request within 10s")}
	j = e.runOneJob(e.openBrowser(broken), list(url), func(b *store.BatchSettings) { b.Cookies = "browser" })
	if j.State != store.StateFailed || !strings.Contains(j.Error, "didn't answer") || len(e.srv.Requests("/members/v.mp4")) != 0 {
		t.Fatalf("job %s %q", j.State, j.Error)
	}
}

// --cookies none: the browser is never asked, and a 403 is just a 403.
func TestNoneModeNeverAsks(t *testing.T) {
	e := newEnv(t, 1)
	url, _ := e.members()
	browser := &fakeBrowser{connected: true, answers: []string{"sid=good"}}
	j := e.runOneJob(e.openBrowser(browser), list(url), func(b *store.BatchSettings) { b.Cookies = "none" })
	if j.State != store.StateFailed || !plain403(j.Error) || browser.timesAsked() != 0 {
		t.Fatalf("job %s %q, asked %d", j.State, j.Error, browser.timesAsked())
	}
}

// In auto mode, a browser that fails to answer means trying without cookies.
func TestAutoGoesOnWithoutAnAnswer(t *testing.T) {
	e := newEnv(t, 1)
	url := e.srv.Handle("/open/v.mp4", &testserver.File{Content: testserver.Bytes(1000)})
	broken := &fakeBrowser{connected: true, err: errors.New("cookies permission denied")}
	if j := e.runOneJob(e.openBrowser(broken), list(url), nil); j.State != store.StateDone {
		t.Fatalf("job %s %q", j.State, j.Error)
	}
}

// plain403: the server's answer, without "needs browser cookies" in front.
func plain403(msg string) bool {
	return strings.HasSuffix(msg, "server answered 403 Forbidden") && !strings.Contains(msg, "needs browser")
}

func needsDPAPI(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("credentials are stored with DPAPI, Windows only")
	}
}

func withCookie(url, cookie string) *listformat.List {
	l := list(url)
	l.IncludesCredentials = true
	l.Items[0].Headers = map[string]string{"Cookie": cookie, "Authorization": "Bearer TOKEN-" + cookie, "Referer": "https://members/"}
	return l
}

// Spec contract 2, step 1: the list's own cookies come first, stored encrypted, never in the
// job file; Authorization comes along.
func TestEmbeddedCookies(t *testing.T) {
	needsDPAPI(t)
	e := newEnv(t, 1)
	url, _ := e.members()
	browser := &fakeBrowser{connected: true, answers: []string{"sid=other"}}
	s := e.openBrowser(browser)
	b := e.add(s, withCookie(url, "sid=good"), e.settings(nil))
	finished(t, s, b.ID)
	j, _ := s.Job(b.JobIDs[0])
	if j.State != store.StateDone || browser.timesAsked() != 0 {
		t.Fatalf("job %s %q, browser asked %d times", j.State, j.Error, browser.timesAsked())
	}
	if !j.Credentials || listformat.HasCredentials(j.Item) || j.Item.Headers["Referer"] != "https://members/" {
		t.Fatalf("job record: credentials %v, item %+v", j.Credentials, j.Item)
	}
	saved, _ := e.store.LoadBatch(b.ID)
	if !saved.IncludesCredentials {
		t.Fatal("the batch isn't marked as holding credentials")
	}
	for _, r := range e.srv.Requests("/members/v.mp4") {
		if r.Cookie != "sid=good" || r.Authorization != "Bearer TOKEN-sid=good" || r.Referer != "https://members/" {
			t.Fatalf("a request carried Cookie %q, Authorization %q, Referer %q", r.Cookie, r.Authorization, r.Referer)
		}
	}
	noSecretOnDisk(t, e.store.Dir(), "sid=good", "TOKEN-")
	if _, err := e.store.LoadSecret(j.ID); err != nil {
		t.Fatalf("the secret: %v", err)
	}

	// Forgetting the job deletes its secret.
	if err := s.Forget(j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.LoadSecret(j.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("after Forget: %v", err)
	}
}

// The list's cookies have expired: in auto mode the browser's live ones get the second try.
func TestEmbeddedThenLive(t *testing.T) {
	needsDPAPI(t)
	e := newEnv(t, 1)
	url, _ := e.members()
	browser := &fakeBrowser{connected: true, answers: []string{"sid=good"}}
	s := e.openBrowser(browser)
	b := e.add(s, withCookie(url, "sid=expired"), e.settings(nil))
	finished(t, s, b.ID)
	j, _ := s.Job(b.JobIDs[0])
	if j.State != store.StateDone || browser.timesAsked() != 1 {
		t.Fatalf("job %s %q, asked %d", j.State, j.Error, browser.timesAsked())
	}
	// "browser" ignores the list's cookies; "none" sends none at all.
	for mode, want := range map[string]string{"browser": "sid=good", "none": ""} {
		e := newEnv(t, 1)
		url, _ := e.members()
		s := e.openBrowser(&fakeBrowser{connected: true, answers: []string{"sid=good"}})
		b := e.add(s, withCookie(url, "sid=good-from-list"), e.settings(func(b *store.BatchSettings) { b.Cookies = mode }))
		finished(t, s, b.ID)
		if got := e.srv.Requests("/members/v.mp4")[0].Cookie; got != want {
			t.Errorf("--cookies %s sent Cookie %q, want %q", mode, got, want)
		}
	}
}

// A job whose secret is gone (deleted by hand) fails clearly instead of downloading without it.
func TestMissingSecret(t *testing.T) {
	needsDPAPI(t)
	e := newEnv(t, 1)
	url, _ := e.members()
	s := e.openBrowser(nil)
	s.mu.Lock() // hold the queue so the job can't start before its secret is gone
	s.closed = true
	s.mu.Unlock()
	b := e.add(s, withCookie(url, "sid=good"), e.settings(nil))
	e.store.DeleteSecret(b.JobIDs[0])
	s.mu.Lock()
	s.closed = false
	s.dispatch()
	s.mu.Unlock()
	finished(t, s, b.ID)
	j, _ := s.Job(b.JobIDs[0])
	if j.State != store.StateFailed || !strings.Contains(j.Error, "credentials") || len(e.srv.Requests("/members/v.mp4")) != 0 {
		t.Fatalf("job %s %q", j.State, j.Error)
	}
}

// noSecretOnDisk scans every file in the data folder for the values (spec criterion 8, part).
func noSecretOnDisk(t *testing.T, dir string, values ...string) {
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
