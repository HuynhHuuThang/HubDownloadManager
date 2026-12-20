// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"errors"
	"fmt"
	"slices"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// Forget removes a job (DELETE /jobs/{id}). A running job is stopped first. Its unfinished bytes
// are deleted; a done job's file is kept.
func (s *Scheduler) Forget(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.lookup(id)
	if err != nil {
		return err
	}
	err = s.forget(j)
	s.emit(Event{Kind: JobRemoved, BatchID: j.rec.BatchID, Job: j.rec})
	if b := s.batches[j.rec.BatchID]; b != nil {
		b.JobIDs = slices.DeleteFunc(b.JobIDs, func(jid string) bool { return jid == id })
		if !s.dead {
			err = errors.Join(err, s.store.SaveBatch(*b))
		}
	}
	s.dispatch()
	s.notify()
	return err
}

// ForgetBatch removes a batch and all its jobs (DELETE /batches/{id}), as Forget does for each.
// The jobs go first, so a crash part-way leaves a batch that lists jobs which are gone (skipped
// at load), never jobs whose batch is gone (they would run again).
func (s *Scheduler) ForgetBatch(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.batches[id]
	if !ok {
		return fmt.Errorf("batch %s: %w", id, store.ErrNotFound)
	}
	var errs []error
	for _, jid := range b.JobIDs {
		if j, ok := s.jobs[jid]; ok {
			errs = append(errs, s.forget(j))
		}
	}
	err := errors.Join(errs...)
	if err == nil && !s.dead { // keep the batch record if a job record couldn't be deleted
		err = s.store.DeleteBatch(id)
		if errors.Is(err, store.ErrNotFound) {
			err = nil
		}
	}
	if err == nil {
		delete(s.batches, id)
		s.emit(Event{Kind: BatchRemoved, BatchID: id})
	}
	s.dispatch()
	s.notify()
	return err
}

// forget drops one job from memory and the store. A running job is canceled, and finish deletes
// its .part when the download returns; it sees forgotten and saves nothing. Callers hold mu.
func (s *Scheduler) forget(j *job) error {
	j.forgotten = true
	if j.resolveCancel != nil {
		j.resolveCancel()
	}
	if j.running() {
		j.cancel(errCanceled)
	} else if j.rec.State != store.StateDone {
		s.discard(j)
	}
	delete(s.jobs, j.rec.ID)
	s.order = slices.DeleteFunc(s.order, func(id string) bool { return id == j.rec.ID })
	if s.dead {
		return nil
	}
	if err := s.store.DeleteJob(j.rec.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return s.store.DeleteSecret(j.rec.ID) // a job without one is fine
}
