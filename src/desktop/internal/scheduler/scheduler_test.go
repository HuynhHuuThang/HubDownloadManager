// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/download"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// quick keeps retries and checkpoints fast in tests.
var quick = Options{Download: download.Options{RetryDelay: time.Millisecond, CheckpointEvery: 20 * time.Millisecond}}

type env struct {
	t      *testing.T
	srv    *testserver.Server
	store  *store.Store
	folder string // where files land
}

func newEnv(t *testing.T, maxActiveFiles int) *env {
	t.Helper()
	srv := testserver.New()
	t.Cleanup(srv.Close)
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	settings := store.Defaults()
	settings.MaxActiveFiles = maxActiveFiles
	if err := st.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	return &env{t: t, srv: srv, store: st, folder: t.TempDir()}
}

func (e *env) open() *Scheduler {
	e.t.Helper()
	s, err := New(e.store, quick)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(s.Close)
	return s
}

// settings are the batch settings: the defaults, with files going straight to e.folder
// (category_test.go turns the category folders on).
func (e *env) settings(change func(*store.BatchSettings)) store.BatchSettings {
	b := store.BatchSettings{Settings: store.Defaults()}
	b.Folder, b.CategoryFolders = e.folder, false
	if change != nil {
		change(&b)
	}
	return b
}

func list(urls ...string) *listformat.List {
	l := &listformat.List{Format: listformat.Format, Version: listformat.Version}
	for _, u := range urls {
		l.Items = append(l.Items, listformat.Item{URL: u})
	}
	return l
}

func (e *env) add(s *Scheduler, l *listformat.List, settings store.BatchSettings) store.BatchRecord {
	e.t.Helper()
	b, err := s.AddBatch(l, settings, "test")
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

// wait blocks until cond holds, re-checking on every change, or fails after 20 s.
func wait(t *testing.T, s *Scheduler, what string, cond func() bool) {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		changed := s.Changed()
		if cond() {
			return
		}
		select {
		case <-changed:
		case <-deadline:
			t.Fatalf("timed out waiting until %s", what)
		}
	}
}

func finished(t *testing.T, s *Scheduler, batchID string) Summary {
	t.Helper()
	var sum Summary
	wait(t, s, "the batch finishes", func() bool {
		var err error
		sum, err = s.Batch(batchID)
		return err == nil && sum.Finished
	})
	return sum
}

func jobOf(t *testing.T, s *Scheduler, id string) store.JobRecord {
	t.Helper()
	j, err := s.Job(id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func assertContent(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s: %d bytes, want %d; content differs", filepath.Base(path), len(got), len(want))
	}
}

func sent(srv *testserver.Server, paths []string) int {
	n := 0
	for _, p := range paths {
		for _, r := range srv.Requests(p) {
			n += r.Sent
		}
	}
	return n
}

// Spec #2, first half: never more files in progress than maxActiveFiles, for the global limit and
// for a batch's own lower one.
func TestMaxActiveFiles(t *testing.T) {
	for _, tc := range []struct {
		name          string
		global, batch int
		want          int
	}{
		{"global limit", 3, 64, 3},
		{"batch limit below the global one", 3, 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, tc.global)
			content := testserver.Bytes(128 * 1024)
			var urls []string
			for i := range 8 {
				urls = append(urls, e.srv.Handle(fmt.Sprintf("/f%d.bin", i), &testserver.File{Content: content, BytesPerSecond: 512 * 1024}))
			}
			s := e.open()
			b := e.add(s, list(urls...), e.settings(func(b *store.BatchSettings) { b.MaxActiveFiles = tc.batch }))

			sum := finished(t, s, b.ID)
			if sum.Counts[store.StateDone] != 8 {
				t.Fatalf("counts = %v", sum.Counts)
			}
			if got := e.srv.MaxFilesInProgress(); got != tc.want {
				t.Fatalf("the server saw %d files in progress at once, want exactly %d", got, tc.want)
			}
		})
	}
}

