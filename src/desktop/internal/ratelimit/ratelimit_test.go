// SPDX-License-Identifier: GPL-3.0-or-later

package ratelimit

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeClock is time that moves only when the test says.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []fakeTimer
}

type fakeTimer struct {
	at time.Time
	ch chan time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	if d <= 0 {
		ch <- c.now
		return ch
	}
	c.timers = append(c.timers, fakeTimer{c.now.Add(d), ch})
	return ch
}

// pending counts the timers not fired yet; a timer whose reader went away (a rate change) still
// counts until it fires, which is harmless: it fires into a buffered channel.
func (c *fakeClock) pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

// advance moves the clock by d, firing every timer due by then.
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	c.fire()
}

// next moves the clock to the earliest timer and fires it (and any due at the same moment).
func (c *fakeClock) next() {
	c.mu.Lock()
	defer c.mu.Unlock()
	sort.Slice(c.timers, func(i, j int) bool { return c.timers[i].at.Before(c.timers[j].at) })
	if len(c.timers) > 0 && c.timers[0].at.After(c.now) {
		c.now = c.timers[0].at
	}
	c.fire()
}

func (c *fakeClock) fire() {
	kept := c.timers[:0]
	for _, t := range c.timers {
		if t.at.After(c.now) {
			kept = append(kept, t)
		} else {
			t.ch <- c.now
		}
	}
	c.timers = kept
}

// waitUntil polls cond (in real time) for up to 5 s.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(50 * time.Microsecond)
	}
}

// readers runs n goroutines that each take size bytes at a time from l, forever, counting what
// they got, until stop is called.
type readers struct {
	got     atomic.Int64
	waiting atomic.Int32 // inside Wait right now
	stop    context.CancelFunc
	wg      sync.WaitGroup
}

func startReaders(l *Limiter, n, size int) *readers {
	ctx, stop := context.WithCancel(context.Background())
	r := &readers{stop: stop}
	for range n {
		r.wg.Go(func() {
			for ctx.Err() == nil {
				r.waiting.Add(1)
				err := l.Wait(ctx, size)
				r.waiting.Add(-1)
				if err != nil {
					return
				}
				r.got.Add(int64(size))
			}
		})
	}
	return r
}

// runFor advances the fake clock by d, one timer at a time, each time once every reader waits.
func runFor(t *testing.T, c *fakeClock, r *readers, n int, d time.Duration) {
	t.Helper()
	end := c.Now().Add(d)
	for c.Now().Before(end) {
		waitUntil(t, "every reader waits", func() bool { return int(r.waiting.Load()) == n && c.pending() >= n })
		c.next()
	}
}

// Spec v2 criterion 6, in the simulation: at 2 MB/s, 30 seconds of 4 connections average 2 MB/s
// within 1 % (the spec allows 5 %): the only slack is the first burst.
func TestThirtySecondsAtTwoMBPerSecond(t *testing.T) {
	const rate = 2 << 20
	c := newFakeClock()
	l := NewWithClock(rate, c)
	r := startReaders(l, 4, 32<<10)
	defer r.stop()
	runFor(t, c, r, 4, 30*time.Second)
	got := float64(r.got.Load())
	want := float64(rate) * 30
	if math.Abs(got-want)/want > 0.01 {
		t.Fatalf("30 s gave %.0f bytes, want %.0f (±1 %%): %.2f MB/s", got, want, got/30/(1<<20))
	}
	t.Logf("30 s at 2 MB/s with 4 readers: %.4f MB/s", got/30/(1<<20))
}

// The rate changes under readers that are waiting: the new one holds from then on; off lets them
// all go at once, without the clock moving.
func TestRateChanges(t *testing.T) {
	c := newFakeClock()
	l := NewWithClock(1<<20, c)
	r := startReaders(l, 3, 16<<10)
	defer r.stop()
	runFor(t, c, r, 3, 10*time.Second)
	before := r.got.Load()
	l.SetRate(4 << 20)
	runFor(t, c, r, 3, 10*time.Second)
	if got, want := float64(r.got.Load()-before), float64(4<<20)*10; math.Abs(got-want)/want > 0.02 {
		t.Fatalf("10 s after raising to 4 MB/s: %.2f MB/s", got/10/(1<<20))
	}
	before = r.got.Load()
	at := c.Now()
	l.SetRate(0)
	waitUntil(t, "off lets the readers run free", func() bool { return r.got.Load()-before > 100<<20 })
	if !c.Now().Equal(at) {
		t.Fatal("the clock moved")
	}
	if l.Rate() != 0 {
		t.Fatalf("Rate = %d", l.Rate())
	}
}

