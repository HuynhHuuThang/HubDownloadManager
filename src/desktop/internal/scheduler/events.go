// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/download"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// EventKind says what an Event is about.
type EventKind int

const (
	JobChanged   EventKind = iota // Job is the new record: a state change, or progress
	JobRemoved                    // Forget removed Job (only its ids matter)
	BatchAdded                    // a new batch, BatchID; its jobs aren't sent one by one
	BatchRemoved                  // ForgetBatch removed BatchID and all its jobs, without a JobRemoved each
)

// Event is one change, as Subscribe delivers it.
type Event struct {
	Kind    EventKind
	BatchID string
	Job     store.JobRecord
	Live    Live // JobChanged of a running job
	// StateChanged: the job's state differs from its previous event's. Events without it are
	// progress, and come at most every Options.ProgressEvery per job.
	StateChanged bool
}

// Live is what a running job is doing right now. It isn't saved.
type Live struct {
	Speed       int64 // bytes per second, smoothed
	Connections int   // replies being read
}

// Subscribe calls fn for every event, in the order things happened, until cancel is called.
// fn runs with the scheduler's lock held: it must return quickly and must not call the scheduler.
// Those rules are what keep the order exact without a queue in between.
func (s *Scheduler) Subscribe(fn func(Event)) (cancel func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextSub++
	id := s.nextSub
	s.subs[id] = fn
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.subs, id)
	}
}

// emit sends ev to every subscriber. Callers hold mu.
func (s *Scheduler) emit(ev Event) {
	for _, fn := range s.subs {
		fn(ev)
	}
}

// publish emits a job's change. Progress (no state change) is dropped if the job's last progress
// event was less than progressEvery ago; the next one carries the newer numbers anyway. Callers
// hold mu.
func (s *Scheduler) publish(j *job) {
	changed := j.rec.State != j.published || j.rec.Note != j.publishedNote // a note is never dropped either
	now := time.Now()
	if !changed {
		if now.Sub(j.progressAt) < s.progressEvery {
			return
		}
		j.progressAt = now
	}
	j.published, j.publishedNote = j.rec.State, j.rec.Note
	live := Live{}
	if j.running() {
		live = Live{Speed: int64(j.speed), Connections: j.connections}
	}
	s.emit(Event{Kind: JobChanged, BatchID: j.rec.BatchID, Job: j.rec, Live: live, StateChanged: changed})
}

// speedWeight is how much the newest sample counts in the smoothed speed. Samples come every
// half progressEvery, so the speed follows changes within about a second.
const speedWeight = 0.3

// progress records a running download's live numbers, without saving them (checkpoints save).
func (s *Scheduler) progress(j *job, p download.Progress) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !j.running() || j.forgotten {
		return
	}
	s.sample(j, p.Received, p.Connections)
	j.rec.Received, j.rec.Requests, j.rec.Steals = p.Received, j.baseRequests+p.Requests, j.baseSteals+p.Steals
	if p.Size >= 0 {
		j.rec.Size = p.Size
	}
	s.publish(j)
}

// sample adds a progress sample to the job's smoothed speed. Callers hold mu.
func (s *Scheduler) sample(j *job, received int64, connections int) {
	now := time.Now()
	if !j.sampleAt.IsZero() && received >= j.sampleBytes {
		if dt := now.Sub(j.sampleAt).Seconds(); dt > 0 {
			j.speed += speedWeight * (float64(received-j.sampleBytes)/dt - j.speed)
		}
	}
	j.sampleAt, j.sampleBytes = now, received
	j.connections = connections
}