// Spec #4: 100 items with 10 failing gives 90 done and 10 failed with their status; retrying a
// fixed item works.
func TestFailuresKeepTheirStatusAndRetryWorks(t *testing.T) {
	e := newEnv(t, 8)
	content := testserver.Bytes(4096)
	var urls []string
	for i := range 100 {
		path := fmt.Sprintf("/item%03d.bin", i)
		if i%10 != 3 { // items 3, 13, 23… are missing: 404
			e.srv.Handle(path, &testserver.File{Content: content})
		}
		urls = append(urls, e.srv.URL+path)
	}
	s := e.open()
	b := e.add(s, list(urls...), e.settings(nil))

	sum := finished(t, s, b.ID)
	if sum.Counts[store.StateDone] != 90 || sum.Counts[store.StateFailed] != 10 {
		t.Fatalf("counts = %v, want 90 done and 10 failed", sum.Counts)
	}
	var failed store.JobRecord
	for _, j := range s.Jobs(b.ID) {
		if j.State == store.StateFailed {
			if j.HTTPStatus != 404 || !strings.Contains(j.Error, "404") {
				t.Fatalf("failed job: status %d, error %q", j.HTTPStatus, j.Error)
			}
			failed = j
		}
	}

	// Fix the item on the server, then retry it.
	e.srv.Handle(strings.TrimPrefix(failed.Item.URL, e.srv.URL), &testserver.File{Content: content})
	if err := s.Retry(failed.ID); err != nil {
		t.Fatal(err)
	}
	wait(t, s, "the retried job is done", func() bool { return jobOf(t, s, failed.ID).State == store.StateDone })
	j := jobOf(t, s, failed.ID)
	if j.HTTPStatus != 0 || j.Error != "" {
		t.Fatalf("the retried job still shows the old failure: %+v", j)
	}
	assertContent(t, j.Path, content)
}

// Spec #5: stop the engine mid-batch, start it again, and the batch completes from where it
// was; the server sends at most 1.1x the bytes. A hard kill loses up to one checkpoint interval
// forURL progress; a clean close loses nothing.
func TestRestartResumes(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop func(*Scheduler)
	}{
		{"killed", (*Scheduler).kill},
		{"closed", (*Scheduler).Close},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, 3)
			content := testserver.Bytes(2 << 20)
			var urls, paths []string
			for i := range 3 {
				path := fmt.Sprintf("/big%d.bin", i)
				urls = append(urls, e.srv.Handle(path, &testserver.File{Content: content, ETag: `"v1"`, BytesPerSecond: 1 << 20}))
				paths = append(paths, path)
			}
			s := e.open()
			b := e.add(s, list(urls...), e.settings(nil))
			total := int64(3 * len(content))
			wait(t, s, "40 % is downloaded", func() bool {
				sum, _ := s.Batch(b.ID)
				return sum.Received >= total*4/10
			})
			tc.stop(s)

			// What the next start finds on disk: every job resumable. A kill leaves the last saved
			// state ("downloading"); a clean close has already put the jobs back in the queue.
			for _, j := range mustJobs(t, e.store) {
				if j.Path == "" || len(j.Segments) == 0 || tc.name == "closed" && j.State != store.StateQueued {
					t.Fatalf("after the stop, job %s is %s with %d segments; want resumable", j.ID, j.State, len(j.Segments))
				}
			}

			s2 := e.open()
			finished(t, s2, b.ID)
			for _, j := range s2.Jobs(b.ID) {
				if j.State != store.StateDone {
					t.Fatalf("job %s: %s %s", j.ID, j.State, j.Error)
				}
				assertContent(t, j.Path, content)
			}
			if got := sent(e.srv, paths); got > int(total)*11/10 {
				t.Fatalf("the server sent %d bytes for %d (%.2fx), more than 1.1x", got, total, float64(got)/float64(total))
			} else {
				t.Logf("the server sent %.3fx the bytes", float64(got)/float64(total))
			}
		})
	}
}

