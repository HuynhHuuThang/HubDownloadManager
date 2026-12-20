// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

type seen struct {
	at time.Time
	ev Event
}

// recorder collects events; Subscribe's callback runs under the scheduler's lock, so it only appends.
type recorder struct {
	mu  sync.Mutex
	all []seen
}

func (r *recorder) add(ev Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.all = append(r.all, seen{time.Now(), ev})
}

func (r *recorder) events() []seen {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.all)
}

// states lists the states of a job's state-change events, in order.
func (r *recorder) states(id string) []store.JobState {
	var out []store.JobState
	for _, s := range r.events() {
		if s.ev.Kind == JobChanged && s.ev.Job.ID == id && s.ev.StateChanged {
			out = append(out, s.ev.Job.State)
		}
	}
	return out
}

func (e *env) openWith(opts Options) *Scheduler {
	e.t.Helper()
	s, err := New(e.store, opts)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(s.Close)
	return s
}

// Every state change comes as an event, in order; events between them are progress and keep the
// state. Requests and steals end up on the job record.
func TestEventsFollowEveryStateChange(t *testing.T) {
	e := newEnv(t, 1)
	url := e.srv.Handle("/a.bin", &testserver.File{Content: testserver.Bytes(1 << 20), BytesPerSecond: 1 << 20})
	opts := quick
	opts.ProgressEvery = 50 * time.Millisecond
	s := e.openWith(opts)
	var r recorder
	defer s.Subscribe(r.add)()

	b := e.add(s, list(url), e.settings(func(b *store.BatchSettings) { b.MinPartSize = 64 * 1024 }))
	id := b.JobIDs[0]
	finished(t, s, b.ID)

	all := r.events()
	if all[0].ev.Kind != BatchAdded || all[0].ev.BatchID != b.ID {
		t.Fatalf("first event %+v, want BatchAdded", all[0].ev)
	}
	if got, want := r.states(id), []store.JobState{store.StateProbing, store.StateDownloading, store.StateVerifying, store.StateDone}; !slices.Equal(got, want) {
		t.Fatalf("state changes %v, want %v", got, want)
	}
	progress, sawSpeed := 0, false
	for _, s := range all {
		if s.ev.Kind == JobChanged && !s.ev.StateChanged {
			progress++
			if s.ev.Job.State != store.StateDownloading {
				t.Fatalf("a progress event in state %s", s.ev.Job.State)
			}
			sawSpeed = sawSpeed || s.ev.Live.Speed > 0 && s.ev.Live.Connections > 0
		}
	}
	if progress < 5 || !sawSpeed {
		t.Fatalf("%d progress events (speed and connections seen: %v) over about a second", progress, sawSpeed)
	}
	j := jobOf(t, s, id)
	if got := len(e.srv.Requests("/a.bin")); j.Requests != got {
		t.Fatalf("the job counts %d requests, the server saw %d", j.Requests, got)
	}
}

// Progress events come at most every ProgressEvery per job; state changes are never held back.
func TestProgressEventsAreSpaced(t *testing.T) {
	e := newEnv(t, 2)
	opts := quick
	opts.ProgressEvery = 100 * time.Millisecond
	s := e.openWith(opts)
	var r recorder
	defer s.Subscribe(r.add)()
	file := &testserver.File{Content: testserver.Bytes(1 << 20), BytesPerSecond: 512 * 1024}
	b := e.add(s, list(e.srv.Handle("/a.bin", file), e.srv.Handle("/b.bin", file)), e.settings(func(b *store.BatchSettings) { b.MinPartSize = 64 * 1024 }))
	finished(t, s, b.ID)

	// The recorder notes each event's time a moment after the scheduler spaced it by its own clock,
	// and that moment varies a little: two events exactly ProgressEvery apart can look 99.6 ms apart
	// here (seen once in 30+ runs). A few milliseconds of slack keep the test about the spacing; a
	// scheduler that didn't space at all sends them every ProgressEvery/2, which still fails.
	const slack = 5 * time.Millisecond
	last := map[string]time.Time{}
	n := 0
	for _, s := range r.events() {
		if s.ev.Kind != JobChanged || s.ev.StateChanged {
			continue
		}
		if prev, ok := last[s.ev.Job.ID]; ok && s.at.Sub(prev) < opts.ProgressEvery-slack {
			t.Fatalf("progress events for one job %v apart, want at least %v", s.at.Sub(prev), opts.ProgressEvery)
		}
		last[s.ev.Job.ID] = s.at
		n++
	}
	if n < 6 {
		t.Fatalf("only %d progress events", n)
	}
}

func TestEventsForPauseAndForget(t *testing.T) {
	e := newEnv(t, 1)
	slow := &testserver.File{Content: testserver.Bytes(2 << 20), BytesPerSecond: 256 * 1024}
	s := e.open()
	var r recorder
	cancel := s.Subscribe(r.add)
	b := e.add(s, list(e.srv.Handle("/a.bin", slow), e.srv.Handle("/b.bin", slow)), e.settings(nil))
	running, queued := b.JobIDs[0], b.JobIDs[1]
	wait(t, s, "the job downloads", func() bool { return jobOf(t, s, running).Received > 0 })

	if err := s.Pause(queued); err != nil {
		t.Fatal(err)
	}
	if got := r.states(queued); !slices.Equal(got, []store.JobState{store.StatePaused}) {
		t.Fatalf("queued job's state changes %v, want [paused]", got)
	}
	if err := s.Forget(queued); err != nil {
		t.Fatal(err)
	}
	all := r.events()
	if ev := all[len(all)-1].ev; ev.Kind != JobRemoved || ev.Job.ID != queued || ev.BatchID != b.ID {
		t.Fatalf("last event %+v, want JobRemoved for %s", ev, queued)
	}
	before := len(all)
	if err := s.ForgetBatch(b.ID); err != nil {
		t.Fatal(err)
	}
	all = r.events()
	var kinds []EventKind
	for _, s := range all[before:] {
		kinds = append(kinds, s.ev.Kind)
	}
	if !slices.Equal(kinds, []EventKind{BatchRemoved}) {
		t.Fatalf("ForgetBatch sent %v, want one BatchRemoved (clients drop the batch's jobs with it)", kinds)
	}

	cancel()
	n := len(r.events())
	e.add(s, list(e.srv.Handle("/c.bin", slow)), e.settings(nil))
	time.Sleep(100 * time.Millisecond)
	if len(r.events()) != n {
		t.Fatal("events arrived after cancel")
	}
}

// A job that fails before its first checkpoint (a 404 at the probe) still counts its request.
func TestFailedJobCountsItsRequests(t *testing.T) {
	e := newEnv(t, 1)
	s := e.open()
	b := e.add(s, list(e.srv.URL+"/missing.bin"), e.settings(nil))
	finished(t, s, b.ID)
	if j := jobOf(t, s, b.JobIDs[0]); j.State != store.StateFailed || j.Requests != 1 {
		t.Fatalf("job %s with %d requests, want failed with 1", j.State, j.Requests)
	}
}
