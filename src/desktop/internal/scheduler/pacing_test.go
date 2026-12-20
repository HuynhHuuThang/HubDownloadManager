// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"slices"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// measureSlack allows for the time between the limiter letting a request go and the server
// seeing it arrive, which differs a little from one request to the next.
const measureSlack = 5*time.Millisecond + raceSlack

// Real requests, timed where it counts: at the server. The file caps every reply at 64 KiB, so
// one file makes many requests: probe, parts, and the requests for the rest of each capped part.
func TestPacingAtTheServer(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*store.BatchSettings)
		minGap time.Duration
	}{
		{"delay 50-150 ms", func(b *store.BatchSettings) { b.DelayMs = store.DelayRange{Min: 50, Max: 150} }, 50 * time.Millisecond},
		{"600 requests per minute", func(b *store.BatchSettings) { b.RequestsPerMinute = 600 }, 100 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, 3)
			url := e.srv.Handle("/capped.bin", &testserver.File{Content: testserver.Bytes(1 << 20), MaxRangeBytes: 64 * 1024})
			s := e.open()
			b := e.add(s, list(url), e.settings(tc.change))
			finished(t, s, b.ID)

			reqs := e.srv.Requests("/capped.bin")
			if len(reqs) < 16 {
				t.Fatalf("only %d requests; the test needs many", len(reqs))
			}
			arrivals := make([]time.Time, len(reqs))
			for i, r := range reqs {
				arrivals[i] = r.At
			}
			slices.SortFunc(arrivals, time.Time.Compare)
			for i := 1; i < len(arrivals); i++ {
				if gap := arrivals[i].Sub(arrivals[i-1]); gap < tc.minGap-measureSlack {
					t.Fatalf("requests %d and %d arrived %v apart, want at least %v", i-1, i, gap, tc.minGap)
				}
			}
		})
	}
}

// Spec #2, second half: with connectionsPerFile=4, the client never has more than 4 requests for
// one file open, even while connections steal from each other.
//
// Measured at the server, one moment needs care. A victim whose end moved closes its connection
// (it doesn't want the rest) and sends its next request on a new one. That request can reach the
// server a fraction of a millisecond before the server has handled the close: a fifth connection
// that is already gone on the client side. So a fifth may overlap only that briefly, and never a
// sixth.
func TestConnectionsPerFile(t *testing.T) {
	e := newEnv(t, 3)
	url := e.srv.Handle("/uneven.bin", &testserver.File{
		Content: testserver.Bytes(2 << 20), BytesPerSecond: 1 << 20, SlowFirstConnection: 256 * 1024,
	})
	s := e.open()
	b := e.add(s, list(url), e.settings(func(b *store.BatchSettings) {
		b.ConnectionsPerFile, b.SplitFloor = 4, 32*1024
		b.MinPartSize = 64 * 1024 // with the default 1 MiB, a 2 MiB file would only get 2 parts
	}))
	finished(t, s, b.ID)

	peak, longest := testserver.Overlap(e.srv.Requests("/uneven.bin"), 4)
	if peak < 4 || peak > 5 || longest > 20*time.Millisecond {
		t.Fatalf("peak %d requests at once, more than 4 for %v; want 4, with a fifth only during a teardown", peak, longest)
	}
}

// A job whose probe waits for the host's limit is "waiting", not "probing".
func TestWaitingState(t *testing.T) {
	e := newEnv(t, 2)
	content := testserver.Bytes(1024)
	first := e.srv.Handle("/first.bin", &testserver.File{Content: content})
	second := e.srv.Handle("/second.bin", &testserver.File{Content: content})
	s := e.open()
	// 6 per minute: requests to the host start 10 s apart, so one probe has to wait. Both jobs
	// start at once, so either may book first; the other one waits.
	b := e.add(s, list(first, second), e.settings(func(b *store.BatchSettings) { b.RequestsPerMinute = 6 }))
	waiting := func() int {
		n := 0
		for _, id := range b.JobIDs {
			if jobOf(t, s, id).State == store.StateWaiting {
				n++
			}
		}
		return n
	}
	wait(t, s, "a job is waiting", func() bool { return waiting() > 0 })
	if n := waiting(); n != 1 {
		t.Fatalf("%d jobs waiting, want 1: the other probe went first", n)
	}

	start := time.Now()
	s.Close() // a wait for the limiter must not hold up a shutdown
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("Close took %v", took)
	}
}
