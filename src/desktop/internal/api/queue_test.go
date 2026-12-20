// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func progressOf(job string, n int) *sse {
	return &sse{name: "job", data: []byte(fmt.Sprint(n)), key: "job:" + job, coalesce: true, droppable: true}
}

func stateOf(job string, n int) *sse {
	return &sse{name: "job", data: []byte(fmt.Sprint(n)), key: "job:" + job}
}

func batchOf(id string, n int) *sse {
	return &sse{name: "batch", data: []byte(fmt.Sprint(n)), key: "batch:" + id, coalesce: true}
}

func datas(evs []*sse) []string {
	var out []string
	for _, e := range evs {
		out = append(out, string(e.data))
	}
	return out
}

// Pushing never blocks and the queue stays bounded, however far behind the reader is: a slow
// client can't slow the scheduler, which pushes while holding its lock.
func TestPushNeverBlocks(t *testing.T) {
	c := newClient(64)
	start := time.Now()
	for i := range 100_000 {
		c.push(progressOf(fmt.Sprint(i%500), i))
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("100 000 pushes took %v", d)
	}
	if c.live > 64 || len(c.queue) > 2*64+1 {
		t.Fatalf("%d live events, %d entries held; the limit is 64", c.live, len(c.queue))
	}
	if c.dropped == 0 {
		t.Fatal("nothing was dropped")
	}
	evs, overflow := c.take()
	if overflow || len(evs) != 64 {
		t.Fatalf("take: %d events, overflow %v", len(evs), overflow)
	}
	// The newest event of each job that survived is kept, so the reader catches up with current numbers.
	if last := evs[len(evs)-1]; string(last.data) != "99999" {
		t.Fatalf("last event %s, want the newest", last.data)
	}
}

// A newer progress event replaces a waiting one of the same job, and a state change replaces the
// progress before it, but nothing moves before a state change.
func TestProgressCoalesces(t *testing.T) {
	c := newClient(64)
	c.push(progressOf("a", 1))
	c.push(progressOf("b", 2))
	c.push(progressOf("a", 3))
	c.push(stateOf("a", 4))
	c.push(progressOf("a", 5))
	c.push(batchOf("x", 6))
	c.push(batchOf("x", 7))
	evs, _ := c.take()
	if got, want := datas(evs), []string{"2", "4", "5", "7"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if evs, _ := c.take(); len(evs) != 0 {
		t.Fatalf("a second take returned %v", datas(evs))
	}
}

// State changes and batch summaries are never dropped; job progress goes first. If only events
// that can't be dropped are left, the client overflows: it must reconnect and reload.
func TestFullQueueDropsProgressThenOverflows(t *testing.T) {
	c := newClient(4)
	c.push(progressOf("a", 1))
	c.push(stateOf("b", 2))
	c.push(batchOf("x", 3))
	c.push(progressOf("c", 4))
	c.push(stateOf("d", 5)) // full: drops "1", the oldest progress
	evs, overflow := c.take()
	if got, want := datas(evs), []string{"2", "3", "4", "5"}; overflow || !slices.Equal(got, want) {
		t.Fatalf("got %v (overflow %v), want %v", got, overflow, want)
	}

	for i := range 5 {
		c.push(stateOf(fmt.Sprint(i), i))
	}
	evs, overflow = c.take()
	if !overflow || len(evs) != 0 {
		t.Fatalf("5 state changes in a queue of 4: %d events, overflow %v; want overflow", len(evs), overflow)
	}
	c.push(stateOf("z", 9))
	if evs, overflow := c.take(); !overflow || len(evs) != 0 {
		t.Fatal("an overflowed client took new events")
	}
}

func TestPushWakesTheReader(t *testing.T) {
	c := newClient(8)
	c.push(stateOf("a", 1))
	select {
	case <-c.wake:
	default:
		t.Fatal("no wake-up after a push")
	}
}
