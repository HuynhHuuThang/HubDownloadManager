// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// downloads is a running fake engine with two batches: "done" (one small file, finished) and
// "slow" (one file that takes about half a minute, still downloading).
type downloads struct {
	f          *fakeEngine
	app        *App
	c          *client.Client
	done, slow client.AddReply
	donePath   string
}

func newDownloads(t *testing.T) *downloads {
	t.Helper()
	srv := testserver.New()
	t.Cleanup(srv.Close) // after the engine's cleanup: it stops the slow download first
	f := newFakeEngine(t)
	l := f.link()
	if s := l.Status(); !s.Connected {
		t.Fatalf("status = %+v", s)
	}
	c, err := client.Connect(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	fast := srv.Handle("/a.bin", &testserver.File{Content: testserver.Bytes(32 * 1024)})
	slow := srv.Handle("/slow.bin", &testserver.File{Content: testserver.Bytes(256 * 1024), BytesPerSecond: 8 * 1024})
	add := func(url, name string) client.AddReply {
		settings, _ := json.Marshal(map[string]any{"folder": t.TempDir(), "connectionsPerFile": 1})
		r, err := c.AddBatch(client.AddRequest{List: json.RawMessage(`{"items":[{"url":"` + url + `"}]}`), Settings: settings, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	d := &downloads{f: f, app: &App{link: l}, c: c}
	d.done = add(fast, "done")
	waitFor(t, func() bool { b, err := c.Batch(d.done.BatchID); return err == nil && b.Finished })
	j, err := c.Jobs(d.done.BatchID)
	if err != nil || len(j) != 1 || j[0].State != store.StateDone {
		t.Fatalf("done batch's jobs = %+v, %v", j, err)
	}
	d.donePath = j[0].Path
	d.slow = add(slow, "slow")
	return d
}

func (d *downloads) state(t *testing.T, jobID string) store.JobState {
	t.Helper()
	j, err := d.c.Jobs("")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range j {
		if r.ID == jobID {
			return r.State
		}
	}
	return ""
}

// The window loads every batch and job, and its buttons reach the engine: pause, resume, cancel,
// retry and Show in folder.
func TestDownloadsLoadAndAct(t *testing.T) {
	d := newDownloads(t)
	snap, err := d.app.Load()
	if err != nil || len(snap.Batches) != 2 || len(snap.Jobs) != 2 {
		t.Fatalf("Load = %d batches, %d jobs, %v", len(snap.Batches), len(snap.Jobs), err)
	}
	jobs, err := d.app.Jobs(d.slow.BatchID)
	if err != nil || len(jobs) != 1 || jobs[0].ID != d.slow.JobIDs[0] {
		t.Fatalf("Jobs = %+v, %v", jobs, err)
	}

	slowJob := d.slow.JobIDs[0]
	if err := d.app.RunAction("job", slowJob, "pause"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return d.state(t, slowJob) == store.StatePaused })
	if err := d.app.RunAction("job", slowJob, "resume"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return d.state(t, slowJob) != store.StatePaused })
	if err := d.app.RunAction("batch", d.slow.BatchID, "cancel"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return d.state(t, slowJob) == store.StateCanceled })
	if err := d.app.RunAction("job", slowJob, "retry"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return d.state(t, slowJob) != store.StateCanceled })

	if err := d.app.RunAction("job", d.done.JobIDs[0], "reveal"); err != nil {
		t.Fatal(err)
	}
	d.f.mu.Lock()
	revealed := slices.Clone(d.f.revealed)
	d.f.mu.Unlock()
	if len(revealed) != 1 || revealed[0] != d.donePath {
		t.Fatalf("Show in folder showed %q, want %q", revealed, d.donePath)
	}
	// The engine's refusal comes back as it said it.
	if err := d.app.RunAction("job", slowJob, "reveal"); err == nil || !strings.Contains(err.Error(), "isn't finished") {
		t.Fatalf("reveal of an unfinished job: %v", err)
	}
	// Open site in Chrome reaches the engine too, which refuses a job that doesn't need it (and opens nothing).
	if err := d.app.RunAction("job", d.done.JobIDs[0], "open-site"); err == nil || !strings.Contains(err.Error(), "doesn't need a site opened") {
		t.Fatalf("open-site of a done job: %v", err)
	}
}

