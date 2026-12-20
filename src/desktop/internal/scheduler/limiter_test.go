// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"context"
	"math/rand/v2"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC)

// fakeLimiter has a fixed clock and repeatable random delays.
func fakeLimiter(seed uint64) *limiter {
	l := newLimiter()
	r := rand.New(rand.NewPCG(seed, 1))
	l.rand = r.Float64
	l.now = func() time.Time { return t0 }
	return l
}

// request is one simulated request: when it asked, and when the limiter let it start.
type request struct{ asked, start time.Time }

// eager simulates workers that ask again as soon as their last request has started plus some
// random work time, for the given duration. With several workers, requests are nearly always
// waiting, which is the hardest case for the limits.
func eager(l *limiter, lim Limits, workers int, maxWork, length time.Duration) []request {
	r := rand.New(rand.NewPCG(7, 7))
	ready := make([]time.Time, workers)
	for i := range ready {
		ready[i] = t0
	}
	var out []request
	for {
		w := 0 // the worker that asks next
		for i := range ready {
			if ready[i].Before(ready[w]) {
				w = i
			}
		}
		if ready[w].Sub(t0) >= length {
			return out
		}
		start, _ := l.reserve("cdn.example.com", lim, ready[w])
		out = append(out, request{asked: ready[w], start: start})
		ready[w] = start.Add(time.Duration(r.Int64N(int64(maxWork) + 1)))
	}
}

// Spec #3, rate cap: with 60 requests per minute for 3 minutes, no half-open 60-second window
// holds more than 60 request starts. It also mustn't hold far fewer: the cap is not a slowdown.
func TestRequestsPerMinute(t *testing.T) {
	reqs := eager(fakeLimiter(1), Limits{PerMinute: 60}, 4, 3*time.Second, 3*time.Minute)
	for i, a := range reqs {
		n := 0
		for _, b := range reqs[i:] {
			if b.start.Before(a.start.Add(time.Minute)) {
				n++
			}
		}
		if n > 60 {
			t.Fatalf("%d requests start in the minute from %v", n, a.start.Sub(t0))
		}
	}
	if len(reqs) < 179 {
		t.Fatalf("only %d requests in 3 minutes at 60 per minute", len(reqs))
	}
}

// Spec #3, delay: every gap between request starts is at least the minimum, and while requests
// are waiting, no gap exceeds the maximum.
func TestDelayBetweenRequestStarts(t *testing.T) {
	lim := Limits{DelayMin: 500 * time.Millisecond, DelayMax: 2000 * time.Millisecond}
	reqs := eager(fakeLimiter(2), lim, 4, 3*time.Second, 3*time.Minute)
	sawShort, sawLong := false, false
	for i := 1; i < len(reqs); i++ {
		gap := reqs[i].start.Sub(reqs[i-1].start)
		waiting := !reqs[i].asked.After(reqs[i-1].start)
		if gap < lim.DelayMin || waiting && gap > lim.DelayMax {
			t.Fatalf("request %d: gap %v (waiting %v)", i, gap, waiting)
		}
		sawShort, sawLong = sawShort || gap < 700*time.Millisecond, sawLong || gap > 1800*time.Millisecond
	}
	if !sawShort || !sawLong {
		t.Fatal("the delays don't spread over the range; they should be random between min and max")
	}
}

func TestBothLimitsTogether(t *testing.T) {
	// 120 per minute means 500 ms apart; the delay asks for only 100–200 ms, so the cap wins.
	reqs := eager(fakeLimiter(3), Limits{PerMinute: 120, DelayMin: 100 * time.Millisecond, DelayMax: 200 * time.Millisecond}, 4, 0, time.Minute)
	for i := 1; i < len(reqs); i++ {
		if gap := reqs[i].start.Sub(reqs[i-1].start); gap < 500*time.Millisecond {
			t.Fatalf("gap %v under the rate cap's 500 ms", gap)
		}
	}
}

func TestNoLimitsMeansNoWait(t *testing.T) {
	l := fakeLimiter(4)
	for range 5 {
		if start, _ := l.reserve("a.test", Limits{}, t0); !start.Equal(t0) {
			t.Fatalf("an unlimited request had to wait until %v", start.Sub(t0))
		}
	}
}

func TestHostsAreIndependent(t *testing.T) {
	l := fakeLimiter(5)
	lim := Limits{PerMinute: 1}
	l.reserve("a.test", lim, t0)
	if start, _ := l.reserve("b.test", lim, t0); !start.Equal(t0) {
		t.Fatal("a request to one host waited for another host's limit")
	}
	if start, _ := l.reserve("a.test", lim, t0); !start.Equal(t0.Add(time.Minute)) {
		t.Fatalf("second request to a.test starts at %v, want after one minute", start.Sub(t0))
	}
}

// A request's own settings decide the gap after it, and every later request waits for that gap,
// whatever its own settings: the host is paced as one.
func TestOneBatchsLimitSlowsAnotherOnTheSameHost(t *testing.T) {
	l := fakeLimiter(6)
	l.reserve("a.test", Limits{PerMinute: 60}, t0)
	if start, _ := l.reserve("a.test", Limits{}, t0); !start.Equal(t0.Add(time.Second)) {
		t.Fatalf("starts at %v, want 1 s: the gap after a limited request applies", start.Sub(t0))
	}
}

