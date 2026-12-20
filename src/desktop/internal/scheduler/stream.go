// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

// Stream jobs (spec v2 contract 9): the job's URL is an HLS playlist or a DASH manifest. The
// scheduler reads it, chooses the highest quality (stream.Build), downloads the pieces into
// "<name>.parts" next to where the final file goes (stream.Job, download.Piece), and has them
// joined into one file (Options.Join).
//
// Every request keeps to v1's rules: the item's headers on every one; pacing per host (contract
// 3); cookies (contract 2) as the list gave them, but only to the item's own host, else the
// browser's live cookies, asked once per host; retries per piece. Finished pieces stay on disk,
// so a pause, a failure or a restart fetches only the missing ones.

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/category"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/download"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/stream"
)

// Joiner joins a stream job's pieces into its final file: stream.Joiner (ffmpeg) in the engine,
// fakes in tests.
type Joiner interface {
	// Check says whether joining can work now (stream.ErrNoFFmpeg when ffmpeg is missing). It is
	// asked before a stream job downloads anything.
	Check() error
	// Join makes the final file and returns its path and size.
	Join(ctx context.Context, req stream.JoinRequest) (path string, size int64, err error)
}

// maxPlaylist caps a playlist or manifest: a 10-hour HLS playlist is a few MB.
const maxPlaylist = 16 << 20

// fetchStream downloads a stream job. Its Result counts every request, playlists included.
func (s *Scheduler) fetchStream(ctx context.Context, j *job, dl *download.Downloader, settings store.BatchSettings, withSecret bool) (download.Result, error) {
	// Without ffmpeg nothing is downloaded: the job fails at once with the install message, and the
	// batch's file jobs carry on (spec v2 criterion 5).
	if s.opts.Join == nil {
		return download.Result{}, stream.ErrNoFFmpeg
	}
	if err := s.opts.Join.Check(); err != nil {
		return download.Result{}, err
	}
	s.mu.Lock()
	item := j.rec.Item
	s.mu.Unlock()
	headers, err := s.streamCredentials(ctx, j.rec.ID, item, settings, withSecret)
	if err != nil {
		return download.Result{}, err
	}
	var requests atomic.Int64 // playlists, and pieces once the run reports them
	pacers := &pacers{s: s, j: j, lim: limitsOf(settings)}
	fetch := func(ctx context.Context, u string) ([]byte, string, error) {
		f, err := dl.Fetch(ctx, download.FetchRequest{URL: u, Header: headers(u), Limiter: pacers.forURL(u), Max: maxPlaylist, Retries: settings.Retries})
		requests.Add(int64(f.Requests))
		return f.Data, f.URL, err
	}
	result := func() download.Result { return download.Result{Requests: int(requests.Load())} }

	data, final, err := fetch(ctx, item.URL)
	if err != nil {
		return result(), s.needsBrowser(ctx, settings, item.URL, err)
	}
	plan, err := stream.Build(ctx, fetch, final, data)
	if err != nil {
		return result(), err
	}
	parts, err := s.streamParts(j, item, settings, plan)
	if err != nil {
		return result(), err
	}
	playlists := requests.Load()
	var keyRequests atomic.Int64
	// AES-128 keys (spec v2 contract 9): fetched like a playlist, with the same headers and cookies,
	// kept in memory for this run only.
	keys := &stream.Keys{Fetch: func(ctx context.Context, u string) ([]byte, error) {
		f, err := dl.Fetch(ctx, download.FetchRequest{URL: u, Header: headers(u), Limiter: pacers.forURL(u), Max: 1024, Retries: settings.Retries})
		keyRequests.Add(int64(f.Requests))
		return f.Data, err
	}}
	run := &stream.Job{
		Plan: plan, Dir: parts, Connections: settings.ConnectionsPerFile, Every: s.progressEvery / 2, Keys: keys,
		Get: func(ctx context.Context, p stream.Piece, path string, onBytes func(int64)) (int, error) {
			return dl.Piece(ctx, download.PieceRequest{
				URL: p.URI, Header: headers(p.URI), Offset: p.Offset, Length: p.Length, Path: path,
				Retries: settings.Retries, Limiter: pacers.forURL(p.URI), OnBytes: onBytes,
			})
		},
		OnProgress: func(pr stream.Progress) {
			requests.Store(playlists + keyRequests.Load() + int64(pr.Requests))
			s.streamProgress(j, pr, int(requests.Load()))
		},
	}
	if err := run.Run(ctx); err != nil {
		return result(), err
	}
	s.setState(j, store.StateJoining)
	path, size, err := s.opts.Join.Join(ctx, stream.JoinRequest{
		Parts: parts, Name: strings.TrimSuffix(parts, ".parts"), Tracks: run.JoinTracks(), Duration: plan.Duration, Expect: item.Expect,
	})
	res := result()
	res.Path, res.Size = path, size
	return res, err
}

