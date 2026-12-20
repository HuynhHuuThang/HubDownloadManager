// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"errors"
	"fmt"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// AddBatch queues every item of a checked list (listformat.Parse) as a job, with the batch's
// settings (store.Settings.ForBatch).
//
// An item's cookies and Authorization header never reach its job file: they are split off and
// stored encrypted (store.SaveSecret), and read again only when the job runs.
func (s *Scheduler) AddBatch(l *listformat.List, settings store.BatchSettings, name string) (store.BatchRecord, error) {
	if l == nil || len(l.Items) == 0 {
		return store.BatchRecord{}, errors.New("the list has no items")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	b := store.BatchRecord{ID: s.newID(), Name: name, CreatedAt: now, Settings: settings}
	jobs := make([]*job, len(l.Items))
	secrets := make([]store.Secret, len(l.Items))
	for i, it := range l.Items {
		clean, sec := store.SplitCredentials(it)
		secrets[i] = sec
		rec := store.JobRecord{ID: s.newID(), BatchID: b.ID, Item: clean, Credentials: !sec.Empty(), State: store.StateQueued, Category: guessCategory(clean), Size: -1, CreatedAt: now}
		jobs[i] = &job{rec: rec, published: store.StateQueued}
		s.jobs[rec.ID] = jobs[i] // reserved now, so newID can't hand out the same id twice
		b.JobIDs = append(b.JobIDs, rec.ID)
		b.IncludesCredentials = b.IncludesCredentials || rec.Credentials
	}
	// Secrets first, then jobs, then the batch: a saved record never points at something missing.
	err := s.saveNew(jobs, secrets, b)
	if err != nil {
		for _, j := range jobs {
			delete(s.jobs, j.rec.ID)
			s.store.DeleteJob(j.rec.ID)
			s.store.DeleteSecret(j.rec.ID)
		}
		return store.BatchRecord{}, err
	}
	s.batches[b.ID] = &b
	for _, j := range jobs {
		s.order = append(s.order, j.rec.ID)
	}
	if settings.InsecureSkipVerify {
		s.warnInsecure(b.ID)
	}
	s.emit(Event{Kind: BatchAdded, BatchID: b.ID}) // before dispatch, so it comes before the first job's events
	s.dispatch()
	s.notify()
	return b, nil
}

// saveNew saves a new batch's records. It sends no job events: BatchAdded stands for them all.
func (s *Scheduler) saveNew(jobs []*job, secrets []store.Secret, b store.BatchRecord) error {
	if s.dead {
		return nil
	}
	for i, j := range jobs {
		if j.rec.Credentials {
			if err := s.store.SaveSecret(j.rec.ID, secrets[i]); err != nil {
				return fmt.Errorf("items[%d]: %w: %v", i, ErrCredentials, err)
			}
		}
	}
	for _, j := range jobs {
		if err := s.store.SaveJob(j.rec); err != nil {
			return err
		}
	}
	return s.store.SaveBatch(b)
}

// newID is store.NewID, retried in the rare case that it repeats an id in use (ids made in the
// same second share their time part). Callers hold mu.
func (s *Scheduler) newID() string {
	for {
		id := store.NewID()
		if _, taken := s.jobs[id]; !taken && s.batches[id] == nil {
			return id
		}
	}
}

// Summary is a batch's progress (GET /batches/{id}).
type Summary struct {
	ID         string                 `json:"id"`
	Name       string                 `json:"name,omitempty"`
	CreatedAt  time.Time              `json:"createdAt"`
	Jobs       int                    `json:"jobs"`
	Counts     map[store.JobState]int `json:"counts"`
	Received   int64                  `json:"received"`
	Total      int64                  `json:"total"` // sum of the sizes known so far
	StartedAt  time.Time              `json:"startedAt,omitzero"`
	FinishedAt time.Time              `json:"finishedAt,omitzero"`
	Finished   bool                   `json:"finished"` // every job is done, failed or canceled
	NeedsYou   int                    `json:"needsYou"` // resolving jobs waiting for the user in the browser (contract 8)
	TLS        string                 `json:"tls"`      // TLSVerified, TLSCustomCA or TLSNotVerified
	// Settings are the batch's own: the defaults it was added with and its overrides (T22: the review page's
	// download dialog can be checked through the API). They hold no secret.
	Settings store.BatchSettings `json:"settings"`
}

// Batch returns one batch's summary.
func (s *Scheduler) Batch(id string) (Summary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.batches[id]
	if !ok {
		return Summary{}, fmt.Errorf("batch %s: %w", id, store.ErrNotFound)
	}
	return s.summary(b), nil
}

// Batches returns every batch's summary, oldest first.
func (s *Scheduler) Batches() []Summary {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Summary
	seen := map[string]bool{}
	for _, id := range s.order {
		bid := s.jobs[id].rec.BatchID
		if b, ok := s.batches[bid]; ok && !seen[bid] {
			seen[bid] = true
			out = append(out, s.summary(b))
		}
	}
	return out
}

// summary adds up a batch's jobs. Callers hold mu.
func (s *Scheduler) summary(b *store.BatchRecord) Summary {
	sum := Summary{ID: b.ID, Name: b.Name, CreatedAt: b.CreatedAt, Jobs: len(b.JobIDs), Counts: map[store.JobState]int{}, Finished: true,
		TLS: tlsMode(b.Settings), Settings: b.Settings}
	for _, id := range b.JobIDs {
		j, ok := s.jobs[id]
		if !ok {
			continue
		}
		r := j.rec
		sum.Counts[r.State]++
		if r.Note != "" {
			sum.NeedsYou++
		}
		sum.Received += r.Received
		if r.Size > 0 {
			sum.Total += r.Size
		}
		if !r.StartedAt.IsZero() && (sum.StartedAt.IsZero() || r.StartedAt.Before(sum.StartedAt)) {
			sum.StartedAt = r.StartedAt
		}
		if r.FinishedAt.After(sum.FinishedAt) {
			sum.FinishedAt = r.FinishedAt
		}
		switch r.State {
		case store.StateDone, store.StateFailed, store.StateCanceled:
		default:
			sum.Finished = false
		}
	}
	if !sum.Finished {
		sum.FinishedAt = time.Time{}
	}
	return sum
}

// PauseBatch, ResumeBatch, CancelBatch and RetryBatch apply the action to every job of the batch
// it fits; jobs it doesn't fit (pausing a done job) are left alone.
func (s *Scheduler) PauseBatch(id string) error  { return s.actBatch(id, pause) }
func (s *Scheduler) ResumeBatch(id string) error { return s.actBatch(id, resume) }
func (s *Scheduler) CancelBatch(id string) error { return s.actBatch(id, cancel) }
func (s *Scheduler) RetryBatch(id string) error  { return s.actBatch(id, retry) }

func (s *Scheduler) actBatch(id string, a action) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.batches[id]
	if !ok {
		return fmt.Errorf("batch %s: %w", id, store.ErrNotFound)
	}
	var errs []error
	for _, jid := range b.JobIDs {
		if j, ok := s.jobs[jid]; ok {
			if err := s.apply(j, a); err != nil && !errors.Is(err, ErrInvalidState) {
				errs = append(errs, err)
			}
		}
	}
	s.dispatch()
	s.notify()
	return errors.Join(errs...)
}
