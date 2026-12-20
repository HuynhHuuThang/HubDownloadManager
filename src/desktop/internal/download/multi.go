// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
)

const (
	maxConnections    = 16         // the spec's upper limit for connectionsPerFile
	defaultSplitFloor = 128 * 1024 // used when Request.SplitFloor is 0
	maxRounds         = 10         // see job.run
)

// Range is a span of bytes. End is inclusive, like the HTTP Range header.
type Range struct{ Start, End int64 }

// split returns ranges covering 0..total-1, one per connection.
// Every part but the last has the same size, so progress looks even.
func split(total int64, parts int) []Range {
	size := (total + int64(parts) - 1) / int64(parts) // divide, rounding up
	var ranges []Range
	for start := int64(0); start < total; start += size {
		ranges = append(ranges, Range{Start: start, End: min(start+size, total) - 1})
	}
	return ranges
}

// partCount is min(connections, total/minPart), and at least 1. No part is ever empty.
func partCount(total int64, connections int, minPart int64) int {
	n := int64(min(max(connections, 1), maxConnections))
	if minPart > 0 {
		n = min(n, max(total/minPart, 1))
	}
	return int(min(n, max(total, 1)))
}

// multi downloads a file whose size is known and whose server supports Range. It reserves the
// full size, then workers take segments from the segmenter and write them at their own offsets
// with WriteAt (writes at different offsets of one *os.File are safe at the same time). With saved
// segments it continues from them instead of starting at byte 0.
//
// r.checkpoint hears the bytes on disk and the unfinished segments every checkpointEvery, and once
// more when the workers stop, whatever stopped them; r.live, when set, hears the bytes every
// progressEvery. It returns the bytes written and the steals.
func (d *Downloader) multi(ctx context.Context, req Request, header http.Header, p *probeResult, f *os.File,
	saved []SavedSegment, r reporter) (int64, int, error) {
	if err := f.Truncate(p.total); err != nil { // keeps the bytes already there when resuming
		return 0, 0, &writeError{err}
	}
	n := partCount(p.total, req.Connections, req.MinPartSize)
	floor := cmp.Or(req.SplitFloor, defaultSplitFloor)
	sg := newSegmenter(p.total, n, floor, req.DynamicSplit)
	if len(saved) > 0 {
		// A checkpoint that doesn't fit the file is ignored: starting over beats trusting it.
		if restored, err := restoreSegmenter(p.total, floor, req.DynamicSplit, saved); err == nil {
			sg = restored
		}
	}
	j := &job{d: d, req: req, header: header, validator: p.validator(), f: f, floor: floor, sg: sg}
	j.target.Store(int32(n))

	// One ticker for both: with live progress it ticks every progressEvery, and every k-th tick
	// is also a checkpoint. Counting ticks, rather than comparing times, can't skip a checkpoint
	// when one tick runs a little late.
	tick, k, n := d.checkpointEvery, 1, 0
	if r.live != nil && d.progressEvery < tick {
		tick, k = d.progressEvery, max(1, int((d.checkpointEvery+d.progressEvery/2)/d.progressEvery))
	}
	stop := every(tick, func() {
		if n++; n%k == 0 {
			r.checkpoint(sg.progress(), sg.snapshot(), sg.stealCount())
		}
		if r.live != nil {
			r.live(sg.progress(), sg.stealCount())
		}
	})
	err := j.run(ctx)
	stop() // so the report below is the last one
	r.checkpoint(sg.progress(), sg.snapshot(), sg.stealCount())
	return sg.progress(), sg.stealCount(), err
}

// job is one multi-connection download in progress.
type job struct {
	d         *Downloader
	req       Request
	header    http.Header
	validator string // If-Range value from the probe
	f         *os.File
	sg        *segmenter
	floor     int64 // splitFloor: also how much a request must deliver to reset its segment's retries

	target atomic.Int32 // workers allowed; a 429 or 503 lowers it, never below 1
	live   atomic.Int32 // workers running now
}

// run starts the workers and waits for them. The first worker to fail for good cancels the
// others, and its error is returned.
//
// One round normally finishes the file. But a worker can release a segment just after the
// others found nothing to take and exited; then nobody is left to pick it up. run notices that
// the file isn't finished and starts another round.
func (j *job) run(ctx context.Context) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	for round := 0; !j.sg.finished(); round++ {
		if round == maxRounds {
			return fmt.Errorf("segments still unfinished after %d rounds of workers", maxRounds)
		}
		n := int(j.target.Load())
		j.live.Store(int32(n))
		var wg sync.WaitGroup
		for range n {
			wg.Go(func() {
				if err := j.worker(ctx); err != nil {
					cancel(err) // only the first cause is kept; the workers it stops report "canceled"
				}
			})
		}
		wg.Wait()
		if err := context.Cause(ctx); err != nil {
			return err
		}
	}
	return nil
}

// worker is the design's section 6 loop: take a segment, download it, repeat. It exits when there
// is nothing worth taking, or when the server limits connections and other workers remain.
func (j *job) worker(ctx context.Context) error {
	left := false
	defer func() {
		if !left {
			j.live.Add(-1)
		}
	}()
	for {
		// Wait for the host's limits before taking work, not after: a steal is then cut with the
		// newest numbers, and a stolen range never sits idle while its request waits (design
		// section 6). But don't book a slot with nothing to take: an empty slot would hold up
		// every other request to the host. If the work is gone after the wait, the slot is given
		// back.
		if !j.sg.mayTake() {
			return nil
		}
		giveBack, err := pace(ctx, j.req.Limiter)
		if err != nil {
			return err
		}
		s := j.sg.take()
		if s == nil {
			giveBack()
			return nil
		}
		err = j.download(ctx, s)
		if err == nil {
			continue
		}
		attempts := s.attempts // read before release: after it, another worker may own s
		j.sg.release(s)
		switch {
		case ctx.Err() != nil || !retryable(err):
			return err
		case busy(err) && j.leave():
			left = true
			return nil // one connection fewer; the others take the released segment
		case attempts > j.req.Retries:
			return fmt.Errorf("bytes from %d: %w (after %d retries)", s.start, err, j.req.Retries)
		}
		if err := sleep(ctx, backoff(j.d.retryDelay, attempts)); err != nil {
			return err
		}
	}
}

// download requests s until it is done, and returns the first failed request's error. A reply
// that ends cleanly before the segment's end isn't a failure (a CDN can cap ranges): it asks for
// the rest without spending a retry. The worker has already waited for the first request; each
// further one waits for the host's limits too.
func (j *job) download(ctx context.Context, s *segment) error {
	for first := true; ; first = false {
		if !first {
			if _, err := pace(ctx, j.req.Limiter); err != nil {
				return err
			}
		}
		n, done, err := j.fetch(ctx, s)
		if n >= j.floor {
			s.attempts = 0 // a flaky but working server isn't failed by the retry limit
		}
		switch {
		case done:
			return nil
		case err == nil && n > 0:
			continue
		case err == nil:
			err = fmt.Errorf("reply ended without any bytes")
		}
		s.attempts++
		return err
	}
}

// leave lets a worker exit after a 429 or 503, unless it is the last one. The lower count also
// applies to any later round.
func (j *job) leave() bool {
	for {
		n := j.live.Load()
		if n <= 1 {
			return false
		}
		if j.live.CompareAndSwap(n, n-1) {
			j.target.Store(n - 1)
			return true
		}
	}
}
