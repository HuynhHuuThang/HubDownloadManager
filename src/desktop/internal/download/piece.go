// SPDX-License-Identifier: GPL-3.0-or-later

package download

// The two requests a stream job makes (spec v2 contract 9), on the same client, timeouts, pacing
// and retries as Get:
//
//   - Fetch: a playlist, a manifest or a key, read whole into memory;
//   - Piece: one piece of the video into a file of its own. A piece is small (a few seconds of
//     video), so there is no probe and no splitting; a reply cut short continues with a Range
//     request from the last byte written, now or after a restart.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
)

// FetchRequest is a small resource to read whole.
type FetchRequest struct {
	URL     string
	Header  http.Header // replayed like Request.Header
	Limiter Limiter
	Max     int64 // fail beyond this many bytes
	Retries int
}

// Fetched is what Fetch read.
type Fetched struct {
	Data        []byte
	URL         string // after redirects: relative URIs in a playlist resolve against this
	ContentType string
	Requests    int
}

// Fetch reads a small resource whole. Network errors and 5xx are retried like a segment's.
func (d *Downloader) Fetch(ctx context.Context, req FetchRequest) (Fetched, error) {
	header := replayHeader(req.Header)
	requests := 0
	for attempt := 0; ; attempt++ {
		f, err := d.fetchOnce(ctx, req, header)
		requests++
		f.Requests = requests
		if err == nil {
			return f, nil
		}
		if err = contextErr(ctx, err); ctx.Err() != nil || !retryable(err) || attempt >= req.Retries {
			return f, fmt.Errorf("%s: %w", hostOf(req.URL), err)
		}
		if err := sleep(ctx, backoff(d.retryDelay, attempt+1)); err != nil {
			return f, err
		}
	}
}

