// SPDX-License-Identifier: GPL-3.0-or-later

// Package download fetches one file over HTTP the way the browser asked for it. It replays the
// browser's headers, probes whether the server supports Range, picks a safe file name, writes
// name.part, and renames it to the final name only after the size and hash check out.
package download

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/ratelimit"
)

// Request is one file to fetch.
type Request struct {
	URL string
	// Header is replayed on every request. The caller has already chosen the Cookie or
	// Authorization for it (spec contract 2); headers this package must set itself are dropped.
	Header      http.Header
	Dir         string // final folder, created if missing
	FileName    string // the item's fileName; empty lets the server or the URL name the file
	ContentType string // what the browser saw; only used to pick an extension
	// PickDir, if set, chooses the final folder instead of Dir once the file's name is known, from
	// that name and the content type the server sent. Not asked for a resume whose .part is there.
	PickDir func(name, servedType string) string

	ExpectSize   int64  // 0 means unknown
	ExpectSHA256 string // hex; empty means don't check

	// Settings (spec contract 3). They are used as given: the defaults live in the settings store.
	Connections int   // parallel Range connections; 0 or 1 means one
	MinPartSize int64 // no part smaller than this; 0 means no minimum
	Retries     int   // per segment; each retry resumes from the last byte written

	DynamicSplit bool  // idle connections take over the rest of slow ones; false is the POC's fixed split
	SplitFloor   int64 // no steal creates a piece smaller than this; 0 means 128 KiB

	// Resume continues an earlier, interrupted Get of this file from its last checkpoint.
	Resume *Resume
	// KeepPart keeps the .part file when the download stops without finishing (canceled, or the
	// network failed), so a later Get can resume it. Without it, a failure leaves nothing behind.
	// Bytes that failed the size or hash check are deleted either way.
	KeepPart bool
	// Limiter, if set, paces every request of this download: the probe, the parts, their retries
	// and steals (spec contract 3).
	Limiter Limiter
	// OnCheckpoint, if set, receives the download's progress: once the file name is reserved,
	// every Options.CheckpointEvery, when the workers stop, and just before verifying. It is
	// called from the download's goroutines, one call at a time.
	OnCheckpoint func(Checkpoint)
	// OnProgress, if set, hears how the download is going every Options.ProgressEvery, for
	// showing (checkpoints are for saving). It is called from the download's goroutines, one
	// call at a time, and must return quickly.
	OnProgress func(Progress)
}

// Limiter paces requests to a host. Wait blocks until a request may start; giveBack frees the
// slot if the caller then decides not to send after all.
type Limiter interface {
	Wait(ctx context.Context) (giveBack func(), err error)
}

// pace waits for l before a request. No limiter means no wait.
func pace(ctx context.Context, l Limiter) (giveBack func(), err error) {
	if l == nil {
		return func() {}, nil
	}
	return l.Wait(ctx)
}

// Checkpoint is what a caller saves to resume a download later.
type Checkpoint struct {
	Path      string // the final file; the bytes are in Path + ".part" until it is done
	Size      int64  // -1 when the server didn't say
	Validator string // the If-Range value: a strong ETag or Last-Modified
	Received  int64
	Segments  []SavedSegment // unfinished ranges; empty when the download can't resume (no Range)
	Verifying bool           // every byte is in; the size and hash are being checked
	Requests  int            // sent so far, the probe included
	Steals    int
}

// Resume is a saved Checkpoint to continue from.
type Resume struct {
	Path      string
	Size      int64
	Validator string
	Segments  []SavedSegment
}

// Result describes a finished download. After a failure only Requests and Steals are set.
type Result struct {
	Path     string
	Size     int64
	Requests int // every request sent, the probe and retries included
	Steals   int // dynamic-split steals; each one cost an extra request
}

