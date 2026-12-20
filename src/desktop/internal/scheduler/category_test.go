// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/category"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

func sorted(b *store.BatchSettings) { b.CategoryFolders = true }

// With categoryFolders, a file goes to its category's folder, then to the item's own folder inside
// it; the category is the one of the name the download ends up with, not of the address.
func TestCategoryFolders(t *testing.T) {
	e := newEnv(t, 3)
	content := testserver.Bytes(1024)
	serve := func(path, contentType, disposition string) string {
		return e.srv.Handle(path, &testserver.File{Content: content, ContentType: contentType, ContentDisposition: disposition})
	}
	l := &listformat.List{Format: listformat.Format, Version: listformat.Version, Items: []listformat.Item{
		{URL: serve("/movie.mp4", "video/mp4", "")},
		{URL: serve("/x.mp4", "video/mp4", ""), Folder: "batch-a/week 1", FileName: "lesson.mp4"},
		{URL: serve("/download", "application/pdf", "")},                                          // named by its content type
		{URL: serve("/get.php", "application/octet-stream", `attachment; filename="backup.zip"`)}, // named by the server
		{URL: serve("/stream.php", "audio/mpeg", "")},                                             // an extension nobody knows: the type says
		{URL: serve("/sensor.bin", "application/octet-stream", "")},
	}}
	s := e.open()
	b := e.add(s, l, e.settings(sorted))
	finished(t, s, b.ID)
	for i, want := range []struct{ path, category string }{
		{"Video/movie.mp4", category.Video},
		{"Video/batch-a/week 1/lesson.mp4", category.Video},
		{"Documents/download.pdf", category.Documents},
		{"Compressed/backup.zip", category.Compressed},
		{"Music/stream.php", category.Music},
		{"Other/sensor.bin", category.Other},
	} {
		j := jobOf(t, s, b.JobIDs[i])
		if j.Path != filepath.Join(e.folder, filepath.FromSlash(want.path)) || j.Category != want.category {
			t.Errorf("item %d: %s (%s), want %s (%s)", i, j.Path, j.Category, want.path, want.category)
			continue
		}
		assertContent(t, j.Path, content)
	}
}

// Without it nothing moves, but every job still has its category, for the window's filters.
func TestCategoryWithoutFolders(t *testing.T) {
	e := newEnv(t, 3)
	url := e.srv.Handle("/song.mp3", &testserver.File{Content: testserver.Bytes(1024)})
	s := e.open()
	b := e.add(s, list(url), e.settings(nil))
	finished(t, s, b.ID)
	if j := jobOf(t, s, b.JobIDs[0]); j.Path != filepath.Join(e.folder, "song.mp3") || j.Category != category.Music {
		t.Fatalf("path %s, category %s", j.Path, j.Category)
	}
}

// A stream is a video, pieces and all.
func TestCategoryFolderOfAStream(t *testing.T) {
	e := newEnv(t, 3)
	st := e.srv.HLS("/show", pieces(3, 1000), nil, testserver.File{})
	s, _ := e.openJoining()
	j := e.runOneJob(s, list(st.URL), sorted)
	if j.State != store.StateDone || j.Path != filepath.Join(e.folder, "Video", "show.bin") || j.Category != category.Video {
		t.Fatalf("job %s, path %s, category %s: %s", j.State, j.Path, j.Category, j.Error)
	}
}

// A download that was stopped goes on in the folder it started in, even when sorting was switched
// meanwhile: its saved path wins.
func TestResumeStaysInItsFolder(t *testing.T) {
	e := newEnv(t, 1)
	content := testserver.Bytes(512 << 10)
	url := e.srv.Handle("/big.mp4", &testserver.File{Content: content, BytesPerSecond: 256 << 10})
	s := e.open()
	b := e.add(s, list(url), e.settings(sorted))
	id := b.JobIDs[0]
	wait(t, s, "some bytes are in", func() bool { return jobOf(t, s, id).Received > 64<<10 })
	path := jobOf(t, s, id).Path
	if err := s.Pause(id); err != nil {
		t.Fatal(err)
	}
	wait(t, s, "it is paused", func() bool { return jobOf(t, s, id).State == store.StatePaused })
	s.mu.Lock()
	s.batches[b.ID].Settings.CategoryFolders = false
	s.mu.Unlock()
	if err := s.Resume(id); err != nil {
		t.Fatal(err)
	}
	finished(t, s, b.ID)
	if j := jobOf(t, s, id); j.Path != path || path != filepath.Join(e.folder, "Video", "big.mp4") {
		t.Fatalf("started at %s, ended at %s", path, j.Path)
	}
	assertContent(t, path, content)
}

// Records from before jobs had a category get one when they are loaded, and an old batch, whose
// settings don't name categoryFolders, isn't sorted.
func TestOldRecordsGetACategory(t *testing.T) {
	e := newEnv(t, 1)
	b := store.BatchRecord{ID: store.NewID(), CreatedAt: time.Now(), Settings: e.settings(nil)}
	records := []store.JobRecord{
		{Item: listformat.Item{URL: "http://127.0.0.1:1/get.php"}, State: store.StateDone, Path: filepath.Join(e.folder, "talk.mp4")},
		{Item: listformat.Item{URL: "http://127.0.0.1:1/a.pdf?x=1"}, State: store.StateFailed},
		{Item: listformat.Item{URL: "http://127.0.0.1:1/live/master.m3u8"}, State: store.StateFailed},
	}
	for i := range records {
		records[i].ID, records[i].BatchID, records[i].CreatedAt = store.NewID(), b.ID, time.Now()
		if err := e.store.SaveJob(records[i]); err != nil {
			t.Fatal(err)
		}
		b.JobIDs = append(b.JobIDs, records[i].ID)
	}
	if err := e.store.SaveBatch(b); err != nil {
		t.Fatal(err)
	}
	s := e.open()
	for i, want := range []string{category.Video, category.Documents, category.Video} {
		if got := jobOf(t, s, records[i].ID).Category; got != want {
			t.Errorf("record %d is %q, want %q", i, got, want)
		}
	}
}

// The window hears a category that changes once the name is known.
func TestCategoryEvent(t *testing.T) {
	e := newEnv(t, 1)
	url := e.srv.Handle("/get", &testserver.File{Content: testserver.Bytes(1024), ContentType: "image/png"})
	s := e.open()
	var mu sync.Mutex
	last := ""
	defer s.Subscribe(func(ev Event) {
		mu.Lock()
		defer mu.Unlock()
		if ev.Kind == JobChanged {
			last = ev.Job.Category
		}
	})()
	b := e.add(s, list(url), e.settings(nil))
	finished(t, s, b.ID)
	mu.Lock()
	defer mu.Unlock()
	if last != category.Images {
		t.Fatalf("the last event says %q", last)
	}
}
