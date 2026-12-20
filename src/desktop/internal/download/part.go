// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"time"
)

const maxBackoff = time.Minute

var (
	// errFileChanged: a request sent If-Range and got 200, so the server has a different version now.
	// Mixing bytes from two versions would make a corrupt file, so the job restarts from zero.
	errFileChanged = errors.New("the file changed on the server")
	// errIgnoredRange: a request got 200 without If-Range. Asking again won't help.
	errIgnoredRange = errors.New("server ignored Range")
)

// writeError is a disk error. Retrying the network can't fix a full disk.
type writeError struct{ err error }

func (e *writeError) Error() string { return "write file: " + e.err.Error() }
func (e *writeError) Unwrap() error { return e.err }

// fetch makes one request for the unclaimed bytes of s and writes what arrives, chunk by chunk:
// claim (with the lock), WriteAt (without it), commit (with it). It returns the bytes it wrote and
// whether s is done. A steal can move the end of s down while the reply is running; claim then
// reports the last chunk, and fetch closes the reply and discards the rest.
func (j *job) fetch(ctx context.Context, s *segment) (written int64, done bool, err error) {
	from, to := j.sg.want(s)
	header := j.header
	if j.validator != "" {
		header = header.Clone()
		header.Set("If-Range", j.validator)
	}
	resp, err := j.d.send(ctx, j.req.URL, header, fmt.Sprintf("bytes=%d-%d", from, to))
	if err != nil {
		return 0, false, err
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusOK && j.validator != "":
		return 0, false, errFileChanged
	case resp.StatusCode == http.StatusOK:
		return 0, false, fmt.Errorf("%w for bytes %d-%d", errIgnoredRange, from, to)
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		return 0, false, errFileChanged // the file got shorter than the probe said
	case resp.StatusCode != http.StatusPartialContent:
		return 0, false, newStatusError(resp)
	}
	if start, _, ok := parseContentRange(resp.Header.Get("Content-Range")); !ok || start != from {
		// Writing these bytes at offset `from` would silently corrupt the file.
		return 0, false, fmt.Errorf("asked for bytes %d-%d but got Content-Range %q", from, to, resp.Header.Get("Content-Range"))
	}

	buf := make([]byte, copyBuffer)
	for {
		m, rerr := resp.Body.Read(buf)
		if m > 0 {
			offset, keep, last := j.sg.claim(s, int64(m))
			if offset != from+written {
				return written, false, fmt.Errorf("internal error: claimed byte %d, reply is at %d", offset, from+written)
			}
			if _, werr := j.f.WriteAt(buf[:keep], offset); werr != nil {
				return written, false, &writeError{werr} // claimed, not committed: release makes it unclaimed again
			}
			j.sg.commit(s, offset+keep)
			written += keep
			if last {
				// When this was the reply's last byte, Go has already seen its end (it returns
				// io.EOF with the final bytes of a body whose length is known), so the connection
				// goes back to the pool. A victim whose end moved down closes its connection here:
				// it doesn't want the rest of the reply.
				return written, true, nil
			}
		}
		if rerr == io.EOF {
			return written, false, nil
		}
		if rerr != nil {
			return written, false, rerr
		}
	}
}

// retryable reports whether asking again could help.
func retryable(err error) bool {
	var se *StatusError
	var we *writeError
	var big *tooBigError
	switch {
	case errors.Is(err, errFileChanged), errors.Is(err, errIgnoredRange), errors.As(err, &we), certificateError(err),
		errors.Is(err, ErrWebPage), errors.As(err, &big):
		return false
	case errors.As(err, &se):
		return !se.Challenge && (se.Code == http.StatusRequestTimeout || se.Code == http.StatusTooManyRequests || se.Code >= 500)
	}
	return true // timeouts, resets, replies cut short
}

// busy reports a server that limits connections (design section 7).
func busy(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && !se.Challenge && (se.Code == http.StatusTooManyRequests || se.Code == http.StatusServiceUnavailable)
}

// backoff is base, 2×base, 4×base… for attempts 1, 2, 3…, capped at maxBackoff, with ±25 % jitter
// so segments that failed together don't all retry at the same instant.
func backoff(base time.Duration, attempt int) time.Duration {
	d := base
	for i := 1; i < attempt && d < maxBackoff; i++ {
		d *= 2
	}
	d = min(d, maxBackoff)
	return time.Duration(float64(d) * (0.75 + rand.Float64()*0.5))
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}
