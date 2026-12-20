// SPDX-License-Identifier: GPL-3.0-or-later

// Package scheduler runs batches of downloads: the queue, the job states of spec contract 5, the
// maxActiveFiles limits, and pause/resume/cancel/retry. Every state change is saved to the store
// right away, and download progress every checkpoint, so after a restart unfinished jobs come
// back queued and resume from their saved segments.
package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/category"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/download"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/ratelimit"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// ErrInvalidState: the action doesn't apply to the job's state (pausing a done job, say).
var ErrInvalidState = errors.New("not allowed in this state")

// ErrCredentials: a list's cookies or Authorization couldn't be stored encrypted (no DPAPI on
// this system, say), so AddBatch refused the list.
var ErrCredentials = errors.New("the list's credentials can't be stored encrypted")

// Why a running download was stopped. The download only sees "canceled"; these causes tell
// finish what state the job ends in.
var (
	errPaused   = errors.New("paused")
	errCanceled = errors.New("canceled")
	errShutdown = errors.New("engine shutting down")
)

// Options are for the downloaders the scheduler creates. The timeouts come from each batch's
// settings; RetryDelay and CheckpointEvery are only changed by tests.
type Options struct {
	Download download.Options
	// ProgressEvery spaces a job's progress events (contract 4: at most every 0.5 s, the
	// default). The downloader reports twice as often, so events come every 1–1.5× this.
	ProgressEvery time.Duration
	// Log gets warnings meant for the engine log, such as "TLS NOT VERIFIED". Nil discards them.
	Log *log.Logger
	// Cookies gives live browser cookies (spec contract 2). Nil: no browser, ever.
	Cookies CookieSource
	// Resolver finds the media of links that aren't media files, in the browser (contract 8).
	// Nil: no browser, ever; jobs that would be resolved fail with ErrNeedsTheBrowser.
	Resolver Resolver
	// Join joins a stream job's pieces into its final file (spec v2 contract 9). Nil: stream jobs
	// fail at once with stream.ErrNoFFmpeg.
	Join Joiner
}

// What a batch's TLS settings mean, as Summary.TLS and reports show them.
const (
	TLSVerified    = "verified"     // the system's roots
	TLSCustomCA    = "custom CA"    // the system's roots plus the batch's caCert
	TLSNotVerified = "NOT VERIFIED" // insecureSkipVerify: any certificate is accepted
)

func tlsMode(b store.BatchSettings) string {
	switch {
	case b.InsecureSkipVerify:
		return TLSNotVerified
	case b.CACert != "":
		return TLSCustomCA
	}
	return TLSVerified
}

// downloaderKey picks a shared Downloader: one per timeouts and TLS setup, so batches with
// different TLS never share a connection pool (an --insecure connection must not serve a batch
// that checks certificates).
type downloaderKey struct {
	timeouts store.Timeouts
	caCert   string
	insecure bool
}

// Scheduler is safe for concurrent use.
type Scheduler struct {
	store *store.Store
	opts  Options
	ctx   context.Context // parent of every download
	stop  context.CancelFunc

	mu            sync.Mutex
	settings      store.Settings // global defaults; MaxActiveFiles is the limit across all batches
	jobs          map[string]*job
	order         []string // job ids, oldest first: the queue order
	batches       map[string]*store.BatchRecord
	active        int            // running jobs
	batchActive   map[string]int // running jobs per batch
	downloaders   map[downloaderKey]*download.Downloader
	resolving     *job // the job the browser is resolving now; one at a time (contract 8)
	log           *log.Logger
	limiter       *limiter
	bandwidth     *ratelimit.Limiter  // the global speed limit, shared by every Downloader (spec v2 contract 10)
	subs          map[int]func(Event) // Subscribe's callbacks
	nextSub       int
	progressEvery time.Duration
	changed       chan struct{} // closed and replaced on every change
	closed        bool          // no new downloads start
	dead          bool          // test-only kill: nothing more is saved, as if the process died
	loadErr       error
	running       sync.WaitGroup
}

// job is a JobRecord plus what the scheduler needs while it runs. Guarded by Scheduler.mu.
type job struct {
	rec           store.JobRecord
	cancel        context.CancelCauseFunc // set while the download runs
	resolveCancel context.CancelFunc      // set while the browser resolves it
	forgotten     bool                    // removed by Forget: nothing about it is saved any more

	// Events and live numbers (events.go).
	published                store.JobState // the state of the last event
	publishedNote            string         // and its note
	progressAt               time.Time      // when the last progress event went out
	baseRequests, baseSteals int            // the counts before this run started
	sampleAt                 time.Time      // the last progress sample, for the speed
	sampleBytes              int64
	speed                    float64 // bytes per second, smoothed
	connections              int
	savedAt                  time.Time // a stream job's last saved progress
}