func mustJobs(t *testing.T, st *store.Store) []store.JobRecord {
	t.Helper()
	jobs, err := st.Jobs()
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

func TestPauseAndResume(t *testing.T) {
	e := newEnv(t, 3)
	content := testserver.Bytes(1 << 20)
	url := e.srv.Handle("/clip.bin", &testserver.File{Content: content, ETag: `"v1"`, BytesPerSecond: 512 * 1024})
	s := e.open()
	b := e.add(s, list(url), e.settings(nil))
	id := b.JobIDs[0]

	wait(t, s, "some bytes arrive", func() bool { return jobOf(t, s, id).Received > 0 })
	if err := s.Pause(id); err != nil {
		t.Fatal(err)
	}
	wait(t, s, "the job is paused", func() bool { return jobOf(t, s, id).State == store.StatePaused })
	j := jobOf(t, s, id)
	if _, err := os.Stat(j.Path + ".part"); err != nil {
		t.Fatalf("pausing deleted the .part: %v", err)
	}
	if err := s.Resume(id); err != nil {
		t.Fatal(err)
	}
	finished(t, s, b.ID)
	assertContent(t, jobOf(t, s, id).Path, content)
	if got := sent(e.srv, []string{"/clip.bin"}); got > len(content)*11/10 {
		t.Fatalf("server sent %d bytes for %d across the pause", got, len(content))
	}
}

func TestCancel(t *testing.T) {
	e := newEnv(t, 1)
	content := testserver.Bytes(1 << 20)
	slow := e.srv.Handle("/slow.bin", &testserver.File{Content: content, BytesPerSecond: 256 * 1024})
	next := e.srv.Handle("/next.bin", &testserver.File{Content: content, BytesPerSecond: 256 * 1024})
	s := e.open()
	b := e.add(s, list(slow, next), e.settings(nil))
	running, queued := b.JobIDs[0], b.JobIDs[1]

	wait(t, s, "the first job has bytes", func() bool { return jobOf(t, s, running).Received > 0 })
	if err := s.Cancel(queued); err != nil { // never started: just canceled
		t.Fatal(err)
	}
	if err := s.Cancel(running); err != nil {
		t.Fatal(err)
	}
	wait(t, s, "the job is canceled", func() bool { return jobOf(t, s, running).State == store.StateCanceled })
	j := jobOf(t, s, running)
	for _, p := range []string{j.Path, j.Path + ".part"} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still exists after cancel", filepath.Base(p))
		}
	}
	if st := jobOf(t, s, queued).State; st != store.StateCanceled {
		t.Fatalf("the queued job is %s", st)
	}
	if len(e.srv.Requests("/next.bin")) != 0 {
		t.Fatal("a canceled job that was still queued made requests")
	}
}

func TestActionsCheckTheState(t *testing.T) {
	e := newEnv(t, 3)
	url := e.srv.Handle("/a.bin", &testserver.File{Content: testserver.Bytes(1024)})
	s := e.open()
	b := e.add(s, list(url), e.settings(nil))
	finished(t, s, b.ID)
	id := b.JobIDs[0]

	for name, act := range map[string]func(string) error{"pause": s.Pause, "resume": s.Resume, "cancel": s.Cancel, "retry": s.Retry} {
		if err := act(id); !errors.Is(err, ErrInvalidState) {
			t.Errorf("%s on a done job: err = %v, want ErrInvalidState", name, err)
		}
	}
	if err := s.Pause("20261104-093000-ffffff"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown job: err = %v, want ErrNotFound", err)
	}
	if _, err := os.Stat(jobOf(t, s, id).Path); err != nil {
		t.Fatalf("the done file must be kept: %v", err)
	}
}

