// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

var t0 = time.Date(2026, 11, 14, 18, 0, 0, 0, time.UTC) // the app started

func running(id, name string, needsYou int) scheduler.Summary {
	return scheduler.Summary{ID: id, Name: name, Jobs: 20, NeedsYou: needsYou,
		Counts: map[store.JobState]int{store.StateDownloading: 20 - needsYou, store.StateResolving: needsYou}}
}

func finished(id, name string, at time.Time, done, failed, canceled int) scheduler.Summary {
	return scheduler.Summary{ID: id, Name: name, Jobs: done + failed + canceled, Finished: true, FinishedAt: at,
		Counts: map[store.JobState]int{store.StateDone: done, store.StateFailed: failed, store.StateCanceled: canceled}}
}

func expectOneToast(t *testing.T, got []toast, want toast) {
	t.Helper()
	if len(got) != 1 || got[0].Title != want.Title || got[0].Body != want.Body || got[0].Batch != want.Batch {
		t.Fatalf("toasts = %+v, want one %+v", got, want)
	}
}

func expectNoToasts(t *testing.T, got []toast) {
	t.Helper()
	if len(got) != 0 {
		t.Fatalf("toasts = %+v, want none", got)
	}
}

// A batch that finishes says so: "20 files done", or "18 done, 2 failed" (spec v2 contract 12).
func TestNotifyFinished(t *testing.T) {
	n := newNotifier(t0)
	expectNoToasts(t, n.batch(running("b1", "Films", 0), t0.Add(time.Second)))
	expectOneToast(t, n.batch(finished("b1", "Films", t0.Add(time.Minute), 20, 0, 0), t0.Add(time.Minute)),
		toast{Title: "Download finished", Body: "Films: 20 files done", Batch: "b1"})
	// The stream sends every summary again when it reopens: nothing new to say.
	expectNoToasts(t, n.batch(finished("b1", "Films", t0.Add(time.Minute), 20, 0, 0), t0.Add(5*time.Minute)))

	expectOneToast(t, n.batch(finished("b2", "", t0.Add(time.Minute), 18, 2, 0), t0.Add(time.Minute)),
		toast{Title: "Download finished with failures", Body: "Batch b2: 18 done, 2 failed", Batch: "b2"})
	expectOneToast(t, n.batch(finished("b6", "Mostly", t0.Add(time.Minute), 19, 1, 0), t0.Add(time.Minute)),
		toast{Title: "Download finished with failures", Body: "Mostly: 19 done, 1 failed", Batch: "b6"})
	expectOneToast(t, n.batch(finished("b3", "One", t0.Add(time.Minute), 1, 0, 3), t0.Add(time.Minute)),
		toast{Title: "Download finished", Body: "One: 1 file done, 3 canceled", Batch: "b3"})
	expectOneToast(t, n.batch(finished("b4", "Bad", t0.Add(time.Minute), 0, 2, 1), t0.Add(time.Minute)),
		toast{Title: "Download finished with failures", Body: "Bad: 0 done, 2 failed, 1 canceled", Batch: "b4"})
	// Everything canceled: the user did that, nothing to tell.
	expectNoToasts(t, n.batch(finished("b5", "Gone", t0.Add(time.Minute), 0, 0, 4), t0.Add(time.Minute)))
}

// A batch that finished before the app started is old news, whenever its summary comes; one that
// finished while the stream was closed (the engine restarted) is told when it comes back.
func TestNotifyOnlyWhatFinishedSinceTheAppStarted(t *testing.T) {
	n := newNotifier(t0)
	expectNoToasts(t, n.batch(finished("old", "Old", t0.Add(-time.Second), 3, 0, 0), t0.Add(time.Second)))
	expectOneToast(t, n.batch(finished("gap", "Gap", t0.Add(30*time.Second), 3, 0, 0), t0.Add(time.Minute)),
		toast{Title: "Download finished", Body: "Gap: 3 files done", Batch: "gap"})
	// Retried and finished again: a new finish, so a new toast (after its minute).
	expectNoToasts(t, n.batch(running("old", "Old", 0), t0.Add(time.Hour)))
	expectOneToast(t, n.batch(finished("old", "Old", t0.Add(time.Hour+time.Minute), 3, 0, 0), t0.Add(time.Hour+time.Minute)),
		toast{Title: "Download finished", Body: "Old: 3 files done", Batch: "old"})
}

// A job that needs the user says so once, and again only when more do.
func TestNotifyNeedsYou(t *testing.T) {
	n := newNotifier(t0)
	expectOneToast(t, n.batch(running("b1", "Pages", 1), t0), toast{Title: "A download needs you", Body: "Pages: 1 file needs you in Chrome", Batch: "b1"})
	expectNoToasts(t, n.batch(running("b1", "Pages", 1), t0.Add(2*time.Minute)))
	expectNoToasts(t, n.batch(running("b1", "Pages", 0), t0.Add(3*time.Minute)))
	expectOneToast(t, n.batch(running("b1", "Pages", 2), t0.Add(4*time.Minute)), toast{Title: "A download needs you", Body: "Pages: 2 files need you in Chrome", Batch: "b1"})
}