func (j *job) running() bool { return j.cancel != nil }

// New loads the saved batches and jobs and starts the queue. Jobs that were running when the
// engine stopped come back queued and resume from their saved segments. A record that can't be
// read is skipped and reported by LoadErrors.
func New(st *store.Store, opts Options) (*Scheduler, error) {
	settings, err := st.LoadSettings()
	if err != nil {
		return nil, err
	}
	ctx, stop := context.WithCancel(context.Background())
	s := &Scheduler{
		store: st, opts: opts, ctx: ctx, stop: stop, settings: settings,
		jobs: map[string]*job{}, batches: map[string]*store.BatchRecord{}, batchActive: map[string]int{},
		downloaders: map[downloaderKey]*download.Downloader{}, limiter: newLimiter(), changed: make(chan struct{}),
		bandwidth: ratelimit.New(settings.MaxBytesPerSecond),
		log:       cmp.Or(opts.Log, log.New(io.Discard, "", 0)),
		subs:      map[int]func(Event){}, progressEvery: cmp.Or(opts.ProgressEvery, 500*time.Millisecond),
	}

	batches, batchErr := st.Batches()
	jobs, jobErr := st.Jobs()
	s.loadErr = errors.Join(batchErr, jobErr)
	byID := map[string]store.JobRecord{}
	for _, j := range jobs {
		byID[j.ID] = j
	}
	// Queue order: batches oldest first, and each batch's jobs in list order.
	for _, b := range batches {
		s.batches[b.ID] = &b
		for _, id := range b.JobIDs {
			if rec, ok := byID[id]; ok {
				delete(byID, id)
				s.addLoaded(rec)
			}
		}
	}
	for _, rec := range jobs { // jobs whose batch record is missing still run, last
		if _, ok := byID[rec.ID]; ok {
			s.addLoaded(rec)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range batches {
		if b.Settings.InsecureSkipVerify && s.hasWorkLeft(&b) {
			s.warnInsecure(b.ID)
		}
	}
	s.dispatch()
	return s, nil
}

// warnInsecure puts the mark in the engine log. Callers hold mu.
func (s *Scheduler) warnInsecure(batchID string) {
	s.log.Printf("batch %s: TLS NOT VERIFIED: insecureSkipVerify is on, so any certificate is accepted for its downloads", batchID)
}

// hasWorkLeft: some job of b isn't done, failed or canceled. Callers hold mu.
func (s *Scheduler) hasWorkLeft(b *store.BatchRecord) bool {
	for _, id := range b.JobIDs {
		if j, ok := s.jobs[id]; ok {
			switch j.rec.State {
			case store.StateDone, store.StateFailed, store.StateCanceled:
			default:
				return true
			}
		}
	}
	return false
}

func (s *Scheduler) addLoaded(rec store.JobRecord) {
	switch rec.State {
	case store.StateWaiting, store.StateProbing, store.StateDownloading, store.StateVerifying, store.StateJoining:
		rec.State = store.StateQueued // it was running when the engine stopped
	}
	rec.Note = ""           // a resolve that was waiting for the user starts over
	if rec.Category == "" { // saved before jobs had one
		if rec.Category = guessCategory(rec.Item); rec.Path != "" {
			rec.Category = category.Of(rec.Path, rec.Item.ContentType)
		}
	}
	s.jobs[rec.ID] = &job{rec: rec, published: rec.State}
	s.order = append(s.order, rec.ID)
}

// LoadErrors reports the records New had to skip, or nil.
func (s *Scheduler) LoadErrors() error { return s.loadErr }

// Close stops every download and waits for them. Their progress is saved and they are queued
// again, so the next New resumes them.
func (s *Scheduler) Close() {
	s.shutdown(false)
}

// kill stops like a crash: whatever was saved last is what the next start gets. Tests only.
func (s *Scheduler) kill() {
	s.shutdown(true)
}

func (s *Scheduler) shutdown(dead bool) {
	s.mu.Lock()
	s.closed, s.dead = true, s.dead || dead
	for _, j := range s.jobs {
		if j.running() {
			j.cancel(errShutdown)
		}
		if j.resolveCancel != nil {
			j.resolveCancel() // it stays resolving; the next start asks again
		}
	}
	s.mu.Unlock()
	s.running.Wait()
	s.stop()
}

// Changed returns a channel that is closed at the next change to any job or batch. Waiters call
// it again after each wake-up.
func (s *Scheduler) Changed() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changed
}

// notify wakes the waiters. Callers hold mu.
func (s *Scheduler) notify() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// save writes a job record and tells the subscribers. Callers hold mu: saving under the lock
// keeps the writes of one job in the order its changes happened. They are small and few (a state
// change, or a checkpoint every few seconds), so the lock is never held for long.
func (s *Scheduler) save(j *job) error {
	if s.dead {
		return nil
	}
	s.publish(j)
	return s.store.SaveJob(j.rec)
}

// Settings returns the global defaults in use.
func (s *Scheduler) Settings() store.Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings
}

