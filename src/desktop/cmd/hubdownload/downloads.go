// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// The Downloads window's calls (spec v2 contract 12, T36). The page draws; these reach the
// engine for it, each through the link, so an engine that went away is found or started again.

// engineID is what a batch or job id looks like (store.NewID); anything else never reaches a URL.
var engineID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)

// Snapshot is GET /batches and GET /jobs, for the page to load before applying events.
type Snapshot struct {
	Batches []scheduler.Summary `json:"batches"`
	Jobs    []store.JobRecord   `json:"jobs"`
}

// Load is everything the Downloads page shows.
func (a *App) Load() (Snapshot, error) {
	var s Snapshot
	err := a.link.use(func(c *client.Client) error {
		var err error
		if s.Batches, err = c.Batches(); err != nil {
			return err
		}
		s.Jobs, err = c.Jobs("")
		return err
	})
	if s.Batches == nil {
		s.Batches = []scheduler.Summary{}
	}
	if s.Jobs == nil {
		s.Jobs = []store.JobRecord{}
	}
	return s, err
}

// Jobs is one batch's jobs, for a batch that arrived by event (a new batch sends no job events).
func (a *App) Jobs(batchID string) ([]store.JobRecord, error) {
	if !engineID.MatchString(batchID) {
		return nil, errors.New("not a batch id")
	}
	var jobs []store.JobRecord
	err := a.link.use(func(c *client.Client) (err error) {
		jobs, err = c.Jobs(batchID)
		return err
	})
	return jobs, err
}

// actions is what the page may ask, for each kind.
var actions = map[string]map[string]bool{
	"job":   {"pause": true, "resume": true, "cancel": true, "retry": true, "reveal": true, "open": true, "open-site": true},
	"batch": {"pause": true, "resume": true, "cancel": true, "retry": true},
}

// RunAction is a button: kind "job" or "batch", and the action (for a job, reveal: Show in folder; open:
// open the finished file; open-site: open the page that gives the site's cookies in Chrome).
func (a *App) RunAction(kind, id, action string) error {
	if !actions[kind][action] {
		return fmt.Errorf("%s can't be asked to %s", kind, action)
	}
	if !engineID.MatchString(id) {
		return fmt.Errorf("not a %s id", kind)
	}
	return a.link.use(func(c *client.Client) error { return c.Action(kind, id, action) })
}

// SaveReport asks where to save a batch's CSV report, and saves it there. It returns the file's
// path, or "" when the user canceled.
func (a *App) SaveReport(batchID string) (string, error) {
	if !engineID.MatchString(batchID) {
		return "", errors.New("not a batch id")
	}
	if a.savePath == nil {
		return "", errors.New("saving isn't possible yet")
	}
	var data []byte
	if err := a.link.use(func(c *client.Client) (err error) {
		data, err = c.Report(batchID, "csv")
		return err
	}); err != nil {
		return "", err
	}
	path, err := a.savePath("hubdl-report-"+batchID+".csv", "CSV report", "*.csv")
	if err != nil || path == "" {
		return "", err
	}
	if filepath.Ext(path) == "" {
		path += ".csv"
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", fmt.Errorf("save the report: %w", err)
	}
	return path, nil
}

// Job is one job's whole record, for the details panel: its parts (segments) aren't in the events.
func (a *App) Job(id string) (store.JobRecord, error) {
	if !engineID.MatchString(id) {
		return store.JobRecord{}, errors.New("not a job id")
	}
	var job store.JobRecord
	err := a.link.use(func(c *client.Client) (err error) {
		job, err = c.Job(id)
		return err
	})
	return job, err
}

// Cleared is what RemoveDownloads or ClearHistory did.
type Cleared struct {
	Forgotten int `json:"forgotten"`
	Skipped   int `json:"skipped"` // already gone, or (ClearHistory) not downloaded
}

// RemoveDownloads takes the jobs named off the list. A finished file stays; an unfinished download
// stops, and what it has so far is deleted (the page asks first).
func (a *App) RemoveDownloads(ids []string) (Cleared, error) {
	return a.forget(ids, func(store.JobRecord) bool { return true })
}

// ClearHistory is RemoveDownloads for finished downloads only: whatever the page asks, it never stops
// a download or forgets one that failed.
func (a *App) ClearHistory(ids []string) (Cleared, error) {
	return a.forget(ids, func(j store.JobRecord) bool { return j.State == store.StateDone })
}

// forget removes the jobs named that may go. A batch that has none left goes too, in one request
// when all its jobs were named.
func (a *App) forget(ids []string, may func(store.JobRecord) bool) (Cleared, error) {
	named := map[string]bool{}
	for _, id := range ids {
		named[id] = true
	}
	var out Cleared
	err := a.link.use(func(c *client.Client) error {
		out = Cleared{}
		jobs, err := c.Jobs("")
		if err != nil {
			return err
		}
		going, stays := map[string][]string{}, map[string]int{} // per batch
		for _, j := range jobs {
			if named[j.ID] && may(j) {
				going[j.BatchID] = append(going[j.BatchID], j.ID)
			} else {
				stays[j.BatchID]++
			}
		}
		for batch, jobs := range going {
			if stays[batch] == 0 {
				if err := ignoreGone(c.ForgetBatch(batch)); err != nil {
					return err
				}
				out.Forgotten += len(jobs)
				continue
			}
			for _, id := range jobs {
				if err := ignoreGone(c.ForgetJob(id)); err != nil {
					return err
				}
				out.Forgotten++
			}
		}
		return nil
	})
	out.Skipped = len(named) - out.Forgotten
	return out, err
}

// ignoreGone: something that is already gone needs no removing.
func ignoreGone(err error) error {
	var ae *client.APIError
	if errors.As(err, &ae) && ae.Code == "not_found" {
		return nil
	}
	return err
}

// Trashed is what TrashFiles did: how many files went to the Recycle Bin, and why the others didn't.
type Trashed struct {
	Moved  int          `json:"moved"`
	Failed []FileFailed `json:"failed"`
}

// FileFailed is a file that couldn't be moved to the Recycle Bin.
type FileFailed struct {
	ID      string `json:"id"`
	Message string `json:"message"`
}

// TrashFiles moves the finished files of the jobs named to the Recycle Bin and takes them off the
// list; a batch that has none left goes too. A file that can't go stays, with its row.
func (a *App) TrashFiles(ids []string) (Trashed, error) {
	out := Trashed{Failed: []FileFailed{}}
	batches := map[string]bool{}
	for _, id := range ids {
		if !engineID.MatchString(id) {
			out.Failed = append(out.Failed, FileFailed{ID: id, Message: "not a job id"})
			continue
		}
		err := a.link.use(func(c *client.Client) error {
			j, err := c.Job(id)
			if err != nil {
				return err
			}
			batches[j.BatchID] = true
			return c.Action("job", id, "trash")
		})
		var ae *client.APIError
		switch {
		case err == nil:
			out.Moved++
		case errors.As(err, &ae): // the engine's answer about this file; the others may go
			out.Failed = append(out.Failed, FileFailed{ID: id, Message: ae.Message})
		default:
			return out, err
		}
	}
	return out, a.link.use(func(c *client.Client) error {
		for batch := range batches {
			b, err := c.Batch(batch)
			if err == nil && b.Jobs == 0 {
				err = c.ForgetBatch(batch)
			}
			if err := ignoreGone(err); err != nil {
				return err
			}
		}
		return nil
	})
}
