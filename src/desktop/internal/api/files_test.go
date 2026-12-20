// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// Open and Delete file act on the job's own finished file; Delete file also forgets the job, but only
// once the bin has the file.
func TestOpenAndTrashTheJobsFile(t *testing.T) {
	e := newEnv(t, 1)
	var opened, trashed []string
	refuse := errors.New("the file may be open in a program")
	e.api.cfg.OpenFile = func(path string) error { opened = append(opened, path); return nil }
	e.api.cfg.TrashFile = func(path string) error {
		if refuse != nil {
			return refuse
		}
		trashed = append(trashed, path)
		return os.Remove(path)
	}
	file := &testserver.File{Content: testserver.Bytes(32 << 10), ContentType: "video/mp4"}
	b := e.addBatch(map[string]any{"list": listOf(e.srv.Handle("/a.mp4", file), e.srv.Handle("/b.mp4", file))})
	e.wait("the batch finishes", func() bool { s, _ := e.sched.Batch(b.BatchID); return s.Finished })
	first, _ := e.sched.Job(b.JobIDs[0])

	expectStatus(t, e.do("POST", "/v1/jobs/"+first.ID+"/open", nil), 204)
	if len(opened) != 1 || opened[0] != first.Path {
		t.Fatalf("opened %q, want %q", opened, first.Path)
	}

	// The bin refuses: the file and the job stay, and the answer says why.
	w := e.do("POST", "/v1/jobs/"+first.ID+"/trash", nil)
	if got := expectError(t, w, 409, "not_moved"); !strings.Contains(got.Error.Message, "open in a program") {
		t.Fatalf("message %q", got.Error.Message)
	}
	if _, err := e.sched.Job(first.ID); err != nil {
		t.Fatalf("the job went though its file stayed: %v", err)
	}

	refuse = nil
	expectStatus(t, e.do("POST", "/v1/jobs/"+first.ID+"/trash", nil), 204)
	if len(trashed) != 1 || trashed[0] != first.Path {
		t.Fatalf("trashed %q, want %q", trashed, first.Path)
	}
	if _, err := e.sched.Job(first.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the job is still listed: %v", err)
	}
	if s, err := e.sched.Batch(b.BatchID); err != nil || s.Jobs != 1 {
		t.Fatalf("the batch has %d jobs (%v), want the other one", s.Jobs, err)
	}
	expectStatus(t, e.do("POST", "/v1/jobs/"+first.ID+"/trash", nil), 404)
	expectStatus(t, e.do("POST", "/v1/batches/"+b.BatchID+"/trash", nil), 404) // jobs only

	// A file that is gone can't be opened or deleted.
	second, _ := e.sched.Job(b.JobIDs[1])
	if err := os.Remove(second.Path); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"open", "trash"} {
		w := e.do("POST", "/v1/jobs/"+second.ID+"/"+action, nil)
		if got := expectError(t, w, 409, "invalid_state"); !strings.Contains(got.Error.Message, "moved or deleted") {
			t.Fatalf("%s: %q", action, got.Error.Message)
		}
	}
	if len(opened) != 1 || len(trashed) != 1 {
		t.Fatalf("opened %d, trashed %d", len(opened), len(trashed))
	}
}

// An unfinished download has no file to open or delete.
func TestUnfinishedFilesStay(t *testing.T) {
	e := newEnv(t, 1)
	never := func(string) error { t.Error("an unfinished file was touched"); return nil }
	e.api.cfg.OpenFile, e.api.cfg.TrashFile = never, never
	b := e.addBatch(map[string]any{"list": listOf(e.slow("/a.bin"))})
	for _, action := range []string{"open", "trash"} {
		expectError(t, e.do("POST", "/v1/jobs/"+b.JobIDs[0]+"/"+action, nil), 409, "invalid_state")
	}
}

// A retried job's event overwrites what the failure left: the window lays events over the job it has.
func TestARetryClearsTheOldErrorInEvents(t *testing.T) {
	e := newEnv(t, 1)
	base := e.listen(nil)
	events := openEvents(t, base)
	b := e.addBatch(map[string]any{"list": listOf(e.srv.URL + "/missing.mp4")})
	type fields map[string]json.RawMessage
	state := func(want string) fields {
		var f fields
		next(t, events, "a "+want+" event", func(ev event) bool {
			f = nil
			return ev.name == "job" && json.Unmarshal(ev.data, &f) == nil && string(f["state"]) == `"`+want+`"`
		})
		return f
	}
	failed := state("failed")
	if len(failed["error"]) < 5 || string(failed["finishedAt"]) == "null" || string(failed["category"]) != `"video"` {
		t.Fatalf("failed event: error %s, finishedAt %s, category %s", failed["error"], failed["finishedAt"], failed["category"])
	}
	expectStatus(t, e.do("POST", "/v1/jobs/"+b.JobIDs[0]+"/retry", nil), 200)
	again := state("queued")
	if string(again["error"]) != `""` || string(again["openSite"]) != `""` || string(again["note"]) != `""` || string(again["finishedAt"]) != "null" || string(again["httpStatus"]) != "0" {
		t.Fatalf("the retry's event keeps old fields: %v", again)
	}
}