// SetSettings changes the global defaults, such as maxActiveFiles, and saves them.
func (s *Scheduler) SetSettings(settings store.Settings) error {
	if err := s.store.SaveSettings(settings); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings = settings
	s.bandwidth.SetRate(settings.MaxBytesPerSecond) // running downloads too, from their next read
	s.dispatch()
	s.notify()
	return nil
}

// dispatch starts queued jobs, oldest first, while the global limit and each batch's own
// maxActiveFiles allow, and the next resolve. Resolving jobs don't count as active files: they
// aren't downloading. Callers hold mu.
func (s *Scheduler) dispatch() {
	s.dispatchDownloads()
	s.resolveNext()
}

func (s *Scheduler) dispatchDownloads() {
	for _, id := range s.order {
		if s.closed || s.active >= s.settings.MaxActiveFiles {
			return
		}
		j := s.jobs[id]
		if j.rec.State != store.StateQueued {
			continue
		}
		b := s.batches[j.rec.BatchID]
		if b != nil && s.batchActive[b.ID] >= b.Settings.MaxActiveFiles {
			continue
		}
		s.start(j, b)
	}
}

// start runs one job's download in its own goroutine. Callers hold mu.
func (s *Scheduler) start(j *job, b *store.BatchRecord) {
	settings := s.batchSettings(b)
	if finishedOnDisk(j.rec) {
		// The engine stopped after the final rename but before saving "done".
		j.rec.State, j.rec.Received, j.rec.Segments, j.rec.FinishedAt = store.StateDone, j.rec.Size, nil, time.Now()
		s.save(j)
		return
	}
	dl, err := s.downloader(settings)
	if err != nil { // the batch's caCert can't be read any more
		j.rec.State, j.rec.Error, j.rec.FinishedAt = store.StateFailed, err.Error(), time.Now()
		j.rec.Attempts++
		s.save(j)
		return
	}
	ctx, cancel := context.WithCancelCause(s.ctx)
	j.cancel = cancel
	j.rec.State = store.StateProbing
	j.rec.Attempts++
	j.baseRequests, j.baseSteals = j.rec.Requests, j.rec.Steals
	j.sampleAt, j.speed, j.connections = time.Time{}, 0, 0
	if j.rec.StartedAt.IsZero() {
		j.rec.StartedAt = time.Now()
	}
	s.save(j)
	s.active++
	s.batchActive[j.rec.BatchID]++

	req, withSecret := s.request(j, settings), j.rec.Credentials
	isStream := j.rec.Stream != nil || download.IsStream(j.rec.Item.URL, j.rec.Item.ContentType)
	s.running.Go(func() {
		var res download.Result
		var err error
		if !isStream {
			res, err = s.fetch(ctx, j, dl, req, settings, withSecret)
		}
		if isStream || errors.Is(err, download.ErrStream) && ctx.Err() == nil { // the probe found a playlist
			first := res.Requests
			res, err = s.fetchStream(ctx, j, dl, settings, withSecret)
			res.Requests += first
		}
		s.finish(j, ctx, res, err)
	})
}

// finish records how a download ended. A stopped download's state comes from the reason it was
// stopped; anything else is done or failed.
func (s *Scheduler) finish(j *job, ctx context.Context, res download.Result, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j.cancel = nil
	s.active--
	s.batchActive[j.rec.BatchID]--
	j.rec.Requests, j.rec.Steals = j.baseRequests+res.Requests, j.baseSteals+res.Steals
	defer s.notify()
	if s.dead {
		return
	}
	if j.forgotten {
		if err != nil {
			s.discard(j) // a download that finished anyway keeps its file
		}
		s.dispatch()
		return
	}

	now := time.Now()
	switch cause := context.Cause(ctx); {
	case err == nil:
		j.rec.State, j.rec.Path, j.rec.Size, j.rec.Received = store.StateDone, res.Path, res.Size, res.Size
		j.rec.Segments, j.rec.FinishedAt = nil, now
	case errors.Is(cause, errPaused):
		j.rec.State = store.StatePaused // the last checkpoint kept the segments
	case errors.Is(cause, errShutdown):
		j.rec.State = store.StateQueued // resumes at the next start
	case errors.Is(cause, errCanceled):
		s.discard(j)
		j.rec.State, j.rec.FinishedAt = store.StateCanceled, now
	default:
		var se *download.StatusError
		if errors.As(err, &se) {
			j.rec.HTTPStatus = se.Code
		}
		if s.shouldResolve(j, err) {
			j.rec.State, j.rec.Error = store.StateResolving, "" // dispatch starts the resolve
			break
		}
		j.rec.State, j.rec.Error, j.rec.FinishedAt = store.StateFailed, err.Error(), now
		if needsCookies(err) {
			j.rec.OpenSite = siteToOpen(j.rec.Item)
		}
	}
	s.save(j)
	s.dispatch()
}