func (d *Downloader) fetchOnce(ctx context.Context, req FetchRequest, header http.Header) (Fetched, error) {
	if _, err := pace(ctx, req.Limiter); err != nil {
		return Fetched{}, err
	}
	resp, err := d.send(ctx, req.URL, header, "")
	if err != nil {
		return Fetched{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Fetched{}, newStatusError(resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, req.Max+1))
	if err != nil {
		return Fetched{}, err
	}
	if int64(len(data)) > req.Max {
		return Fetched{}, &tooBigError{req.Max}
	}
	return Fetched{Data: data, URL: resp.Request.URL.String(), ContentType: resp.Header.Get("Content-Type")}, nil
}

// tooBigError: asking again would get the same too-big reply.
type tooBigError struct{ max int64 }

func (e *tooBigError) Error() string { return fmt.Sprintf("bigger than %d bytes", e.max) }

// PieceRequest is one piece of a stream.
type PieceRequest struct {
	URL     string
	Header  http.Header // replayed like Request.Header
	Offset  int64       // the piece is Length bytes from Offset of the resource…
	Length  int64       // …or, when Length is -1, the whole resource
	Path    string      // the finished piece; its bytes arrive in Path + ".part"
	Retries int         // failures in a row without a new byte; a reply that brought bytes resets the count
	Limiter Limiter
	OnBytes func(n int64) // n more bytes written (n is negative when a .part starts over)
}

// Piece downloads one piece to req.Path. A .part left by an earlier try is continued from its
// end; the piece is renamed to req.Path only once it is complete. It returns how many requests it
// sent. A failed piece keeps its .part, so the next try continues it.
func (d *Downloader) Piece(ctx context.Context, req PieceRequest) (requests int, err error) {
	f, err := os.OpenFile(req.Path+".part", os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return 0, &writeError{err}
	}
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	fi, err := f.Stat()
	if err != nil {
		return 0, &writeError{err}
	}
	p := &piece{d: d, req: req, f: f, header: replayHeader(req.Header), written: fi.Size()}
	if req.Length >= 0 && p.written > req.Length {
		if err := p.restart(); err != nil {
			return 0, err
		}
	}
	for failures := 0; !p.complete(); {
		before := p.written
		err := p.downloadOnce(ctx)
		requests++
		switch {
		case err == nil:
		case ctx.Err() != nil:
			return requests, contextErr(ctx, err)
		case !retryable(err) || p.written == before && failures >= req.Retries:
			return requests, err
		default:
			if p.written > before {
				failures = 0 // it made progress: a flaky link, not a dead one
			} else {
				failures++
			}
			if err := sleep(ctx, backoff(d.retryDelay, failures+1)); err != nil {
				return requests, err
			}
		}
	}
	if err := f.Close(); err != nil {
		return requests, &writeError{err}
	}
	f = nil
	if err := os.Rename(req.Path+".part", req.Path); err != nil {
		return requests, &writeError{err}
	}
	return requests, nil
}

type piece struct {
	d       *Downloader
	req     PieceRequest
	f       *os.File
	header  http.Header
	written int64
	ended   bool // a whole-resource piece got its last byte
}

func (p *piece) complete() bool {
	if p.req.Length >= 0 {
		return p.written == p.req.Length
	}
	return p.ended
}

// restart empties the .part: the server sent the whole resource instead of the rest of it.
func (p *piece) restart() error {
	if err := p.f.Truncate(0); err != nil {
		return &writeError{err}
	}
	if p.req.OnBytes != nil && p.written > 0 {
		p.req.OnBytes(-p.written)
	}
	p.written = 0
	return nil
}

// downloadOnce sends one request for the bytes still missing and writes what arrives.
func (p *piece) downloadOnce(ctx context.Context) error {
	if _, err := pace(ctx, p.req.Limiter); err != nil {
		return err
	}
	from, rangeValue := p.written, ""
	switch {
	case p.req.Length >= 0:
		from = p.req.Offset + p.written
		rangeValue = fmt.Sprintf("bytes=%d-%d", from, p.req.Offset+p.req.Length-1)
	case p.written > 0:
		rangeValue = fmt.Sprintf("bytes=%d-", p.written)
	}
	resp, err := p.d.send(ctx, p.req.URL, p.header, rangeValue)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusPartialContent:
		if start, _, ok := parseContentRange(resp.Header.Get("Content-Range")); !ok || start != from {
			return fmt.Errorf("asked for %s but got Content-Range %q", rangeValue, resp.Header.Get("Content-Range"))
		}
	case resp.StatusCode == http.StatusOK && rangeValue == "":
	case resp.StatusCode == http.StatusOK && p.req.Length < 0:
		if err := p.restart(); err != nil { // the server ignored Range: take the whole piece again
			return err
		}
	case resp.StatusCode == http.StatusOK:
		return fmt.Errorf("%w for %s", errIgnoredRange, rangeValue)
	default:
		return newStatusError(resp)
	}
	if isWebPage(resp.Header.Get("Content-Type")) {
		return ErrWebPage // a login or error page where a piece of video should be
	}
	if _, err := p.f.Seek(p.written, io.SeekStart); err != nil {
		return &writeError{err}
	}
	buf := make([]byte, copyBuffer)
	for {
		n, rerr := resp.Body.Read(buf)
		if p.req.Length >= 0 {
			n = int(min(int64(n), p.req.Length-p.written)) // never past the piece's end
		}
		if n > 0 {
			if _, err := p.f.Write(buf[:n]); err != nil {
				return &writeError{err}
			}
			p.written += int64(n)
			if p.req.OnBytes != nil {
				p.req.OnBytes(int64(n))
			}
		}
		switch {
		case p.complete():
			return nil
		case errors.Is(rerr, io.EOF):
			if p.req.Length >= 0 {
				return io.ErrUnexpectedEOF // the reply ended before the piece did
			}
			p.ended = true // Go checks a reply against its Content-Length; a short one is an error, not EOF
			return nil
		case rerr != nil:
			return rerr
		}
	}
}