// A reader that owes 1 MB at 1 MB/s waits 1 s; when the rate doubles halfway, it goes at 0.75 s.
func TestAWaitingReaderIsRescaled(t *testing.T) {
	c := newFakeClock()
	l := NewWithClock(1<<20, c)
	start := c.Now()
	l.Wait(context.Background(), (1<<20)/20) // the saved-up burst (50 ms of the rate): free
	done := make(chan time.Time, 1)
	go func() {
		l.Wait(context.Background(), 1<<20)
		done <- c.Now()
	}()
	waitUntil(t, "the reader waits", func() bool { return c.pending() == 1 })
	c.advance(500 * time.Millisecond)
	l.SetRate(2 << 20)
	waitUntil(t, "the reader waits again", func() bool { return c.pending() == 2 }) // the old timer is still there
	c.next()                                                                        // the earlier of the two: the rescaled wait
	if at := (<-done).Sub(start); at < 749*time.Millisecond || at > 751*time.Millisecond {
		t.Fatalf("the reader went at %v, want 750ms", at)
	}
}

// A quiet bucket saves up 50 ms of the rate, never more than 256 KiB; with no limit nothing waits.
func TestBurst(t *testing.T) {
	for _, c := range []struct {
		rate  int64
		burst int
	}{{2 << 20, 2 << 20 / 20}, {100 << 20, MaxBurst}} {
		clock := newFakeClock()
		l := NewWithClock(c.rate, clock)
		l.Wait(context.Background(), c.burst) // free
		if clock.pending() != 0 {
			t.Fatalf("rate %d: the burst of %d bytes waited", c.rate, c.burst)
		}
		go l.Wait(context.Background(), 1)
		waitUntil(t, "one more byte waits", func() bool { return clock.pending() == 1 })
		clock.advance(time.Second) // let it go
	}
	clock := newFakeClock()
	unlimited := NewWithClock(0, clock)
	for range 1000 {
		unlimited.Wait(context.Background(), 1<<20)
	}
	if clock.pending() != 0 {
		t.Fatal("no limit, and a read waited")
	}
}

// Stopping a download stops its wait.
func TestWaitStops(t *testing.T) {
	c := newFakeClock()
	l := NewWithClock(1<<20, c)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- l.Wait(ctx, 1<<20) }()
	waitUntil(t, "the reader waits", func() bool { return c.pending() >= 1 })
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

// Reader reads at most 64 KiB at a time, pays for what it read, and passes the bytes on unchanged.
func TestReader(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789"), 50_000)
	l := New(0)
	var sizes []int
	r := l.Reader(context.Background(), &sizing{r: bytes.NewReader(data), sizes: &sizes})
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("ReadAll: %v, %d bytes", err, len(got))
	}
	for _, n := range sizes {
		if n > 64<<10 {
			t.Fatalf("a read asked for %d bytes", n)
		}
	}
}

type sizing struct {
	r     io.Reader
	sizes *[]int
}

func (s *sizing) Read(p []byte) (int, error) {
	*s.sizes = append(*s.sizes, len(p))
	return s.r.Read(p)
}

// A bucket left idle for a long time still saves up only its burst: a quiet minute doesn't let the
// next downloads run over the limit.
func TestIdleBucketSavesOnlyItsBurst(t *testing.T) {
	c := newFakeClock()
	l := NewWithClock(2<<20, c)
	l.Wait(context.Background(), 1) // in use
	c.advance(time.Minute)          // then a quiet minute: 120 MB at the rate, if it all counted
	l.Wait(context.Background(), 2<<20/20)
	if c.pending() != 0 {
		t.Fatal("the burst waited")
	}
	go l.Wait(context.Background(), 64<<10)
	waitUntil(t, "a read past the burst waits", func() bool { return c.pending() == 1 })
	c.advance(time.Second)
}