// streamCredentials gives the headers for each URL a stream job asks for (contract 2): the item's
// headers everywhere; the list's own Cookie and Authorization only on the item's host, since a CDN
// on another host must not get them; else the browser's live cookies, asked once per host.
func (s *Scheduler) streamCredentials(ctx context.Context, jobID string, item listformat.Item, settings store.BatchSettings, withSecret bool) (func(string) http.Header, error) {
	header := http.Header{}
	for name, value := range item.Headers {
		header.Set(name, value)
	}
	var sec store.Secret
	if withSecret {
		var err error
		if sec, err = s.store.LoadSecret(jobID); err != nil {
			return nil, fmt.Errorf("the credentials this job's list gave can't be read: %w", err)
		}
	}
	mode, itemHost := settings.Cookies, hostKey(item.URL)
	listCookie, auth := sec.CookieHeader(time.Now()), sec.Headers["Authorization"]
	if mode == "browser" {
		if _, err := s.firstCookies(ctx, mode, "", item.URL); err != nil {
			return nil, err
		}
	}
	var mu sync.Mutex
	live := map[string]string{} // per host
	return func(u string) http.Header {
		h := header.Clone()
		host := hostKey(u)
		if host == itemHost && auth != "" {
			h.Set("Authorization", auth)
		}
		cookie := ""
		switch {
		case mode == "none":
		case mode != "browser" && host == itemHost && listCookie != "":
			cookie = listCookie
		default:
			mu.Lock()
			c, ok := live[host]
			mu.Unlock()
			if !ok {
				c, _ = s.live(ctx, u) // none from the browser: try without, like a file job in "auto"
				mu.Lock()
				live[host] = c
				mu.Unlock()
			}
			cookie = c
		}
		if cookie != "" {
			h.Set("Cookie", cookie)
		}
		return h
	}, nil
}

// needsBrowser says, for a playlist the server refused, that the browser's cookies could help when
// no browser is there to give them, or that Chrome has no cookie for the site: the same wording as a
// file job's.
func (s *Scheduler) needsBrowser(ctx context.Context, settings store.BatchSettings, u string, err error) error {
	if settings.Cookies == "none" || ctx.Err() != nil || !refused(err) {
		return err
	}
	c, lerr := s.live(ctx, u)
	switch {
	case lerr != nil:
		return fmt.Errorf("%w (%w)", ErrNeedsBrowser, err)
	case c == "":
		return noCookieInChrome(err)
	}
	return err
}

// streamParts finds the job's .parts folder, or reserves one, and records the plan on the job. A
// folder whose pieces belong to another plan (the stream changed since) is emptied first.
func (s *Scheduler) streamParts(j *job, item listformat.Item, settings store.BatchSettings, plan *stream.Plan) (string, error) {
	s.mu.Lock()
	prev := j.rec.Stream
	s.mu.Unlock()
	var parts string
	if prev != nil && isPartsDir(prev.Parts) {
		parts = prev.Parts
		if prev.Plan != plan.ID {
			if err := os.RemoveAll(parts); err != nil {
				return "", err
			}
			if err := os.Mkdir(parts, 0o755); err != nil {
				return "", err
			}
		}
	} else {
		var err error
		dir := s.placeFile(j, settings, category.Video)
		if parts, err = stream.ReserveParts(dir, download.StreamStem(item.FileName, item.Title, item.URL)); err != nil {
			return "", err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if j.running() && !j.forgotten {
		j.rec.Stream = &store.Stream{Kind: plan.Kind, Parts: parts, Plan: plan.ID}
		done := 0
		if prev != nil && prev.Plan == plan.ID && j.rec.Pieces != nil {
			done = j.rec.Pieces.Done
		}
		j.rec.Pieces = &store.Pieces{Done: done, Total: plan.PieceCount()}
		j.rec.State = store.StateDownloading
		j.savedAt = time.Now()
		s.save(j)
		s.notify()
	}
	return parts, nil
}

// isPartsDir: path is a .parts folder that is still there. The suffix check keeps a damaged record
// from ever pointing RemoveAll somewhere else.
func isPartsDir(path string) bool {
	if !strings.HasSuffix(path, ".parts") {
		return false
	}
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// streamProgress records a stream job's progress: live for the events, saved every checkpoint.
func (s *Scheduler) streamProgress(j *job, pr stream.Progress, requests int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !j.running() || j.forgotten {
		return
	}
	s.sample(j, pr.Received, pr.Active)
	j.rec.Received, j.rec.Size, j.rec.Requests = pr.Received, pr.Size, j.baseRequests+requests
	j.rec.Pieces = &store.Pieces{Done: pr.Done, Total: pr.Total} // a new value: events hold the old one
	j.rec.State = store.StateDownloading
	if now := time.Now(); now.Sub(j.savedAt) >= cmp.Or(s.opts.Download.CheckpointEvery, 5*time.Second) {
		j.savedAt = now
		s.save(j)
		s.notify()
		return
	}
	s.publish(j)
}

// setState moves a running job to state and saves it.
func (s *Scheduler) setState(j *job, state store.JobState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j.running() && !j.forgotten {
		j.rec.State = state
		s.save(j)
		s.notify()
	}
}

// pacers gives each host of a stream job its own pacer: the CDN with the pieces is paced on its
// own, like any host (contract 3).
type pacers struct {
	s   *Scheduler
	j   *job
	lim Limits

	mu     sync.Mutex
	byHost map[string]*pacer
}

func (p *pacers) forURL(u string) download.Limiter {
	host := hostKey(u)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.byHost == nil {
		p.byHost = map[string]*pacer{}
	}
	if pc, ok := p.byHost[host]; ok {
		return pc
	}
	pc := &pacer{s: p.s, j: p.j, host: host, lim: p.lim}
	p.byHost[host] = pc
	return pc
}

// removeParts deletes a stream job's pieces (cancel, forget). Callers hold mu.
func removeParts(rec *store.JobRecord) {
	if rec.Stream != nil && isPartsDir(rec.Stream.Parts) {
		os.RemoveAll(rec.Stream.Parts)
	}
	rec.Stream, rec.Pieces = nil, nil
}
