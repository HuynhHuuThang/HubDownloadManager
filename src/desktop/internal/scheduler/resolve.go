// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/download"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// Resolver opens a link in the user's own browser and finds the media file it plays (spec
// contract 8): api.Bridge, through the relay and the extension.
type Resolver interface {
	Connected() bool
	// Resolve opens req.URL and waits for the browser's final answer. needsYou is called, from
	// another goroutine and possibly more than once, when the browser asks the user to step in.
	// An error means the browser couldn't be asked or went away; the answers are in Resolved.
	Resolve(ctx context.Context, req ResolveRequest, needsYou func()) (Resolved, error)
}

// ResolveRequest is what the browser is asked to open, and how.
type ResolveRequest struct {
	URL         string
	PosterClick bool // the batch allows one click on a page-filling poster (T18d)
}

// Resolved is the browser's final answer.
type Resolved struct {
	Status string // one of the Resolve* statuses below, never ResolveNeedsYou
	Media  Media  // with ResolveFound
}

// Media is the request the browser made for the file it found.
type Media struct {
	URL         string
	ContentType string
	Size        int64
	Headers     map[string]string // only Referer and User-Agent are used
}

// The browser's answers (the bridge's reply statuses).
const (
	ResolveFound    = "found"
	ResolveNeedsYou = "needs-you" // sent before the final answer; it sets the job's note
	ResolveNone     = "none"
	ResolvePlaylist = "playlist"
	ResolveStream   = "stream"
	ResolveClosed   = "closed"
	ResolveTimeout  = "timeout"
)

// NoteNeedsYou is a resolving job's note while the browser waits for the user (contract 8).
const NoteNeedsYou = "needs you: finish the check or sign in in the Chrome tab, then play the video"

// ErrNeedsTheBrowser: a job should be resolved, but no browser is connected.
var ErrNeedsTheBrowser = errors.New("needs the browser: open Chrome with HubDownload installed")

// resolveFailures are the messages of the answers that fail the job.
var resolveFailures = map[string]string{
	ResolveNone: "no media file found on the page",
	// The extension answers "found" with a playlist since v2 (T32); only an older one says "playlist".
	ResolvePlaylist: "the page plays a streaming playlist, and this extension is too old to hand it over: update it",
	ResolveStream:   "stream, not downloadable: the page plays a blob:/MSE stream (DRM-protected players included)",
	ResolveClosed:   "the tab was closed",
	ResolveTimeout:  "resolve timed out",
}

// resolvable: a failure the browser may get past. The link is a web page (a player, a login), the
// site's bot check answered, or the server refused with 401, 403 or 410 after fetch already
// tried fresh cookies. Other failures (404, network, disk, size or hash) are not.
func resolvable(err error) bool {
	if errors.Is(err, download.ErrWebPage) {
		return true
	}
	var se *download.StatusError
	if !errors.As(err, &se) {
		return false
	}
	return se.Challenge || se.Code == http.StatusUnauthorized || se.Code == http.StatusForbidden || se.Code == http.StatusGone
}

// shouldResolve: the failed job goes to resolving instead of failed. Once per attempt: a job that
// already took the browser's media address fails the second time. Callers hold mu.
func (s *Scheduler) shouldResolve(j *job, err error) bool {
	settings := s.batchSettings(s.batches[j.rec.BatchID])
	return settings.Resolve == "browser" && !j.rec.Resolved && resolvable(err)
}

// resolveNext starts the oldest resolving job when no resolve is running: at most one tab is open
// at a time. With no browser connected, waiting jobs fail at once instead. Callers hold mu.
func (s *Scheduler) resolveNext() {
	if s.closed || s.resolving != nil {
		return
	}
	for _, id := range s.order {
		j := s.jobs[id]
		if j.rec.State != store.StateResolving {
			continue
		}
		if s.opts.Resolver == nil || !s.opts.Resolver.Connected() {
			s.resolveFailed(j, ErrNeedsTheBrowser)
			continue
		}
		s.startResolve(j)
		return
	}
}

