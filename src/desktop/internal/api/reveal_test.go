// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"os"
	"strings"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// T23: Show in folder opens Explorer on the job's own finished file, and on nothing else.
func TestRevealOpensTheJobsFile(t *testing.T) {
	e := newEnv(t, 1)
	var opened []string
	e.api.cfg.Reveal = func(path string) error {
		opened = append(opened, path)
		return nil
	}
	url := e.srv.Handle("/v/clip.mp4", &testserver.File{Content: testserver.Bytes(32 << 10), ContentType: "video/mp4"})
	w := e.do("POST", "/v1/batches", map[string]any{
		"list":     map[string]any{"items": []map[string]string{{"url": url}}},
		"settings": map[string]any{"folder": e.folder},
	})
	expectStatus(t, w, 201)
	added := decode[struct {
		BatchID string   `json:"batchId"`
		JobIDs  []string `json:"jobIds"`
	}](t, w)
	id := added.JobIDs[0]
	e.wait("the batch finishes", func() bool {
		sum, err := e.sched.Batch(added.BatchID)
		return err == nil && sum.Finished
	})
	j, err := e.sched.Job(id)
	if err != nil {
		t.Fatal(err)
	}

	expectStatus(t, e.do("POST", "/v1/jobs/"+id+"/reveal", nil), 204)
	if len(opened) != 1 || opened[0] != j.Path || !strings.HasPrefix(j.Path, e.folder) {
		t.Fatalf("opened %q, want the job's file %q", opened, j.Path)
	}

	if err := os.Remove(j.Path); err != nil {
		t.Fatal(err)
	}
	w = e.do("POST", "/v1/jobs/"+id+"/reveal", nil)
	expectStatus(t, w, 409)
	if !strings.Contains(w.Body.String(), "moved or deleted") {
		t.Fatalf("a gone file: %s", w.Body)
	}
	expectStatus(t, e.do("POST", "/v1/jobs/nope/reveal", nil), 404)
	expectStatus(t, e.do("POST", "/v1/batches/"+added.BatchID+"/reveal", nil), 404) // jobs only
	if len(opened) != 1 {
		t.Fatalf("Explorer opened again: %q", opened)
	}
}

// A job that isn't done has no file to show yet.
func TestRevealWaitsForTheFile(t *testing.T) {
	e := newEnv(t, 1)
	e.api.cfg.Reveal = func(string) error {
		t.Fatal("Explorer opened for an unfinished job")
		return nil
	}
	url := e.srv.Handle("/v/slow.mp4", &testserver.File{Content: testserver.Bytes(1 << 20), ContentType: "video/mp4", BytesPerSecond: 16 << 10})
	w := e.do("POST", "/v1/batches", map[string]any{
		"list":     map[string]any{"items": []map[string]string{{"url": url}}},
		"settings": map[string]any{"folder": e.folder},
	})
	expectStatus(t, w, 201)
	id := decode[struct {
		JobIDs []string `json:"jobIds"`
	}](t, w).JobIDs[0]
	expectStatus(t, e.do("POST", "/v1/jobs/"+id+"/pause", nil), 200)
	w = e.do("POST", "/v1/jobs/"+id+"/reveal", nil)
	expectStatus(t, w, 409)
	if !strings.Contains(w.Body.String(), "isn't finished") {
		t.Fatalf("an unfinished job: %s", w.Body)
	}
}