// Options are the HTTP timeouts. Zero values get the spec defaults.
type Options struct {
	ConnectTimeout time.Duration // TCP connect and TLS handshake; default 15 s
	IdleTimeout    time.Duration // no bytes for this long fails the request; default 30 s
	RetryDelay     time.Duration // first retry waits this long, then 2×, 4×…; default 1 s
	// CheckpointEvery is how often OnCheckpoint hears about progress; default 5 s (spec contract 5).
	// After a hard kill, at most this much download time is repeated.
	CheckpointEvery time.Duration
	// ProgressEvery is how often OnProgress hears about progress; default 500 ms.
	ProgressEvery time.Duration

	// TLS, per batch (spec contract 3). RootCAs adds trusted CAs on top of the system's (LoadCA);
	// InsecureSkipVerify accepts any certificate. Both nil/false: normal verification.
	RootCAs            *x509.CertPool
	InsecureSkipVerify bool

	// Bandwidth is the engine's global speed limit (spec v2 contract 10), shared by every
	// Downloader: every body read takes its bytes from it. Nil: no limit.
	Bandwidth *ratelimit.Limiter
}

// StatusError is a reply the downloader can't use, such as 403 or 404.
type StatusError struct {
	Code   int
	Status string // "403 Forbidden"
	// Challenge: the site's bot check answered (Cloudflare's "Cf-Mitigated: challenge"). Only a
	// browser gets past it, and asking again gets the same answer.
	Challenge bool
}

func (e *StatusError) Error() string {
	if e.Challenge {
		return "server answered " + e.Status + ": the site's bot check (Cloudflare) blocks programs; " +
			"the link only works in a browser (or capture the media file's own address there)"
	}
	return "server answered " + e.Status
}

// newStatusError describes a reply we can't use.
func newStatusError(resp *http.Response) *StatusError {
	return &StatusError{Code: resp.StatusCode, Status: resp.Status,
		Challenge: strings.EqualFold(resp.Header.Get("Cf-Mitigated"), "challenge")}
}

// ErrStream: the URL is an HLS playlist or a DASH manifest, not a media file. Get refuses it before
// sending anything; the scheduler downloads it as a stream job instead (spec v2 contract 9).
var ErrStream = errors.New("a streaming playlist (HLS or DASH), not a media file")

// ErrWebPage: the link answers with a web page, not a media file: the page that shows a video,
// a login page, an error page. Saving it as the file would look like a success.
var ErrWebPage = errors.New("the link is a web page (text/html), not a media file; use the address of the file itself")

// isWebPage: an HTML reply, which a media downloader never wants.
func isWebPage(contentType string) bool {
	t := mediaType(contentType)
	return t == "text/html" || t == "application/xhtml+xml"
}

// verifyError: the bytes are wrong (size or hash), so they are never kept for a resume.
type verifyError struct{ err error }

func (e *verifyError) Error() string { return e.err.Error() }
func (e *verifyError) Unwrap() error { return e.err }

// maxRestarts is how often a job starts over because the file changed on the server.
const maxRestarts = 2

// Downloader holds the HTTP client. It is safe for concurrent use.
type Downloader struct {
	client          *http.Client
	bandwidth       *ratelimit.Limiter
	idle            time.Duration
	retryDelay      time.Duration
	checkpointEvery time.Duration
	progressEvery   time.Duration
}

// New returns a Downloader with its own connection pool.
func New(o Options) *Downloader {
	connect := cmp.Or(o.ConnectTimeout, 15*time.Second)
	idle := cmp.Or(o.IdleTimeout, 30*time.Second)
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: connect, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   connect,
		ResponseHeaderTimeout: idle,
		DisableCompression:    true, // Range offsets count raw bytes; a gzipped reply would shift them
		ForceAttemptHTTP2:     true,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSClientConfig:       tlsConfig(o),
	}
	return &Downloader{
		client: &http.Client{Transport: transport}, idle: idle,
		retryDelay:      cmp.Or(o.RetryDelay, time.Second),
		checkpointEvery: cmp.Or(o.CheckpointEvery, 5*time.Second),
		progressEvery:   cmp.Or(o.ProgressEvery, 500*time.Millisecond),
		bandwidth:       o.Bandwidth,
	}
}