// Never more than one toast per batch per minute: a later one waits, and the latest goes when
// the minute is up. One that asked for the user is dropped once nothing needs them.
func TestNotifyAtMostOnePerBatchPerMinute(t *testing.T) {
	n := newNotifier(t0)
	expectOneToast(t, n.batch(running("b1", "A", 1), t0), toast{Title: "A download needs you", Body: "A: 1 file needs you in Chrome", Batch: "b1"})
	expectNoToasts(t, n.batch(running("b1", "A", 2), t0.Add(10*time.Second)))                                // held
	expectNoToasts(t, n.batch(finished("b1", "A", t0.Add(20*time.Second), 2, 0, 0), t0.Add(20*time.Second))) // replaces it
	expectNoToasts(t, n.takeDueToasts(t0.Add(59*time.Second)))
	expectOneToast(t, n.takeDueToasts(t0.Add(60*time.Second)), toast{Title: "Download finished", Body: "A: 2 files done", Batch: "b1"})
	expectNoToasts(t, n.takeDueToasts(t0.Add(5*time.Minute)))

	// Other batches aren't held by b1's minute.
	expectOneToast(t, n.batch(running("b2", "B", 1), t0.Add(61*time.Second)), toast{Title: "A download needs you", Body: "B: 1 file needs you in Chrome", Batch: "b2"})
	expectNoToasts(t, n.batch(running("b2", "B", 2), t0.Add(70*time.Second))) // held
	expectNoToasts(t, n.batch(running("b2", "B", 0), t0.Add(80*time.Second))) // the user saw to it: dropped
	expectNoToasts(t, n.takeDueToasts(t0.Add(3*time.Minute)))

	// A forgotten batch's held toast goes with it.
	expectNoToasts(t, n.batch(finished("b2", "B", t0.Add(90*time.Second), 2, 0, 0), t0.Add(90*time.Second)))
	n.removed("b2")
	expectNoToasts(t, n.takeDueToasts(t0.Add(time.Hour)))
}

// The watcher passes batch summaries to the notifier, and adds up the speeds of the jobs moving
// bytes for the tray.
func TestWatcher(t *testing.T) {
	var shown []toast
	w := newWatcher(t0, func(t toast) { shown = append(shown, t) })
	ev := func(name string, v any) pageEvent {
		data, _ := json.Marshal(v)
		return pageEvent{Name: name, Data: data}
	}
	job := func(id string, state store.JobState, speed int64) pageEvent {
		return ev("job", map[string]any{"id": id, "batchId": "b1", "state": state, "speed": speed})
	}
	now := t0.Add(time.Minute)
	w.event(pageEvent{Name: "reload"}, now)
	w.event(job("j1", store.StateDownloading, 1000), now)
	w.event(job("j2", store.StateDownloading, 500), now)
	w.event(job("j3", store.StateQueued, 0), now)
	if s := w.speed(); s != 1500 {
		t.Fatalf("speed = %d, want 1500", s)
	}
	w.event(job("j1", store.StateDownloading, 3000), now) // newer progress replaces
	w.event(job("j2", store.StatePaused, 500), now)       // not moving bytes
	if s := w.speed(); s != 3000 {
		t.Fatalf("speed = %d, want 3000", s)
	}
	w.event(ev("job", map[string]any{"id": "j1", "batchId": "b1", "removed": true}), now)
	if s := w.speed(); s != 0 {
		t.Fatalf("speed after removal = %d", s)
	}
	w.event(job("j4", store.StateDownloading, 700), now)
	w.event(pageEvent{Name: "reload"}, now) // a fresh snapshot follows
	if s := w.speed(); s != 0 {
		t.Fatalf("speed after reload = %d", s)
	}

	w.event(ev("batch", finished("b1", "Films", now, 2, 0, 0)), now)
	w.event(ev("batch", map[string]any{"id": "b9", "removed": true}), now)
	w.event(pageEvent{Name: "log", Data: json.RawMessage(`{}`)}, now) // not the watcher's
	w.event(pageEvent{Name: "batch", Data: json.RawMessage(`not json`)}, now)
	want := []toast{{Title: "Download finished", Body: "Films: 2 files done", Batch: "b1", kind: "finished"}}
	if !reflect.DeepEqual(shown, want) {
		t.Fatalf("shown = %+v, want %+v", shown, want)
	}

	// A held toast goes on a tick once its minute is up.
	w.event(ev("batch", running("b1", "Films", 1)), now.Add(10*time.Second))
	w.tick(now.Add(30 * time.Second))
	if len(shown) != 1 {
		t.Fatalf("shown early: %+v", shown)
	}
	w.tick(now.Add(time.Minute))
	if len(shown) != 2 || shown[1].Title != "A download needs you" {
		t.Fatalf("shown = %+v", shown)
	}
}

// A click names its batch in the Downloads page's address, new each time.
func TestBatchURL(t *testing.T) {
	if got := batchURL("20261114-170000-abcdef", time.UnixMilli(1794663154111)); got != "/index.html#batch=20261114-170000-abcdef&at=1794663154111" {
		t.Fatalf("batchURL = %q", got)
	}
}