func TestBatchActions(t *testing.T) {
	e := newEnv(t, 1)
	content := testserver.Bytes(512 * 1024)
	var urls []string
	for i := range 3 {
		urls = append(urls, e.srv.Handle(fmt.Sprintf("/b%d.bin", i), &testserver.File{Content: content, ETag: `"v1"`, BytesPerSecond: 512 * 1024}))
	}
	s := e.open()
	b := e.add(s, list(urls...), e.settings(nil))
	wait(t, s, "the first job has bytes", func() bool { return jobOf(t, s, b.JobIDs[0]).Received > 0 })

	if err := s.PauseBatch(b.ID); err != nil {
		t.Fatal(err)
	}
	wait(t, s, "every job is paused", func() bool {
		sum, _ := s.Batch(b.ID)
		return sum.Counts[store.StatePaused] == 3
	})
	if err := s.ResumeBatch(b.ID); err != nil {
		t.Fatal(err)
	}
	if sum := finished(t, s, b.ID); sum.Counts[store.StateDone] != 3 || sum.Received != 3*int64(len(content)) {
		t.Fatalf("summary = %+v", sum)
	}
}

func TestFilesGoToTheirFolders(t *testing.T) {
	e := newEnv(t, 3)
	content := testserver.Bytes(1024)
	url := e.srv.Handle("/x.mp4", &testserver.File{Content: content})
	l := list(url)
	l.Items[0].Folder, l.Items[0].FileName = "course/week 1", "lesson.mp4"
	s := e.open()
	b := e.add(s, l, e.settings(nil))
	finished(t, s, b.ID)

	want := filepath.Join(e.folder, "course", "week 1", "lesson.mp4")
	if got := jobOf(t, s, b.JobIDs[0]).Path; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	assertContent(t, want, content)
}

// A crash right after the rename, before "done" was saved: the next start finds the finished file
// and marks the job done instead of downloading it again under a new name.
// A stream job that was joining when the engine stopped is queued again at the next start, like a
// download that was running; it doesn't stay "joining" with nothing running it.
func TestAJoiningJobIsQueuedAgain(t *testing.T) {
	e := newEnv(t, 3)
	b := store.BatchRecord{ID: store.NewID(), CreatedAt: time.Now(), Settings: e.settings(nil)}
	j := store.JobRecord{ID: store.NewID(), BatchID: b.ID, Item: listformat.Item{URL: e.srv.URL + "/gone/master.m3u8"},
		State: store.StateJoining, CreatedAt: time.Now()}
	b.JobIDs = []string{j.ID}
	if err := e.store.SaveJob(j); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SaveBatch(b); err != nil {
		t.Fatal(err)
	}
	s := e.open() // no joiner: run again, the job fails at once, which shows it ran
	finished(t, s, b.ID)
	if got := jobOf(t, s, j.ID); got.State != store.StateFailed || got.Attempts != 1 {
		t.Fatalf("job = %s after %d attempts: %s", got.State, got.Attempts, got.Error)
	}
}

func TestAFileFinishedBeforeACrashIsNotDownloadedAgain(t *testing.T) {
	e := newEnv(t, 3)
	content := testserver.Bytes(4096)
	url := e.srv.Handle("/done.bin", &testserver.File{Content: content})
	final := filepath.Join(e.folder, "done.bin")
	if err := os.WriteFile(final, content, 0o644); err != nil {
		t.Fatal(err)
	}
	b := store.BatchRecord{ID: store.NewID(), CreatedAt: time.Now(), Settings: e.settings(nil)}
	j := store.JobRecord{
		ID: store.NewID(), BatchID: b.ID, Item: listformat.Item{URL: url}, State: store.StateDownloading,
		Path: final, Size: int64(len(content)), Received: int64(len(content)), CreatedAt: time.Now(),
	}
	b.JobIDs = []string{j.ID}
	if err := e.store.SaveJob(j); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SaveBatch(b); err != nil {
		t.Fatal(err)
	}

	s := e.open()
	finished(t, s, b.ID)
	if got := jobOf(t, s, j.ID); got.State != store.StateDone || got.Path != final {
		t.Fatalf("job = %s at %q", got.State, got.Path)
	}
	if n := len(e.srv.Requests("/done.bin")); n != 0 {
		t.Fatalf("%d requests for a file that was already complete", n)
	}
}