// Get downloads req. On a failure it removes its .part file (unless req.KeepPart allows a resume),
// so a failed job leaves nothing behind.
func (d *Downloader) Get(ctx context.Context, req Request) (Result, error) {
	host := hostOf(req.URL)
	if IsStream(req.URL, req.ContentType) {
		return Result{}, ErrStream
	}
	header := replayHeader(req.Header)
	ctx, st := withStats(ctx)
	failed := func(steals int, err error) (Result, error) {
		return Result{Requests: int(st.requests.Load()), Steals: steals}, err
	}

	p, err := d.probe(ctx, req.URL, header, req.Limiter)
	if err != nil {
		return failed(0, fmt.Errorf("probe %s: %w", host, contextErr(ctx, err)))
	}
	if IsStream("", p.contentType) {
		p.close()
		return failed(0, ErrStream)
	}
	if isWebPage(p.contentType) {
		p.close()
		return failed(0, fmt.Errorf("probe %s: %w", host, ErrWebPage))
	}

	final, f, saved, err := openPart(req, p)
	if err != nil {
		p.close()
		return failed(0, err)
	}
	part := f.Name()
	report := func(cp Checkpoint) {
		if req.OnCheckpoint != nil {
			cp.Path, cp.Requests = final, int(st.requests.Load())
			req.OnCheckpoint(cp)
		}
	}
	report(Checkpoint{Size: p.total, Validator: p.validator()})

	out, err := d.fetchAll(ctx, req, header, p, f, saved, report)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		err = fmt.Errorf("download %s: %w", host, contextErr(ctx, err))
	} else {
		report(Checkpoint{Size: out.total, Validator: out.validator, Received: out.written, Verifying: true, Steals: out.steals})
		if err = verify(part, out.written, out.total, req); err != nil {
			err = &verifyError{err}
		}
	}
	if err == nil {
		err = os.Rename(part, final)
	}
	if err != nil {
		var bad *verifyError
		resumable := out.ranges && !errors.As(err, &bad) && !errors.Is(err, errFileChanged)
		if !req.KeepPart || !resumable {
			os.Remove(part)
		}
		return failed(out.steals, err)
	}
	return Result{Path: final, Size: out.written, Requests: int(st.requests.Load()), Steals: out.steals}, nil
}

// openPart returns the final path and its open .part file. A resume reuses the saved name.
// When that .part is still there and the server still has the same file (same size and
// validator), it also returns the segments to continue from; otherwise the file starts over.
// A server that sends no validator at all is trusted on size alone.
func openPart(req Request, p *probeResult) (final string, f *os.File, saved []SavedSegment, err error) {
	if r := req.Resume; r != nil && r.Path != "" {
		f, err := os.OpenFile(r.Path+".part", os.O_RDWR, 0)
		if err == nil {
			if p.ranges && p.total == r.Size && p.validator() == r.Validator {
				return r.Path, f, r.Segments, nil
			}
			if err := f.Truncate(0); err != nil {
				f.Close()
				return "", nil, nil, err
			}
			return r.Path, f, nil, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", nil, nil, err
		}
		// The .part is gone (deleted by hand?): download it afresh, choosing the name again.
	}
	name := chooseName(req.FileName, p.disposition, req.URL, req.ContentType, p.contentType)
	dir := req.Dir
	if req.PickDir != nil {
		dir = req.PickDir(name, p.contentType)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", nil, nil, err
	}
	final, f, err = reserve(dir, name)
	return final, f, nil, err
}

// outcome is what fetchAll reports about its last attempt: the bytes written, the size and
// validator its probe gave (size -1 if unknown), and whether Range worked, which decides whether
// the .part can be resumed. Steals add up over every attempt.
type outcome struct {
	written, total int64
	validator      string
	steals         int
	ranges         bool
}

