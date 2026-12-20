// SPDX-License-Identifier: GPL-3.0-or-later

// Package ratelimit is the global speed limit (spec v2 contract 10): one token bucket for every byte
// the engine downloads, across every batch, file, piece and connection.
//
// The bucket refills continuously at the set rate (the spec's "every 50 ms" is the scale: at most
// 50 ms of the rate, and never more than 256 KiB, can be saved up as a burst). A read takes its bytes
// at once and, when the bucket hasn't got them, waits until it would have: the bucket goes into
// debt, so a read of any size works and the readers waiting are served in turn. Changing the rate
// wakes them: "off" lets them all go at once, a new rate rescales the wait they have left. So a
// change applies to running downloads within one read.
package ratelimit

import (
	"context"
	"io"
	"sync"
	"time"
)

const (
	// MaxBurst is the most a quiet bucket saves up.
	MaxBurst = 256 << 10
	// burstWindow is how much of the rate a quiet bucket saves up, when that is less than MaxBurst.
	burstWindow = 50 * time.Millisecond
	// chunk caps one read, so each wait stays short and fair between connections.
	chunk = 64 << 10
)

// Clock is the time the limiter keeps; tests give a fake one.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Limiter is safe for concurrent use. The zero value is not usable: call New.
type Limiter struct {
	clock Clock

	mu      sync.Mutex
	rate    float64 // bytes per second; 0: no limit
	tokens  float64 // bytes that may be read now; negative while readers wait for the refill
	last    time.Time
	changed chan struct{} // closed and replaced on every SetRate
}

// New returns a limiter at rate bytes per second (0: no limit), on the real clock.
func New(rate int64) *Limiter { return NewWithClock(rate, realClock{}) }

// NewWithClock is New on another clock.
func NewWithClock(rate int64, c Clock) *Limiter {
	l := &Limiter{clock: c, last: c.Now(), changed: make(chan struct{})}
	l.rate = float64(max(rate, 0))
	l.tokens = l.burst()
	return l
}

// burst is the most the bucket holds. Callers hold mu.
func (l *Limiter) burst() float64 {
	return min(float64(MaxBurst), l.rate*burstWindow.Seconds())
}

// refill adds what the rate earned since the last call. Callers hold mu.
func (l *Limiter) refill(now time.Time) {
	if d := now.Sub(l.last); d > 0 {
		l.tokens = min(l.burst(), l.tokens+l.rate*d.Seconds())
	}
	l.last = now
}

// Rate is the limit in bytes per second; 0 means none.
func (l *Limiter) Rate() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return int64(l.rate)
}

// SetRate changes the limit (0: none). Readers waiting are woken to go on at the new rate.
func (l *Limiter) SetRate(rate int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if float64(max(rate, 0)) == l.rate {
		return
	}
	l.refill(l.clock.Now())
	l.rate = float64(max(rate, 0))
	if l.rate == 0 {
		l.tokens = 0 // no debt carries over into a later limit
	}
	close(l.changed)
	l.changed = make(chan struct{})
}

// Wait takes n bytes from the bucket, waiting while it is in debt. It returns ctx's error if ctx
// ends first; the bytes stay taken (they were read).
func (l *Limiter) Wait(ctx context.Context, n int) error {
	if n <= 0 {
		return nil
	}
	l.mu.Lock()
	if l.rate == 0 {
		l.mu.Unlock()
		return nil
	}
	now := l.clock.Now()
	l.refill(now)
	l.tokens -= float64(n)
	if l.tokens >= 0 {
		l.mu.Unlock()
		return nil
	}
	// The bucket reaches zero again when the refill has paid this read's share of the debt: the
	// debt as it stands now, readers before this one included.
	owed := -l.tokens // bytes the refill must still bring in for this reader to go
	rate, since := l.rate, now
	wait, changed := l.waitFor(owed), l.changed
	l.mu.Unlock()
	for {
		select {
		case <-l.clock.After(wait):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
			// The rate changed. What is still owed is what was owed less what the old rate brought in
			// meanwhile; the new rate brings in the rest.
			l.mu.Lock()
			if l.rate == 0 {
				l.mu.Unlock()
				return nil
			}
			now := l.clock.Now()
			owed -= rate * now.Sub(since).Seconds()
			rate, since = l.rate, now
			wait, changed = l.waitFor(owed), l.changed
			l.mu.Unlock()
		}
	}
}

// waitFor is how long the refill takes to bring in owed bytes. Callers hold mu.
func (l *Limiter) waitFor(owed float64) time.Duration {
	if owed <= 0 || l.rate == 0 {
		return 0
	}
	return time.Duration(owed / l.rate * float64(time.Second))
}

// Reader paces r's reads through l: each read is at most 64 KiB, and its bytes are taken from the
// bucket as they arrive.
func (l *Limiter) Reader(ctx context.Context, r io.Reader) io.Reader {
	return &reader{ctx: ctx, r: r, l: l}
}

type reader struct {
	ctx context.Context
	r   io.Reader
	l   *Limiter
}

func (r *reader) Read(p []byte) (int, error) {
	if len(p) > chunk {
		p = p[:chunk]
	}
	n, err := r.r.Read(p)
	if werr := r.l.Wait(r.ctx, n); werr != nil && err == nil {
		err = werr
	}
	return n, err
}
