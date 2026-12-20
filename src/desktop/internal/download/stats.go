// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// Progress is a live look at a running download (Request.OnProgress).
type Progress struct {
	Received    int64 // bytes on disk
	Size        int64 // -1 until the server says
	Connections int   // replies being read right now
	Requests    int   // requests sent so far, the probe included
	Steals      int
}

// stats counts what one Get costs the server. It travels in the context, like net/http/httptrace,
// so send counts every request (probe, no-Range GET, parts, retries, steals) in one place.
type stats struct {
	requests atomic.Int64
	open     atomic.Int32 // replies whose body isn't closed yet
}

type statsKey struct{}

func withStats(ctx context.Context) (context.Context, *stats) {
	st := &stats{}
	return context.WithValue(ctx, statsKey{}, st), st
}

// statsOf returns ctx's stats, or a throwaway one, so callers never check for nil.
func statsOf(ctx context.Context) *stats {
	if st, ok := ctx.Value(statsKey{}).(*stats); ok {
		return st
	}
	return &stats{}
}

// reporter is how a download path tells Get about progress: checkpoint for saving (every
// checkpointEvery), live for showing (every progressEvery; nil when nobody listens).
type reporter struct {
	checkpoint func(received int64, segs []SavedSegment, steals int)
	live       func(received int64, steals int)
}

// countingWriter counts the bytes the no-Range path has written, for live progress.
type countingWriter struct {
	w io.Writer
	n atomic.Int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n.Add(int64(n))
	return n, err
}

// every calls f every d until stop, which waits for a call in progress to end.
func every(d time.Duration, f func()) (stop func()) {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		t := time.NewTicker(d)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				f()
			case <-done:
				return
			}
		}
	})
	return func() {
		close(done)
		wg.Wait()
	}
}
