// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// The app's notifications (spec v2 contract 12, T38): Windows toasts for a batch that finished, a
// batch that finished with failures, and a job that needs the user (resolve in browser, contract
// 8). Clicking one opens the window on that batch. Never more than one per batch per minute: a
// toast that comes sooner waits, and the latest one goes when the minute is up.

// toastGap is the least time between two toasts about the same batch.
const toastGap = time.Minute

// toast is one notification: what it says, and the batch a click opens ("" for none).
type toast struct {
	Title string
	Body  string
	Batch string
	kind  string // "finished" or "needsYou": a held needsYou toast is dropped once nothing needs the user
}

// notifier turns batch summaries, as the event stream sends them, into toasts. It isn't safe for
// concurrent use: the watcher holds it under its lock.
type notifier struct {
	since   time.Time // when the app started: a batch that finished before it is old news
	seen    map[string]*told
	pending map[string]toast // toasts waiting for their batch's gap
}

// told is what the notifier last knew and said about one batch.
type told struct {
	finishedAt time.Time // the finish already told about, or seen as old news
	needsYou   int       // how many jobs needed the user in the last summary
	sent       time.Time // when its last toast went
}

func newNotifier(since time.Time) *notifier {
	return &notifier{since: since, seen: map[string]*told{}, pending: map[string]toast{}}
}

// batch takes a batch's summary and returns the toasts to show now. The stream sends every
// batch's summary again each time it opens, so a summary already told about says nothing new.
func (n *notifier) batch(s scheduler.Summary, now time.Time) []toast {
	t := n.seen[s.ID]
	if t == nil {
		t = &told{}
		n.seen[s.ID] = t
	}
	var out *toast
	if s.NeedsYou > t.needsYou {
		out = needsYouToast(s)
	}
	t.needsYou = s.NeedsYou
	if p, ok := n.pending[s.ID]; ok && p.kind == "needsYou" && s.NeedsYou == 0 {
		delete(n.pending, s.ID) // the user already did what it asked
	}
	if s.Finished && !s.FinishedAt.IsZero() && !s.FinishedAt.Equal(t.finishedAt) {
		t.finishedAt = s.FinishedAt
		if !s.FinishedAt.Before(n.since) {
			out = finishedToast(s) // nil when every job was canceled: the user did that themselves
		}
	}
	if out == nil {
		return nil
	}
	if !t.sent.IsZero() && now.Sub(t.sent) < toastGap {
		n.pending[s.ID] = *out
		return nil
	}
	t.sent = now
	delete(n.pending, s.ID)
	return []toast{*out}
}

// removed forgets a batch that was forgotten in the engine.
func (n *notifier) removed(id string) {
	delete(n.seen, id)
	delete(n.pending, id)
}

// takeDueToasts returns the held toasts whose gap is over.
func (n *notifier) takeDueToasts(now time.Time) []toast {
	var out []toast
	for id, p := range n.pending {
		if t := n.seen[id]; t == nil || now.Sub(t.sent) >= toastGap {
			if t != nil {
				t.sent = now
			}
			delete(n.pending, id)
			out = append(out, p)
		}
	}
	return out
}

// batchLabel names a batch in a toast: its name, or its id.
func batchLabel(s scheduler.Summary) string {
	if name := strings.TrimSpace(s.Name); name != "" {
		return name
	}
	return "Batch " + s.ID
}

func files(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

// finishedToast is "20 files done", or "18 done, 2 failed" (spec v2 contract 12).
func finishedToast(s scheduler.Summary) *toast {
	done, failed, canceled := s.Counts[store.StateDone], s.Counts[store.StateFailed], s.Counts[store.StateCanceled]
	if done == 0 && failed == 0 {
		return nil
	}
	t := &toast{Title: "Download finished", Body: batchLabel(s) + ": " + files(done) + " done", Batch: s.ID, kind: "finished"}
	if failed > 0 {
		t.Title = "Download finished with failures"
		t.Body = fmt.Sprintf("%s: %d done, %d failed", batchLabel(s), done, failed)
	}
	if canceled > 0 {
		t.Body += fmt.Sprintf(", %d canceled", canceled)
	}
	return t
}

func needsYouToast(s scheduler.Summary) *toast {
	verb := "needs"
	if s.NeedsYou != 1 {
		verb = "need"
	}
	return &toast{Title: "A download needs you", Batch: s.ID, kind: "needsYou",
		Body: fmt.Sprintf("%s: %s %s you in Chrome", batchLabel(s), files(s.NeedsYou), verb)}
}

// watcher reads the engine's events as the forwarder gets them: batch summaries for the
// notifications, and job speeds for the tray's tooltip.
type watcher struct {
	show func(toast) // shows a toast (the notifications service in the real app)

	mu     sync.Mutex
	notes  *notifier
	speeds map[string]int64 // job id → bytes per second, for jobs moving bytes
}

func newWatcher(since time.Time, show func(toast)) *watcher {
	return &watcher{show: show, notes: newNotifier(since), speeds: map[string]int64{}}
}

// event takes one engine event ("reload" when the stream (re)opens: a fresh snapshot follows).
func (w *watcher) event(ev pageEvent, now time.Time) {
	var out []toast
	w.mu.Lock()
	switch ev.Name {
	case "reload":
		clear(w.speeds)
	case "batch":
		var s struct {
			scheduler.Summary
			Removed bool `json:"removed"`
		}
		if json.Unmarshal(ev.Data, &s) == nil && s.ID != "" {
			if s.Removed {
				w.notes.removed(s.ID)
			} else {
				out = w.notes.batch(s.Summary, now)
			}
		}
	case "job":
		var j struct {
			ID      string         `json:"id"`
			State   store.JobState `json:"state"`
			Speed   int64          `json:"speed"`
			Removed bool           `json:"removed"`
		}
		if json.Unmarshal(ev.Data, &j) == nil && j.ID != "" {
			if j.Removed || j.State != store.StateDownloading || j.Speed <= 0 {
				delete(w.speeds, j.ID)
			} else {
				w.speeds[j.ID] = j.Speed
			}
		}
	}
	w.mu.Unlock()
	for _, t := range out {
		w.show(t)
	}
}

// tick shows the held toasts whose minute is up.
func (w *watcher) tick(now time.Time) {
	w.mu.Lock()
	out := w.notes.takeDueToasts(now)
	w.mu.Unlock()
	for _, t := range out {
		w.show(t)
	}
}

// speed is every download's speed together, in bytes per second.
func (w *watcher) speed() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	var sum int64
	for _, s := range w.speeds {
		sum += s
	}
	return sum
}