// Only the window's own buttons reach the engine: no other action, kind or id.
func TestActRefusesWhatNoButtonAsks(t *testing.T) {
	d := newDownloads(t)
	slowJob := d.slow.JobIDs[0]
	for _, tc := range []struct{ kind, id, action string }{
		{"batch", d.slow.BatchID, "reveal"},
		{"batch", d.slow.BatchID, "open-site"},
		{"batch", d.slow.BatchID, "open"},
		{"job", slowJob, "trash"}, // TrashFiles', which tidies the batch too
		{"job", slowJob, "shutdown"},
		{"jobs", slowJob, "pause"},
		{"", slowJob, "pause"},
		{"job", "../shutdown", "pause"},
		{"job", slowJob + "/x", "pause"},
		{"job", "", "pause"},
	} {
		// Refused here, before the engine is asked: an *APIError would be the engine's answer.
		var ae *client.APIError
		if err := d.app.RunAction(tc.kind, tc.id, tc.action); err == nil || errors.As(err, &ae) {
			t.Errorf("Act(%q, %q, %q) reached the engine: %v", tc.kind, tc.id, tc.action, err)
		}
	}
	var ae *client.APIError
	if _, err := d.app.Jobs("../log"); err == nil || errors.As(err, &ae) {
		t.Errorf("Jobs took a path: %v", err)
	}
	if st := d.state(t, slowJob); st == store.StatePaused || st == store.StateCanceled {
		t.Errorf("the slow job is %s: a refused call reached the engine", st)
	}
	if s := d.app.Status(); !s.Connected {
		t.Errorf("the engine went: %+v", s)
	}
}

// Clear history forgets finished downloads only, and keeps their files; a batch with none left goes too.
func TestClearHistoryKeepsFilesAndRunningDownloads(t *testing.T) {
	d := newDownloads(t)
	done, slow := d.done.JobIDs[0], d.slow.JobIDs[0]
	got, err := d.app.ClearHistory([]string{done, slow, "20260101-000000-abcdef", "../x"})
	if err != nil || got != (Cleared{Forgotten: 1, Skipped: 3}) {
		t.Fatalf("ClearHistory = %+v, %v; want 1 forgotten, 3 skipped", got, err)
	}
	batches, err := d.c.Batches()
	if err != nil || len(batches) != 1 || batches[0].ID != d.slow.BatchID {
		t.Fatalf("batches after = %+v, %v; want only the running one", batches, err)
	}
	if st := d.state(t, slow); st == store.StateCanceled || st == "" {
		t.Errorf("the running job is %q", st)
	}
	if _, err := os.Stat(d.donePath); err != nil {
		t.Errorf("the finished file went with its row: %v", err)
	}
	if got, err := d.app.ClearHistory([]string{done}); err != nil || got != (Cleared{Skipped: 1}) {
		t.Errorf("second ClearHistory = %+v, %v", got, err)
	}
}