// fetchAll writes the file into f, continuing from saved when it isn't empty. When the file
// changes on the server mid-download, it empties f, probes again and starts over, at most
// maxRestarts times.
func (d *Downloader) fetchAll(ctx context.Context, req Request, header http.Header, p *probeResult, f *os.File,
	saved []SavedSegment, report func(Checkpoint)) (outcome, error) {
	st := statsOf(ctx)
	before := 0 // steals of earlier attempts
	for restart := 0; ; restart++ {
		out := outcome{total: p.total, validator: p.validator(), ranges: p.ranges, steals: before}
		var r reporter
		r.checkpoint = func(received int64, segs []SavedSegment, steals int) {
			report(Checkpoint{Size: out.total, Validator: out.validator, Received: received, Segments: segs, Steals: before + steals})
		}
		if req.OnProgress != nil {
			r.live = func(received int64, steals int) {
				req.OnProgress(Progress{Received: received, Size: out.total, Connections: int(st.open.Load()),
					Requests: int(st.requests.Load()), Steals: before + steals})
			}
		}
		var err error
		if p.ranges {
			var steals int
			out.written, steals, err = d.multi(ctx, req, header, p, f, saved, r)
			out.steals += steals
		} else {
			out.written, err = d.single(ctx, req.URL, header, req.Limiter, p, f, r.live)
		}
		if !errors.Is(err, errFileChanged) {
			return out, err
		}
		before = out.steals
		if restart == maxRestarts {
			return out, fmt.Errorf("%w %d times while downloading; giving up", errFileChanged, restart+1)
		}
		saved = nil
		if err := f.Truncate(0); err != nil {
			return outcome{}, &writeError{err}
		}
		if p, err = d.probe(ctx, req.URL, header, req.Limiter); err != nil {
			return outcome{}, err
		}
	}
}

// verify checks the finished .part file against what the server announced and what the list expects.
func verify(path string, written, total int64, req Request) error {
	if total >= 0 && written != total {
		return fmt.Errorf("size is %d bytes, but the server announced %d", written, total)
	}
	if req.ExpectSize > 0 && written != req.ExpectSize {
		return fmt.Errorf("size is %d bytes, but the list expects %d", written, req.ExpectSize)
	}
	if req.ExpectSHA256 == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, req.ExpectSHA256) {
		return fmt.Errorf("SHA-256 is %s, but the list expects %s", got, strings.ToLower(req.ExpectSHA256))
	}
	return nil
}

// managedHeaders are set by the HTTP client or by this package. A copy from the browser would
// describe the browser's connection (Host, Content-Length), ask for the wrong bytes (Range,
// If-Range), or let the server compress the reply (Accept-Encoding). listformat drops the same list
// with a warning; dropping them here too keeps every caller safe.
var managedHeaders = []string{
	"Host", "Connection", "Content-Length", "Range", "If-Range", "Accept-Encoding",
	"Transfer-Encoding", "Te", "Upgrade", "Keep-Alive", "Proxy-Connection",
}

func replayHeader(h http.Header) http.Header {
	out := h.Clone()
	if out == nil {
		out = http.Header{}
	}
	for _, name := range managedHeaders {
		out.Del(name)
	}
	return out
}

// IsStream reports an HLS playlist or a DASH manifest, by URL extension or content type.
func IsStream(rawURL, contentType string) bool {
	if u, err := url.Parse(rawURL); err == nil && rawURL != "" {
		if ext := strings.ToLower(pathExt(u.Path)); ext == ".m3u8" || ext == ".mpd" {
			return true
		}
	}
	t := mediaType(contentType)
	return strings.Contains(t, "mpegurl") || t == "application/dash+xml"
}

// hostOf gives the host for error messages. Never the full URL: signed URLs carry secrets.
func hostOf(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		return u.Host
	}
	return "server"
}

// contextErr prefers the caller's reason (canceled, deadline) over the transport's wording of it.
func contextErr(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return err
}