// startResolve opens the job's page (its url when it has none) in the browser. Only that address:
// nothing on the page is followed. Opening it counts as one request to the page's host for the
// limiter. Callers hold mu.
func (s *Scheduler) startResolve(j *job) {
	settings := s.batchSettings(s.batches[j.rec.BatchID])
	open := cmp.Or(j.rec.Item.Page, j.rec.Item.URL)
	ctx, cancel := context.WithCancel(s.ctx)
	s.resolving, j.resolveCancel = j, cancel
	resolver := s.opts.Resolver
	s.running.Go(func() {
		var res Resolved
		_, err := s.limiter.wait(ctx, hostKey(open), limitsOf(settings), nil) // the tab opens: the slot stays used
		if err == nil {
			req := ResolveRequest{URL: open, PosterClick: settings.PosterClick}
			res, err = resolver.Resolve(ctx, req, func() { s.setNote(j, NoteNeedsYou) })
		}
		s.resolveDone(j, ctx, res, err)
	})
}

// resolveDone records the browser's answer and starts the next resolve.
func (s *Scheduler) resolveDone(j *job, ctx context.Context, res Resolved, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.notify()
	stopped := ctx.Err() != nil // before the cancel below, which only frees the context
	j.resolveCancel()
	s.resolving, j.resolveCancel = nil, nil
	if s.dead {
		return
	}
	// Paused, canceled or forgotten meanwhile: apply already set the state. Stopping the engine
	// leaves the job resolving, and the next start asks again.
	if j.forgotten || j.rec.State != store.StateResolving || stopped {
		s.dispatch()
		return
	}
	switch {
	case err != nil:
		s.resolveFailed(j, fmt.Errorf("%w (%v)", ErrNeedsTheBrowser, err))
	case res.Status == ResolveFound:
		if uerr := s.useMedia(j, res.Media); uerr != nil {
			s.resolveFailed(j, uerr)
		}
	case resolveFailures[res.Status] != "":
		s.resolveFailed(j, errors.New(resolveFailures[res.Status]))
	default:
		s.resolveFailed(j, fmt.Errorf("the browser gave an answer HubDownload doesn't know: %q", res.Status))
	}
	s.dispatch()
}

// resolveFailed ends a resolve as failed. The HTTP status of the failure that started it stays,
// for the report. Callers hold mu.
func (s *Scheduler) resolveFailed(j *job, err error) {
	j.rec.State, j.rec.Error, j.rec.Note, j.rec.FinishedAt = store.StateFailed, err.Error(), "", time.Now()
	s.save(j)
}

// useMedia swaps in the media address the browser found and queues the job again at once, because
// such addresses often expire soon. The old address stays as the page. Only the request's Referer
// and User-Agent are taken: cookies come live (contract 2) and never reach the job file. Progress
// on the old address is dropped, since it was a different file. Callers hold mu.
func (s *Scheduler) useMedia(j *job, m Media) error {
	u, err := url.Parse(m.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("the browser's answer isn't an http or https address")
	}
	headers := maps.Clone(j.rec.Item.Headers)
	if headers == nil {
		headers = map[string]string{}
	}
	for _, name := range []string{"Referer", "User-Agent"} {
		delete(headers, name) // the page's headers don't describe the media request
		value := ""
		for k, v := range m.Headers {
			if strings.EqualFold(k, name) {
				value = v
			}
		}
		if strings.ContainsFunc(value, func(r rune) bool { return r < ' ' || r == 0x7f }) {
			return fmt.Errorf("the browser's answer has a %s header with control characters", name)
		}
		if value != "" {
			headers[name] = value
		}
	}

	it := &j.rec.Item
	if it.Page == "" {
		it.Page = it.URL
	}
	it.URL, it.Headers, it.ExpiresAt = m.URL, headers, time.Time{}
	if len(headers) == 0 {
		it.Headers = nil
	}
	if m.ContentType != "" {
		it.ContentType = m.ContentType
	}
	if m.Size > 0 {
		it.Size = m.Size
	}
	s.discard(j)
	j.rec.Category = guessCategory(*it)
	j.rec.Path, j.rec.Size = "", -1
	j.rec.State, j.rec.Error, j.rec.Note, j.rec.HTTPStatus = store.StateQueued, "", "", 0
	j.rec.FinishedAt, j.rec.Resolved = time.Time{}, true
	return s.save(j)
}

// setNote sets a resolving job's note, as the browser asks for the user.
func (s *Scheduler) setNote(j *job, note string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j.forgotten || j.rec.State != store.StateResolving || j.rec.Note == note {
		return
	}
	j.rec.Note = note
	s.save(j)
	s.notify()
}
