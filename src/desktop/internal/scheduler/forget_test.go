// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// Forgetting a running job stops it and deletes its .part. Its record is gone from the store and
// stays gone: the download returning afterwards must not save it again.
func TestForgetARunningJob(t *testing.T) {
	e := newEnv(t, 1)
	content := testserver.Bytes(2 << 20)
	url := e.srv.Handle("/slow.bin", &testserver.File{Content: content, BytesPerSecond: 256 * 1024})
	s := e.open()
	b := e.add(s, list(url), e.settings(nil))
	id := b.JobIDs[0]
	var part string
	wait(t, s, "the job has a .part", func() bool {
		j := jobOf(t, s, id)
		part = j.Path + ".part"
		return j.State == store.StateDownloading && j.Received > 0
	})

	if err := s.Forget(id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Job(id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Job after Forget: err = %v, want not found", err)
	}
	if got := s.Jobs(""); len(got) != 0 {
		t.Fatalf("Jobs lists %d jobs after Forget", len(got))
	}
	s.Close() // waits for the download to return
	if _, err := e.store.LoadJob(id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the forgotten job was saved again: err = %v", err)
	}
	if _, err := os.Stat(part); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".part still there: %v", err)
	}
	saved, err := e.store.LoadBatch(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.JobIDs) != 0 {
		t.Fatalf("the batch still lists %v", saved.JobIDs)
	}
}

// A paused job isn't running, but its .part holds unfinished bytes; forgetting it deletes them.
func TestForgetAPausedJobDeletesItsPart(t *testing.T) {
	e := newEnv(t, 1)
	url := e.srv.Handle("/slow.bin", &testserver.File{Content: testserver.Bytes(2 << 20), BytesPerSecond: 256 * 1024})
	s := e.open()
	id := e.add(s, list(url), e.settings(nil)).JobIDs[0]
	wait(t, s, "the job downloads", func() bool { return jobOf(t, s, id).Received > 0 })
	if err := s.Pause(id); err != nil {
		t.Fatal(err)
	}
	wait(t, s, "the job is paused", func() bool { return jobOf(t, s, id).State == store.StatePaused })
	part := jobOf(t, s, id).Path + ".part"
	if _, err := os.Stat(part); err != nil {
		t.Fatalf("a paused job keeps its .part: %v", err)
	}
	if err := s.Forget(id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(part); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".part still there: %v", err)
	}
}

// Forgetting a done job keeps its file: "downloaded files are kept" (contract 4).
func TestForgetKeepsFinishedFiles(t *testing.T) {
	e := newEnv(t, 2)
	content := testserver.Bytes(64 * 1024)
	s := e.open()
	b := e.add(s, list(e.srv.Handle("/a.bin", &testserver.File{Content: content}), e.srv.Handle("/b.bin", &testserver.File{Content: content})), e.settings(nil))
	finished(t, s, b.ID)
	paths := []string{jobOf(t, s, b.JobIDs[0]).Path, jobOf(t, s, b.JobIDs[1]).Path}

	if err := s.Forget(b.JobIDs[0]); err != nil {
		t.Fatal(err)
	}
	assertContent(t, paths[0], content)
	if err := s.ForgetBatch(b.ID); err != nil {
		t.Fatal(err)
	}
	assertContent(t, paths[1], content)
	if _, err := s.Batch(b.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Batch after ForgetBatch: err = %v", err)
	}
	if got := mustJobs(t, e.store); len(got) != 0 {
		t.Fatalf("%d job records left", len(got))
	}
	if _, err := e.store.LoadBatch(b.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("batch record left: err = %v", err)
	}
	if err := s.Forget("20260101-000000-abcdef"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Forget of an unknown id: err = %v", err)
	}
	if err := s.ForgetBatch(b.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ForgetBatch twice: err = %v", err)
	}
}

// Forgetting a batch stops its running jobs and leaves other batches alone.
func TestForgetBatchStopsItsJobsOnly(t *testing.T) {
	e := newEnv(t, 2)
	content := testserver.Bytes(2 << 20)
	slow := &testserver.File{Content: content, BytesPerSecond: 256 * 1024}
	s := e.open()
	gone := e.add(s, list(e.srv.Handle("/gone.bin", slow)), e.settings(nil))
	kept := e.add(s, list(e.srv.Handle("/kept.bin", slow)), e.settings(nil))
	wait(t, s, "both jobs run", func() bool {
		return jobOf(t, s, gone.JobIDs[0]).Received > 0 && jobOf(t, s, kept.JobIDs[0]).Received > 0
	})

	if err := s.ForgetBatch(gone.ID); err != nil {
		t.Fatal(err)
	}
	if j := jobOf(t, s, kept.JobIDs[0]); j.State != store.StateDownloading {
		t.Fatalf("the other batch's job is %s", j.State)
	}
	var ids []string
	for _, sum := range s.Batches() {
		ids = append(ids, sum.ID)
	}
	if !slices.Equal(ids, []string{kept.ID}) {
		t.Fatalf("batches = %v, want only %s", ids, kept.ID)
	}
}

func TestSettingsReturnsTheDefaultsInUse(t *testing.T) {
	e := newEnv(t, 5)
	s := e.open()
	if got := s.Settings().MaxActiveFiles; got != 5 {
		t.Fatalf("MaxActiveFiles = %d, want 5", got)
	}
	changed := s.Settings()
	changed.Retries = 7
	if err := s.SetSettings(changed); err != nil {
		t.Fatal(err)
	}
	if got := s.Settings().Retries; got != 7 {
		t.Fatalf("Retries = %d after SetSettings, want 7", got)
	}
}

// When a list's credentials can't be stored encrypted, the batch is refused with ErrCredentials
// and nothing of it is saved.
func TestCredentialsThatCantBeStoredAreRefused(t *testing.T) {
	e := newEnv(t, 1)
	s := e.open()
	secrets := filepath.Join(e.store.Dir(), "secrets")
	os.RemoveAll(secrets)
	os.WriteFile(secrets, []byte("a file where the folder should be"), 0o600)
	l := list("https://a.test/x.mp4", "https://a.test/y.mp4")
	l.Items[1].Headers = map[string]string{"Cookie": "a=b"}
	if _, err := s.AddBatch(l, e.settings(nil), ""); !errors.Is(err, ErrCredentials) || strings.Contains(err.Error(), "a=b") {
		t.Fatalf("err = %v, want ErrCredentials without the cookie", err)
	}
	if jobs := mustJobs(t, e.store); len(jobs) != 0 || len(s.Jobs("")) != 0 {
		t.Fatalf("%d jobs saved, %d in memory", len(jobs), len(s.Jobs("")))
	}
}