func TestGiveBack(t *testing.T) {
	l := fakeLimiter(7)
	lim := Limits{PerMinute: 60} // 1 s apart
	l.reserve("a.test", lim, t0)
	b, giveBack := l.reserve("a.test", lim, t0) // starts at 1 s, then has nothing to do
	giveBack()
	if c, _ := l.reserve("a.test", lim, t0); !c.Equal(b) {
		t.Fatalf("after the give-back the next request starts at %v, want %v: the unused slot is free again", c.Sub(t0), b.Sub(t0))
	}

	// A give-back after someone else already reserved the following slot changes nothing.
	_, late := l.reserve("a.test", lim, t0)
	d, _ := l.reserve("a.test", lim, t0)
	late()
	if e, _ := l.reserve("a.test", lim, t0); !e.Equal(d.Add(time.Second)) {
		t.Fatalf("a stale give-back moved the schedule: %v", e.Sub(t0))
	}
}

func TestWaitIsCanceled(t *testing.T) {
	l := newLimiter()
	lim := Limits{PerMinute: 1}
	if _, err := l.wait(context.Background(), "a.test", lim, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := l.wait(ctx, "a.test", lim, nil); err == nil || time.Since(start) > time.Second {
		t.Fatalf("err = %v after %v; a canceled wait must return at once", err, time.Since(start))
	}
	// The canceled request gave its slot back, so the minute after the first one is still the next start.
	if start, _ := l.reserve("a.test", lim, time.Now()); start.Sub(time.Now()) > time.Minute {
		t.Fatalf("the canceled wait kept its slot: next start in %v", time.Until(start))
	}
}

// Booked starts are exactly a gap apart, but a waiting request can wake up late. Spec #3 is about
// the gaps between actual starts, so the next request measures from the late start, not from the
// planned one. (Found in Checkpoint 2: --rpm 300 showed gaps of 190 ms at the server.)
func TestLateStartPushesTheNextOne(t *testing.T) {
	l := fakeLimiter(8)
	lim := Limits{PerMinute: 600} // 100 ms apart
	a, gapA, seqA, _ := l.book("a.test", lim, t0)
	b, gapB, seqB, _ := l.book("a.test", lim, t0) // booked before the first one started late
	if _, ok := l.begin("a.test", gapA, seqA, a.Add(30*time.Millisecond)); !ok {
		t.Fatal("the first request couldn't start")
	}
	if !b.Equal(t0.Add(100 * time.Millisecond)) {
		t.Fatalf("second booking at %v", b.Sub(t0))
	}
	if next, ok := l.begin("a.test", gapB, seqB, b); ok || !next.Equal(t0.Add(130*time.Millisecond)) {
		t.Fatalf("the second request may start at its booking, %v after a late first start; want it held until 130 ms (got %v, %v)",
			b.Sub(t0), next.Sub(t0), ok)
	}
	if _, ok := l.begin("a.test", gapB, seqB, t0.Add(130*time.Millisecond)); !ok {
		t.Fatal("the second request can't start 100 ms after the first actually did")
	}
}

// A request that started but then wasn't sent (its worker had nothing to take) doesn't hold up
// the next one.
func TestGiveBackAfterStartFreesTheGap(t *testing.T) {
	l := fakeLimiter(9)
	lim := Limits{PerMinute: 60} // 1 s apart
	a, gap, seq, giveBack := l.book("a.test", lim, t0)
	if _, ok := l.begin("a.test", gap, seq, a); !ok {
		t.Fatal("first start")
	}
	giveBack()
	b, gapB, seqB, _ := l.book("a.test", lim, t0)
	if _, ok := l.begin("a.test", gapB, seqB, b); !ok || !b.Equal(t0) {
		t.Fatalf("after the give-back the next request books %v and can't start", b.Sub(t0))
	}
}

// The probe's wait ends by saving the job's new state (waiting → probing), which takes a few
// milliseconds with the fsync. The request starts after that save, so the gap to the next request
// is measured from then, not from when the timer fired. (Checkpoint 2: 193 ms gaps at --rpm 300.)
func TestSlowStateSaveDoesntShortenTheNextGap(t *testing.T) {
	l := newLimiter()
	lim := Limits{PerMinute: 1200} // 50 ms apart
	ctx := context.Background()
	if _, err := l.wait(ctx, "a.test", lim, nil); err != nil {
		t.Fatal(err)
	}
	slowSave := func(waiting bool) {
		if !waiting {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if _, err := l.wait(ctx, "a.test", lim, slowSave); err != nil {
		t.Fatal(err)
	}
	sent := time.Now() // the second request goes out now, after its save
	if _, err := l.wait(ctx, "a.test", lim, nil); err != nil {
		t.Fatal(err)
	}
	if gap := time.Since(sent); gap < 49*time.Millisecond {
		t.Fatalf("the third request started %v after the second was sent, want 50 ms", gap)
	}
}
