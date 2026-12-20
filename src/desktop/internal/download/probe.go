// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// probeResult is what the first request taught us about the file.
type probeResult struct {
	total  int64 // size in bytes, or -1 when the server didn't say
	ranges bool  // the server answered 206 with a total, so later requests may ask for any byte range

	contentType, disposition string
	etag, lastModified       string // validators for If-Range on part requests

	body io.ReadCloser // after a 200: the whole file is already on its way, so it is streamed, not asked for again
}

// validator is the If-Range value: the ETag when it is strong, else Last-Modified. A weak ETag
// (W/"…") isn't allowed in If-Range, and a server would answer 200 every time.
func (p *probeResult) validator() string {
	if p.etag != "" && !strings.HasPrefix(p.etag, "W/") {
		return p.etag
	}
	return p.lastModified
}

func (p *probeResult) close() {
	if p.body != nil {
		p.body.Close()
		p.body = nil
	}
}

// probe asks for the first byte only (Range: bytes=0-0).
//   - 206 with "Content-Range: bytes 0-0/TOTAL": Range works and the size is known.
//   - 200: the server ignores Range and is sending the whole file; keep that response.
//   - 416: there is no byte 0, so the file is empty; the download asks once without Range.
func (d *Downloader) probe(ctx context.Context, url string, header http.Header, lim Limiter) (*probeResult, error) {
	if _, err := pace(ctx, lim); err != nil {
		return nil, err
	}
	resp, err := d.send(ctx, url, header, "bytes=0-0")
	if err != nil {
		return nil, err
	}
	p := &probeResult{
		total:        -1,
		contentType:  resp.Header.Get("Content-Type"),
		disposition:  resp.Header.Get("Content-Disposition"),
		etag:         resp.Header.Get("ETag"),
		lastModified: resp.Header.Get("Last-Modified"),
	}
	switch resp.StatusCode {
	case http.StatusPartialContent:
		discard(resp.Body)
		start, total, ok := parseContentRange(resp.Header.Get("Content-Range"))
		if !ok || start != 0 {
			return nil, fmt.Errorf("asked for bytes=0-0 but got Content-Range %q", resp.Header.Get("Content-Range"))
		}
		if total >= 0 {
			p.total, p.ranges = total, true
		}
	case http.StatusOK:
		p.total = resp.ContentLength // -1 when the reply is chunked
		p.body = resp.Body
	case http.StatusRequestedRangeNotSatisfiable:
		discard(resp.Body)
	default:
		discard(resp.Body)
		return nil, newStatusError(resp)
	}
	return p, nil
}

// send makes one GET with the replayed headers and, when rangeValue isn't empty, a Range header.
// The response body fails with "no data for …" when the server goes quiet for the idle timeout.
func (d *Downloader) send(ctx context.Context, url string, header http.Header, rangeValue string) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		cancel(nil)
		return nil, err
	}
	req.Header = header.Clone()
	if rangeValue != "" {
		req.Header.Set("Range", rangeValue)
	}
	st := statsOf(ctx)
	st.requests.Add(1) // counted when sent, so a request that fails to connect counts too
	resp, err := d.client.Do(req)
	if err != nil {
		cancel(nil)
		return nil, withoutURL(err)
	}
	st.open.Add(1)
	body := newIdleBody(ctx, resp.Body, d.idle, cancel)
	body.onClose = func() { st.open.Add(-1) }
	resp.Body = body
	if d.bandwidth != nil {
		// Every body this package reads passes here (files, parts, pieces, playlists, keys), so the
		// global speed limit sits under all of them (spec v2 contract 10).
		resp.Body = limitedBody{Reader: d.bandwidth.Reader(ctx, body), Closer: body}
	}
	return resp, nil
}

// limitedBody is a body read through the speed limit.
type limitedBody struct {
	io.Reader
	io.Closer
}

// idleBody cancels its request when no bytes arrive for timeout. A plain client timeout would
// limit the whole download, which is wrong for a large file on a slow but steady connection.
type idleBody struct {
	ctx     context.Context
	body    io.ReadCloser
	timer   *time.Timer
	timeout time.Duration
	cancel  context.CancelCauseFunc
	onClose func() // runs once, on the first Close
	closed  sync.Once
}

type idleError struct{ timeout time.Duration }

func (e *idleError) Error() string { return fmt.Sprintf("no data for %v", e.timeout) }

func newIdleBody(ctx context.Context, body io.ReadCloser, timeout time.Duration, cancel context.CancelCauseFunc) *idleBody {
	b := &idleBody{ctx: ctx, body: body, timeout: timeout, cancel: cancel}
	b.timer = time.AfterFunc(timeout, func() { cancel(&idleError{timeout}) })
	return b
}

func (b *idleBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	if n > 0 {
		b.timer.Reset(b.timeout)
	}
	if err != nil && err != io.EOF {
		if cause, ok := context.Cause(b.ctx).(*idleError); ok {
			err = cause // say why the transport gave up, instead of a bare "context canceled"
		}
	}
	return n, err
}

func (b *idleBody) Close() error {
	b.timer.Stop()
	err := b.body.Close()
	b.cancel(nil)
	if b.onClose != nil {
		b.closed.Do(b.onClose)
	}
	return err
}

// discard reads a little of a body we don't need, so its connection can be reused, and closes it.
func discard(body io.ReadCloser) {
	io.CopyN(io.Discard, body, 4096)
	body.Close()
}

// statusError checks that a reply is the status we asked for.
func statusError(resp *http.Response, want int) error {
	if resp.StatusCode == want {
		return nil
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return fmt.Errorf("expected %d %s, got %s", want, http.StatusText(want), resp.Status)
	}
	return newStatusError(resp)
}

var contentRangeRE = regexp.MustCompile(`^bytes (\d+)-(\d+)/(\d+|\*)$`)

// parseContentRange reads "bytes START-END/TOTAL". total is -1 for "/*" (size unknown).
func parseContentRange(s string) (start, total int64, ok bool) {
	m := contentRangeRE.FindStringSubmatch(s)
	if m == nil {
		return 0, 0, false
	}
	start, _ = strconv.ParseInt(m[1], 10, 64)
	total = -1
	if m[3] != "*" {
		total, _ = strconv.ParseInt(m[3], 10, 64)
	}
	return start, total, true
}
