// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/api"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// fakeEngine plays `hubdl serve` for a test: start runs a real engine (api.Run) on dir in this
// process, counting how often the app asked for one. Every engine it started is stopped when the
// test ends.
type fakeEngine struct {
	t      *testing.T
	dir    string
	starts atomic.Int32

	last     *engineRun
	mu       sync.Mutex // guards last and revealed: an app's goroutine may start an engine
	revealed []string   // what Show in folder was asked to show (Explorer never opens in a test)
	opened   []string   // what Open was asked to open
	stuck    string     // a file the Recycle Bin refuses; the others are deleted, so tests leave nothing in it
}

// engineRun is one api.Run; done closes when it returns, and err is what it returned.
type engineRun struct {
	done chan struct{}
	err  error
}

func newFakeEngine(t *testing.T) *fakeEngine {
	return &fakeEngine{t: t, dir: t.TempDir()}
}

func (f *fakeEngine) start() error {
	f.starts.Add(1)
	ctx, stop := context.WithCancel(context.Background())
	run := &engineRun{done: make(chan struct{})}
	f.mu.Lock()
	f.last = run
	f.mu.Unlock()
	go func() {
		run.err = api.Run(ctx, api.RunConfig{Dir: f.dir, Version: "9.9.9", Scheduler: scheduler.Options{}, Log: io.Discard,
			Reveal: func(path string) error {
				f.mu.Lock()
				f.revealed = append(f.revealed, path)
				f.mu.Unlock()
				return nil
			},
			OpenFile: func(path string) error {
				f.mu.Lock()
				defer f.mu.Unlock()
				f.opened = append(f.opened, path)
				return nil
			},
			TrashFile: func(path string) error {
				f.mu.Lock()
				defer f.mu.Unlock()
				if path == f.stuck {
					return errors.New("it may be open in a program")
				}
				return os.Remove(path)
			}})
		close(run.done)
	}()
	f.t.Cleanup(func() {
		stop()
		select {
		case <-run.done:
		case <-time.After(20 * time.Second):
			f.t.Error("an engine didn't stop")
		}
	})
	return nil
}

// stopped waits for the latest engine to return, as a crashed process would have, lock and all.
func (f *fakeEngine) stopped() error {
	f.t.Helper()
	f.mu.Lock()
	last := f.last
	f.mu.Unlock()
	select {
	case <-last.done:
		return last.err
	case <-time.After(10 * time.Second):
		f.t.Fatal("Run didn't return")
		return nil
	}
}

func (f *fakeEngine) link() *link {
	return &link{dir: f.dir, start: f.start, wait: 10 * time.Second}
}

// With no engine running, the app starts one, and the status line says connected, with the
// engine's version and that the app started it.
func TestStatusStartsTheEngine(t *testing.T) {
	f := newFakeEngine(t)
	l := f.link()
	s := l.Status()
	if !s.Connected || s.Version != "9.9.9" || !s.Started || s.Active != 0 || s.Error != "" {
		t.Fatalf("status = %+v", s)
	}
	if s := l.Status(); !s.Connected || f.starts.Load() != 1 {
		t.Fatalf("second status = %+v after %d starts; want connected after 1", s, f.starts.Load())
	}
}

// An engine that was already running is used, not started again, and the status says so.
func TestStatusUsesARunningEngine(t *testing.T) {
	f := newFakeEngine(t)
	f.start()
	waitFor(t, func() bool { _, err := client.Connect(f.dir); return err == nil })
	l := f.link()
	s := l.Status()
	if !s.Connected || s.Started || f.starts.Load() != 1 {
		t.Fatalf("status = %+v after %d starts; want connected, not started by the app", s, f.starts.Load())
	}
}

// When the engine goes away (killed, crashed), the next status starts it again.
func TestStatusRestartsAnEngineThatWentAway(t *testing.T) {
	f := newFakeEngine(t)
	l := f.link()
	if s := l.Status(); !s.Connected {
		t.Fatalf("status = %+v", s)
	}
	stopEngine(t, f.dir)
	if err := f.stopped(); err != nil {
		t.Fatalf("the first engine stopped with %v", err)
	}
	if s := l.Status(); !s.Connected || f.starts.Load() != 2 {
		t.Fatalf("status after the engine went = %+v, %d starts; want connected after a second start", s, f.starts.Load())
	}
}