// three adds a finished batch of three files to d and returns its jobs.
func (d *downloads) three(t *testing.T) (string, []store.JobRecord) {
	t.Helper()
	srv := testserver.New()
	t.Cleanup(srv.Close)
	items := []map[string]string{}
	for _, name := range []string{"a.mp4", "b.mp4", "c.mp4"} {
		items = append(items, map[string]string{"url": srv.Handle("/"+name, &testserver.File{Content: testserver.Bytes(1024)})})
	}
	list, _ := json.Marshal(map[string]any{"items": items})
	settings, _ := json.Marshal(map[string]any{"folder": t.TempDir()})
	r, err := d.c.AddBatch(client.AddRequest{List: list, Settings: settings, Name: "three"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { b, err := d.c.Batch(r.BatchID); return err == nil && b.Finished })
	jobs, err := d.c.Jobs(r.BatchID)
	if err != nil || len(jobs) != 3 {
		t.Fatalf("jobs = %+v, %v", jobs, err)
	}
	return r.BatchID, jobs
}

// Remove from list takes single files off, stops an unfinished one, keeps finished files, and drops a
// batch with its last file.
func TestRemoveDownloads(t *testing.T) {
	d := newDownloads(t)
	batch, jobs := d.three(t)
	if got, err := d.app.RemoveDownloads([]string{jobs[0].ID, d.slow.JobIDs[0]}); err != nil || got != (Cleared{Forgotten: 2}) {
		t.Fatalf("RemoveDownloads = %+v, %v", got, err)
	}
	if left, _ := d.c.Jobs(batch); len(left) != 2 || left[0].ID != jobs[1].ID {
		t.Fatalf("left %+v", left)
	}
	if _, err := os.Stat(jobs[0].Path); err != nil {
		t.Errorf("the removed row's file went too: %v", err)
	}
	if _, err := d.c.Batch(d.slow.BatchID); err == nil {
		t.Error("the slow batch is still there without its only file")
	}
	// The rest one by one: the batch goes with the last.
	for _, j := range jobs[1:] {
		if _, err := d.app.RemoveDownloads([]string{j.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.c.Batch(batch); err == nil {
		t.Error("an empty batch stayed")
	}
	if got, err := d.app.RemoveDownloads([]string{"../x"}); err != nil || got != (Cleared{Skipped: 1}) {
		t.Errorf("a path: %+v, %v", got, err)
	}
}

// Delete file moves files to the Recycle Bin with their rows; one that can't go stays, and says why.
func TestTrashFiles(t *testing.T) {
	d := newDownloads(t)
	batch, jobs := d.three(t)
	d.f.mu.Lock()
	d.f.stuck = jobs[1].Path
	d.f.mu.Unlock()
	got, err := d.app.TrashFiles([]string{jobs[0].ID, jobs[1].ID, jobs[2].ID, d.slow.JobIDs[0], "../x"})
	if err != nil || got.Moved != 2 || len(got.Failed) != 3 {
		t.Fatalf("TrashFiles = %+v, %v", got, err)
	}
	if f := got.Failed[0]; f.ID != jobs[1].ID || !strings.Contains(f.Message, "open in a program") {
		t.Errorf("the stuck file: %+v", f)
	}
	if f := got.Failed[1]; !strings.Contains(f.Message, "isn't finished") {
		t.Errorf("an unfinished download: %+v", f)
	}
	if left, _ := d.c.Jobs(batch); len(left) != 1 || left[0].ID != jobs[1].ID {
		t.Fatalf("left %+v", left)
	}
	d.f.mu.Lock()
	d.f.stuck = ""
	d.f.mu.Unlock()
	if got, err := d.app.TrashFiles([]string{jobs[1].ID}); err != nil || got.Moved != 1 || len(got.Failed) != 0 {
		t.Fatalf("again: %+v, %v", got, err)
	}
	if _, err := d.c.Batch(batch); err == nil {
		t.Error("an empty batch stayed")
	}
}

// The details panel reads one job; Open reaches the engine with the job's own file.
func TestJobAndOpen(t *testing.T) {
	d := newDownloads(t)
	j, err := d.app.Job(d.done.JobIDs[0])
	if err != nil || j.Path != d.donePath {
		t.Fatalf("Job = %+v, %v", j, err)
	}
	if _, err := d.app.Job("../log"); err == nil {
		t.Error("Job took a path")
	}
	if err := d.app.RunAction("job", j.ID, "open"); err != nil {
		t.Fatal(err)
	}
	d.f.mu.Lock()
	defer d.f.mu.Unlock()
	if len(d.f.opened) != 1 || d.f.opened[0] != d.donePath {
		t.Fatalf("opened %q", d.f.opened)
	}
}

// Export report asks where to save it and writes the CSV there; canceling saves nothing.
func TestSaveReport(t *testing.T) {
	d := newDownloads(t)
	folder := t.TempDir()
	var suggested string
	d.app.savePath = func(name, kind, pattern string) (string, error) {
		suggested = name + " " + kind + " " + pattern
		return filepath.Join(folder, "my report"), nil // no extension: .csv is added
	}
	path, err := d.app.SaveReport(d.done.BatchID)
	if err != nil || path != filepath.Join(folder, "my report.csv") {
		t.Fatalf("SaveReport = %q, %v", path, err)
	}
	if suggested != "hubdl-report-"+d.done.BatchID+".csv CSV report *.csv" {
		t.Errorf("suggested %q", suggested)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.HasPrefix(string(data), "\xEF\xBB\xBFjob_id,") || !strings.Contains(string(data), d.done.JobIDs[0]) {
		t.Fatalf("report = %q, %v", data, err)
	}

	d.app.savePath = func(string, string, string) (string, error) { return "", nil }
	if path, err := d.app.SaveReport(d.done.BatchID); path != "" || err != nil {
		t.Errorf("canceled SaveReport = %q, %v", path, err)
	}
	if _, err := d.app.SaveReport("../x"); err == nil {
		t.Error("SaveReport took a path")
	}
	d.app.savePath = func(string, string, string) (string, error) { return "", errors.New("no dialog") }
	if _, err := d.app.SaveReport(d.done.BatchID); err == nil {
		t.Error("a dialog error was lost")
	}
}

// The status line says whether Chrome is connected and what the speed limit is.
func TestStatusSaysChromeAndTheSpeedLimit(t *testing.T) {
	f := newFakeEngine(t)
	l := f.link()
	s := l.Status()
	if !s.Connected || s.Browser || s.SpeedLimit != 0 {
		t.Fatalf("status = %+v; want connected, no Chrome, no limit", s)
	}
	c, err := client.Connect(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ChangeSettings(map[string]any{"maxBytesPerSecond": 2 << 20}); err != nil {
		t.Fatal(err)
	}
	// Chrome is connected while its relay polls the bridge.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.SendRaw(ctx, "POST", "/bridge/poll", []byte(`{}`))
	waitFor(t, func() bool { return l.Status().Browser })
	if s := l.Status(); s.SpeedLimit != 2<<20 {
		t.Errorf("speed limit = %d", s.SpeedLimit)
	}
}
