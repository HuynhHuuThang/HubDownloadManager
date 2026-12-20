// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/category"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/download"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// request turns a job into a download request. A job with a saved path resumes from its checkpoint.
func (s *Scheduler) request(j *job, settings store.BatchSettings) download.Request {
	it := j.rec.Item
	header := http.Header{}
	for name, value := range it.Headers {
		header.Set(name, value)
	}
	req := download.Request{
		URL:    it.URL,
		Header: header,
		PickDir: func(name, servedType string) string {
			return s.placeFile(j, settings, category.Of(name, servedType, it.ContentType))
		},
		FileName:     it.FileName,
		ContentType:  it.ContentType,
		Connections:  settings.ConnectionsPerFile,
		MinPartSize:  settings.MinPartSize,
		Retries:      settings.Retries,
		DynamicSplit: settings.DynamicSplit,
		SplitFloor:   settings.SplitFloor,
		KeepPart:     true, // a paused, stopped or failed job resumes from its .part
		OnCheckpoint: func(cp download.Checkpoint) { s.checkpoint(j, cp) },
		OnProgress:   func(p download.Progress) { s.progress(j, p) },
		Limiter:      &pacer{s: s, j: j, host: hostKey(it.URL), lim: limitsOf(settings)},
	}
	if it.Expect != nil {
		req.ExpectSize, req.ExpectSHA256 = it.Expect.Size, it.Expect.SHA256
	}
	if j.rec.Path != "" {
		req.Resume = &download.Resume{Path: j.rec.Path, Size: j.rec.Size, Validator: j.rec.Validator, Segments: fromStore(j.rec.Segments)}
	}
	return req
}

// placeFile records the file's category, now that its name is known, and returns the folder it goes
// to: the batch's, the category's when the batch sorts by category, then the item's own.
func (s *Scheduler) placeFile(j *job, settings store.BatchSettings, kind string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	j.rec.Category = kind // saved with the checkpoint or the stream record that follows
	dir := settings.Folder
	if settings.CategoryFolders {
		dir = filepath.Join(dir, category.Folder(kind))
	}
	return filepath.Join(dir, filepath.FromSlash(j.rec.Item.Folder)) // listformat checked folder stays inside
}

// guessCategory is an item's category before its download has a name: from the name it was given,
// else its address.
func guessCategory(it listformat.Item) string {
	if download.IsStream(it.URL, it.ContentType) {
		return category.Video
	}
	name := it.FileName
	if name == "" {
		if u, err := url.Parse(it.URL); err == nil {
			name = u.Path
		}
	}
	return category.Of(name, it.ContentType)
}

// Job returns one job's record.
func (s *Scheduler) Job(id string) (store.JobRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.lookup(id)
	if err != nil {
		return store.JobRecord{}, err
	}
	return j.rec, nil
}

// Jobs returns a batch's jobs in queue order, or every job when batchID is empty.
func (s *Scheduler) Jobs(batchID string) []store.JobRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.JobRecord
	for _, id := range s.order {
		if j := s.jobs[id]; batchID == "" || j.rec.BatchID == batchID {
			out = append(out, j.rec)
		}
	}
	return out
}

// Pause stops a queued or running job and keeps its progress.
func (s *Scheduler) Pause(id string) error { return s.act(id, pause) }

// Resume queues a paused job again; it continues where it stopped.
func (s *Scheduler) Resume(id string) error { return s.act(id, resume) }

// Cancel stops a job and deletes its unfinished bytes. A done job's file is never deleted.
func (s *Scheduler) Cancel(id string) error { return s.act(id, cancel) }

// Retry queues a failed or canceled job again. A failed job resumes from its saved progress.
func (s *Scheduler) Retry(id string) error { return s.act(id, retry) }

func (s *Scheduler) act(id string, a action) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.lookup(id)
	if err == nil {
		err = s.apply(j, a)
	}
	s.dispatch()
	s.notify()
	return err
}

type action int

const (
	pause action = iota
	resume
	cancel
	retry
)

func (a action) String() string { return [...]string{"pause", "resume", "cancel", "retry"}[a] }

// apply makes one action happen to one job. A running job is stopped through its context, and
// finish sets its new state when the download returns. Repeating an action that already holds
// (pausing a paused job) is not an error. Callers hold mu.
func (s *Scheduler) apply(j *job, a action) error {
	st := j.rec.State
	switch {
	case a == pause && j.running():
		j.cancel(errPaused)
		return nil
	case a == pause && (st == store.StateQueued || st == store.StateWaiting || st == store.StateResolving):
		j.rec.State = store.StatePaused // a resolving job resolves again after resume, if it still fails
	case a == pause && st == store.StatePaused,
		a == resume && (st == store.StateQueued || st == store.StateResolving || j.running()),
		a == cancel && st == store.StateCanceled:
		return nil
	case a == resume && st == store.StatePaused:
		j.rec.State = store.StateQueued
	case a == cancel && j.running():
		j.cancel(errCanceled)
		return nil
	case a == cancel && st != store.StateDone:
		s.discard(j)
		j.rec.State, j.rec.FinishedAt = store.StateCanceled, time.Now()
	case a == retry && (st == store.StateFailed || st == store.StateCanceled):
		j.rec.State, j.rec.Error, j.rec.HTTPStatus, j.rec.Attempts = store.StateQueued, "", 0, 0
		j.rec.OpenSite = ""
		j.rec.FinishedAt, j.rec.Resolved = time.Time{}, false // a new attempt may resolve again
	default:
		return fmt.Errorf("%s job %s: it is %s: %w", a, j.rec.ID, st, ErrInvalidState)
	}
	if j.rec.State != store.StateResolving {
		j.rec.Note = ""
		if j.resolveCancel != nil {
			j.resolveCancel() // closes the tab; resolveDone sees the new state and keeps it
		}
	}
	return s.save(j)
}
