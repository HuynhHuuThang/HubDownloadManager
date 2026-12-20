// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"context"
	"math/rand/v2"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// Limits pace one batch's requests to a host (spec contract 3).
type Limits struct {
	DelayMin, DelayMax time.Duration // a random wait between request starts
	PerMinute          int           // requests per minute; 0 means no cap
}

func limitsOf(s store.BatchSettings) Limits {
	return Limits{
		DelayMin:  time.Duration(s.DelayMs.Min) * time.Millisecond,
		DelayMax:  time.Duration(s.DelayMs.Max) * time.Millisecond,
		PerMinute: s.RequestsPerMinute,
	}
}

// randomDelay is how long after a request starts the next one to the host may start: the larger of the
// rate cap's interval and a random delay in [DelayMin, DelayMax].
func (lim Limits) randomDelay(random float64) time.Duration {
	var gap time.Duration
	if lim.PerMinute > 0 {
		gap = time.Minute / time.Duration(lim.PerMinute)
	}
	delay := lim.DelayMin + time.Duration(random*float64(lim.DelayMax-lim.DelayMin))
	return max(gap, delay)
}

// limiter paces requests per host. Each host has the earliest time its next request may start.
// A request takes that time (or now, if it has passed) and moves it on by the request's own gap.
// So requests start one at a time, in the order they asked, and every gap honours the settings
// forURL the request before it. With only a rate cap, this is a token bucket with burst 1: after a
// quiet period the next request goes at once, then one per interval.
//
// All batches share a host's schedule. A request from a batch without limits still waits for the
// randomDelay a limited request left behind it: the host is paced as one.
type limiter struct {
	mu    sync.Mutex
	hosts map[string]*hostSlot
	rand  func() float64   // in [0, 1); fixed in tests
	now   func() time.Time // fixed in tests
}

type hostSlot struct {
	next time.Time // the earliest start for the next booking
	seq  int       // bookings so far, to tell whether a give-back is still the latest

	// The request that actually started last, and the gap after it. Bookings are a gap apart,
	// but a request can wake up late; the next one then measures from the late start.
	last      time.Time
	lastGap   time.Duration
	lastSeq   int // its booking's seq
	lastPrior struct {
		at  time.Time
		gap time.Duration
		seq int
	} // what last was before, for a give-back
}

func newLimiter() *limiter {
	return &limiter{hosts: map[string]*hostSlot{}, rand: rand.Float64, now: time.Now}
}

// reserve books the next start for a request to host that asks at now. giveBack frees the slot
// when the request isn't sent after all. It only works while no later request has booked:
// otherwise that request's start already depends on this one, and the slot stays used.
func (l *limiter) reserve(host string, lim Limits, now time.Time) (start time.Time, giveBack func()) {
	start, _, _, giveBack = l.book(host, lim, now)
	return start, giveBack
}

// book is reserve, also returning the request's gap and its booking's seq, for begin.
func (l *limiter) book(host string, lim Limits, now time.Time) (start time.Time, gap time.Duration, seq int, giveBack func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.hosts[host]
	if h == nil {
		h = &hostSlot{}
		l.hosts[host] = h
	}
	start = now
	if h.next.After(now) {
		start = h.next
	}
	gap = lim.randomDelay(l.rand())
	h.next = start.Add(gap)
	h.seq++
	seq = h.seq
	return start, gap, seq, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if h.seq == seq {
			h.next = start // the gap after an unsent request doesn't apply
		}
		if h.lastSeq == seq { // it had started: the next request needn't keep its distance either
			h.last, h.lastGap, h.lastSeq = h.lastPrior.at, h.lastPrior.gap, h.lastPrior.seq
		}
	}
}

// begin marks a booked request as started at now, unless the request that started last, plus its
// randomDelay, is still ahead of now: then it returns that time to wait for instead.
func (l *limiter) begin(host string, gap time.Duration, seq int, now time.Time) (wait time.Time, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.hosts[host]
	if earliest := h.last.Add(h.lastGap); now.Before(earliest) {
		return earliest, false
	}
	h.lastPrior.at, h.lastPrior.gap, h.lastPrior.seq = h.last, h.lastGap, h.lastSeq
	h.last, h.lastGap, h.lastSeq = now, gap, seq
	if h.seq == seq && h.next.Before(now.Add(gap)) {
		h.next = now.Add(gap) // a late start pushes the next booking too
	}
	return time.Time{}, true
}

// wait blocks until a request to host may start: its booked time, and a gap after the request
// that actually started last. A canceled wait gives its slot back. If it has to wait at all,
// onWait (when not nil) hears true before and false after.
//
// onWait(false) runs before the start is stamped: it saves the job's state (with an fsync), and
// the request only goes out after it, so the next request's gap counts from then.
func (l *limiter) wait(ctx context.Context, host string, lim Limits, onWait func(bool)) (giveBack func(), err error) {
	start, gap, seq, giveBack := l.book(host, lim, l.now())
	waiting := false
	notify := func(w bool) {
		if onWait != nil && w != waiting {
			onWait(w)
		}
		waiting = w
	}
	for {
		if d := start.Sub(l.now()); d > 0 {
			notify(true)
			t := time.NewTimer(d)
			select {
			case <-t.C:
			case <-ctx.Done():
				t.Stop()
				notify(false)
				giveBack()
				return nil, context.Cause(ctx)
			}
		}
		notify(false)
		next, ok := l.begin(host, gap, seq, l.now())
		if ok {
			return giveBack, nil
		}
		start = next
	}
}

// hostKey is the host (and port) requests are paced by, lowercased.
func hostKey(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host)
}

// pacer is a job's view of the limiter: download.Limiter for its host and batch limits.
// Its first wait is the probe's, and while the probe waits the job is in the "waiting" state.
type pacer struct {
	s    *Scheduler
	j    *job
	host string
	lim  Limits

	once sync.Once
}

func (p *pacer) Wait(ctx context.Context) (func(), error) {
	var onWait func(bool)
	p.once.Do(func() { onWait = func(waiting bool) { p.s.setWaiting(p.j, waiting) } })
	return p.s.limiter.wait(ctx, p.host, p.lim, onWait)
}