// checkpoint saves a running download's progress. It is called from the download's goroutines.
func (s *Scheduler) checkpoint(j *job, cp download.Checkpoint) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !j.running() || j.forgotten {
		return
	}
	j.rec.Path, j.rec.Size, j.rec.Validator = cp.Path, cp.Size, cp.Validator
	j.rec.Received = cp.Received
	j.rec.Requests, j.rec.Steals = j.baseRequests+cp.Requests, j.baseSteals+cp.Steals
	j.rec.Segments = toStore(cp.Segments)
	j.rec.State = store.StateDownloading
	if cp.Verifying {
		j.rec.State = store.StateVerifying
	}
	s.save(j)
	s.notify()
}

// setWaiting moves a job between probing and waiting while its probe waits for the host's limits.
func (s *Scheduler) setWaiting(j *job, waiting bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	from, to := store.StateProbing, store.StateWaiting
	if !waiting {
		from, to = to, from
	}
	if j.running() && !j.forgotten && j.rec.State == from {
		j.rec.State = to
		s.save(j)
		s.notify()
	}
}

// discard deletes a job's unfinished bytes and forgets its progress: a file job's .part, a stream
// job's pieces. The finished file of a done job is never touched. Callers hold mu.
func (s *Scheduler) discard(j *job) {
	if j.rec.Path != "" {
		os.Remove(j.rec.Path + ".part")
	}
	removeParts(&j.rec)
	j.rec.Segments, j.rec.Received, j.rec.Validator = nil, 0, ""
}

// finishedOnDisk: the final file is there with the expected size and no .part is left, so only
// the "done" save was lost.
func finishedOnDisk(rec store.JobRecord) bool {
	if rec.Path == "" || rec.Size <= 0 {
		return false
	}
	fi, err := os.Stat(rec.Path)
	if err != nil || fi.Size() != rec.Size {
		return false
	}
	_, err = os.Stat(rec.Path + ".part")
	return errors.Is(err, os.ErrNotExist)
}

// downloader returns the shared Downloader for a batch's timeouts and TLS. A caCert file is read
// once, when the first job needs it. Callers hold mu.
func (s *Scheduler) downloader(b store.BatchSettings) (*download.Downloader, error) {
	t := b.Timeouts
	key := downloaderKey{timeouts: t, caCert: b.CACert, insecure: b.InsecureSkipVerify}
	if d, ok := s.downloaders[key]; ok {
		return d, nil
	}
	o := s.opts.Download
	o.InsecureSkipVerify = b.InsecureSkipVerify
	if b.CACert != "" {
		pool, err := download.LoadCA(b.CACert)
		if err != nil {
			return nil, fmt.Errorf("caCert: %w", err)
		}
		o.RootCAs = pool
	}
	o.ProgressEvery = cmp.Or(o.ProgressEvery, s.progressEvery/2) // publish spaces the events
	o.Bandwidth = s.bandwidth
	o.ConnectTimeout = time.Duration(t.Connect) * time.Second
	o.IdleTimeout = time.Duration(t.IdleRead) * time.Second
	d := download.New(o)
	s.downloaders[key] = d
	return d, nil
}

// batchSettings are b's settings, or the global defaults for a job whose batch record is gone.
func (s *Scheduler) batchSettings(b *store.BatchRecord) store.BatchSettings {
	if b == nil {
		return store.BatchSettings{Settings: s.settings}
	}
	return b.Settings
}

// lookup finds a job. Callers hold mu.
func (s *Scheduler) lookup(id string) (*job, error) {
	j, ok := s.jobs[id]
	if !ok {
		return nil, fmt.Errorf("job %s: %w", id, store.ErrNotFound)
	}
	return j, nil
}

func toStore(segs []download.SavedSegment) []store.Segment {
	out := make([]store.Segment, len(segs))
	for i, g := range segs {
		out[i] = store.Segment{Start: g.Start, Written: g.Written, End: g.End}
	}
	return slices.Clip(out)
}

func fromStore(segs []store.Segment) []download.SavedSegment {
	out := make([]download.SavedSegment, len(segs))
	for i, g := range segs {
		out[i] = download.SavedSegment{Start: g.Start, Written: g.Written, End: g.End}
	}
	return out
}