// "Started by HubDownload" is about the engine the app is connected to now: after the app's engine
// went away and something else (hubdl, the Chrome relay) started the next one, it isn't shown.
func TestStartedSaysWhoStartedTheCurrentEngine(t *testing.T) {
	f := newFakeEngine(t)
	l := f.link()
	if s := l.Status(); !s.Started {
		t.Fatalf("status = %+v, want started by the app", s)
	}
	stopEngine(t, f.dir)
	if err := f.stopped(); err != nil {
		t.Fatal(err)
	}
	f.start() // someone else starts it
	waitFor(t, func() bool { _, err := client.Connect(f.dir); return err == nil })
	if s := l.Status(); !s.Connected || s.Started || f.starts.Load() != 2 {
		t.Fatalf("status = %+v after %d starts; want connected, not started by the app", s, f.starts.Load())
	}
}

// A start that fails shows its reason on the status line.
func TestStatusShowsWhyTheEngineDidNotStart(t *testing.T) {
	l := &link{dir: t.TempDir(), start: func() error { return errors.New("hubdl.exe isn't next to hubdownload.exe") }, wait: time.Second}
	s := l.Status()
	if s.Connected || !strings.Contains(s.Error, "hubdl.exe isn't next to hubdownload.exe") {
		t.Fatalf("status = %+v", s)
	}
}

// Exit's Stop stops the engine and waits for it, and afterwards nothing starts it again: a
// status poll from the window that lands during Exit must not bring the engine back.
func TestStopStopsTheEngineForGood(t *testing.T) {
	f := newFakeEngine(t)
	l := f.link()
	if s := l.Status(); !s.Connected {
		t.Fatalf("status = %+v", s)
	}
	if err := l.Stop(10 * time.Second); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, err := client.Connect(f.dir); err == nil {
		t.Fatal("the engine still answers after Stop returned")
	}
	if err := f.stopped(); err != nil {
		t.Fatalf("the engine stopped with %v", err)
	}
	if s := l.Status(); s.Connected || f.starts.Load() != 1 || !strings.Contains(s.Error, "exiting") {
		t.Fatalf("status after Stop = %+v, %d starts; want not connected, no new start", s, f.starts.Load())
	}
	if n := l.Active(); n != -1 {
		t.Fatalf("Active after Stop = %d, want -1", n)
	}
}

// Stop with no engine running is fine: Exit just quits.
func TestStopWithoutAnEngine(t *testing.T) {
	l := &link{dir: t.TempDir(), start: func() error { t.Fatal("Stop must not start an engine"); return nil }}
	if err := l.Stop(time.Second); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

// Active finds an engine the app hasn't connected to yet, and never starts one.
func TestActiveNeverStartsAnEngine(t *testing.T) {
	l := &link{dir: t.TempDir(), start: func() error { t.Fatal("Active must not start an engine"); return nil }}
	if n := l.Active(); n != -1 {
		t.Fatalf("Active with no engine = %d, want -1", n)
	}
	f := newFakeEngine(t)
	f.link().Status() // starts it
	if n := (&link{dir: f.dir}).Active(); n != 0 {
		t.Fatalf("Active on an idle engine = %d, want 0", n)
	}
}

// Exit asks only about jobs still on their way: not done, failed, paused or canceled ones.
func TestActiveJobs(t *testing.T) {
	batches := []scheduler.Summary{
		{Counts: map[store.JobState]int{store.StateDone: 5, store.StateDownloading: 2, store.StateQueued: 3}},
		{Counts: map[store.JobState]int{store.StateFailed: 1, store.StatePaused: 4, store.StateCanceled: 2}},
		{Counts: map[store.JobState]int{store.StateWaiting: 1, store.StateProbing: 1, store.StateVerifying: 1, store.StateResolving: 1}},
	}
	if n := activeJobs(batches); n != 9 {
		t.Fatalf("activeJobs = %d, want 9", n)
	}
	if n := activeJobs(nil); n != 0 {
		t.Fatalf("activeJobs(nil) = %d", n)
	}
}

func TestTrayOnly(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"--tray"}, true},
		{[]string{"-tray"}, true},
		{[]string{"--other", "--tray"}, true},
		{[]string{"--trayx"}, false},
		{[]string{"tray"}, false},
	} {
		if got := trayOnly(c.args); got != c.want {
			t.Errorf("trayOnly(%q) = %v, want %v", c.args, got, c.want)
		}
	}
}

func TestExitQuestion(t *testing.T) {
	if q := exitQuestion(1); !strings.HasPrefix(q, "1 download is still") || !strings.HasSuffix(q, "Exit anyway?") {
		t.Errorf("exitQuestion(1) = %q", q)
	}
	if q := exitQuestion(3); !strings.HasPrefix(q, "3 downloads are still") {
		t.Errorf("exitQuestion(3) = %q", q)
	}
}

// stopEngine stops dir's engine the way a crash would look to the app: it simply goes away.
func stopEngine(t *testing.T, dir string) {
	t.Helper()
	c, err := client.Connect(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Shutdown(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { _, err := client.Connect(dir); return err != nil })
}

// waitFor polls cond for up to 10 s.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting")
}
