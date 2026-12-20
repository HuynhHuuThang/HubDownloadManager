// SPDX-License-Identifier: GPL-3.0-or-later

package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/api"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/download"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

var quick = scheduler.Options{Download: download.Options{RetryDelay: time.Millisecond}}

// engine runs an engine for dir in the background until the test ends.
func engine(t *testing.T, dir string) {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- api.Run(ctx, api.RunConfig{Dir: dir, Version: "test", Scheduler: quick, Log: io.Discard})
	}()
	t.Cleanup(func() {
		stop()
		<-done
	})
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := Connect(dir); err == nil { // an api.json left by the test itself doesn't count
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the engine never answered")
}

func TestConnectNeedsARunningEngine(t *testing.T) {
	dir := t.TempDir()
	if _, err := Connect(dir); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("no api.json: %v, want ErrNotRunning", err)
	}
	os.WriteFile(filepath.Join(dir, api.InfoFile), []byte(`{"port":0,"token":"x"}`), 0o600)
	if _, err := Connect(dir); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("port 0: %v, want ErrNotRunning", err)
	}
	// A port nobody listens on, as a crashed engine leaves behind.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	writeInfo(t, dir, port)
	if _, err := Connect(dir); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("dead port: %v, want ErrNotRunning", err)
	}

	engine(t, dir)
	c, err := Connect(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := c.Batches(); err != nil || len(got) != 0 {
		t.Fatalf("Batches = %v, %v", got, err)
	}
}

func writeInfo(t *testing.T, dir string, port int) {
	t.Helper()
	data, _ := json.Marshal(api.Info{Port: port, Token: strings.Repeat("ab", 32)})
	if err := os.WriteFile(filepath.Join(dir, api.InfoFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Something else on the engine's old port gets no token: it can't answer the health nonce.
func TestImpostorNeverSeesTheToken(t *testing.T) {
	for name, proof := range map[string]string{"no proof": "", "wrong proof": strings.Repeat("0", 64)} {
		t.Run(name, func(t *testing.T) {
			var sawToken atomic.Bool
			fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" {
					sawToken.Store(true)
				}
				reply := map[string]any{"version": "1.0"}
				if proof != "" {
					reply["proof"] = proof
				}
				json.NewEncoder(w).Encode(reply)
			}))
			defer fake.Close()
			dir := t.TempDir()
			writeInfo(t, dir, fake.Listener.Addr().(*net.TCPAddr).Port)
			_, err := Connect(dir)
			if !errors.Is(err, ErrNotRunning) || !strings.Contains(err.Error(), "isn't this engine") {
				t.Fatalf("err = %v", err)
			}
			if sawToken.Load() {
				t.Fatal("the token was sent to a server that didn't prove it knows it")
			}
		})
	}
}

func TestEnsureStartsTheEngine(t *testing.T) {
	dir := t.TempDir()
	starts := 0
	c, started, err := Ensure(dir, func() error { starts++; engine(t, dir); return nil }, 10*time.Second)
	if err != nil || !started || starts != 1 {
		t.Fatalf("Ensure: started %v after %d starts, %v", started, starts, err)
	}
	if _, err := c.Batches(); err != nil {
		t.Fatal(err)
	}
	// Running now: no second start.
	if _, started, err := Ensure(dir, func() error { starts++; return nil }, time.Second); err != nil || started || starts != 1 {
		t.Fatalf("second Ensure: started %v, %d starts, %v", started, starts, err)
	}
}

func TestEnsureGivesUpClearly(t *testing.T) {
	dir := t.TempDir()
	start := time.Now()
	_, _, err := Ensure(dir, func() error { return nil }, 300*time.Millisecond) // "starts" an engine that never comes
	if err == nil || !strings.Contains(err.Error(), "didn't start") || time.Since(start) > 3*time.Second {
		t.Fatalf("err = %v after %v", err, time.Since(start))
	}
	_, _, err = Ensure(dir, func() error { return errors.New("no such file") }, time.Second)
	if err == nil || !strings.Contains(err.Error(), "no such file") {
		t.Fatalf("a failed start: %v", err)
	}
}

func TestAPIErrorsAndActions(t *testing.T) {
	dir := t.TempDir()
	engine(t, dir)
	c, err := Connect(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.AddBatch(AddRequest{List: json.RawMessage(`{"items":[{"url":"ftp://x/a"}]}`)})
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != 400 || ae.Code != "invalid_list" || len(ae.Details) != 1 {
		t.Fatalf("err = %#v", err)
	}

	folder := t.TempDir()
	settings, _ := json.Marshal(map[string]any{"folder": folder, "maxActiveFiles": 1})
	added, err := c.AddBatch(AddRequest{List: json.RawMessage(`{"items":[{"url":"http://127.0.0.1:1/a.bin"},{"url":"http://127.0.0.1:1/b.bin"}]}`), Settings: settings, Name: "x"})
	if err != nil || len(added.JobIDs) != 2 {
		t.Fatalf("AddBatch = %+v, %v", added, err)
	}
	// Act takes a batch id or a job id.
	if kind, err := c.Act(added.BatchID, "pause"); err != nil || kind != "batch" {
		t.Fatalf("pause batch: %s, %v", kind, err)
	}
	if kind, err := c.Act(added.JobIDs[1], "resume"); err != nil || kind != "job" {
		t.Fatalf("resume job: %s, %v", kind, err)
	}
	if _, err := c.Act("20260101-000000-abcdef", "pause"); !errors.As(err, &ae) || ae.Status != 404 {
		t.Fatalf("unknown id: %v", err)
	}
	jobs, err := c.Jobs(added.BatchID)
	if err != nil || len(jobs) != 2 || jobs[0].ID != added.JobIDs[0] {
		t.Fatalf("Jobs = %v, %v", jobs, err)
	}
	sum, err := c.Batch(added.BatchID)
	if err != nil || sum.Jobs != 2 || sum.Name != "x" {
		t.Fatalf("Batch = %+v, %v", sum, err)
	}
	csv, err := c.Report(added.BatchID, "csv")
	if err != nil || !strings.HasPrefix(string(csv), "\xEF\xBB\xBFjob_id,") {
		t.Fatalf("Report = %q, %v", csv, err)
	}
}

// Shutdown stops the engine: afterwards Connect finds nothing running.
func TestShutdownStopsTheEngine(t *testing.T) {
	dir := t.TempDir()
	engine(t, dir)
	c, err := Connect(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Shutdown(); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := Connect(dir); err != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the engine still answers 10 s after Shutdown")
}

// Action names its kind, ForgetBatch forgets a batch, and Health says whether a browser is connected.
func TestActionForgetHealth(t *testing.T) {
	srv := testserver.New() // a slow file: the job is still running when it is paused
	t.Cleanup(srv.Close)    // after the engine's cleanup, which stops the download
	url := srv.Handle("/slow.bin", &testserver.File{Content: testserver.Bytes(1 << 20), BytesPerSecond: 4096})
	dir := t.TempDir()
	engine(t, dir)
	c, err := Connect(dir)
	if err != nil {
		t.Fatal(err)
	}
	settings, _ := json.Marshal(map[string]any{"folder": t.TempDir()})
	added, err := c.AddBatch(AddRequest{List: json.RawMessage(`{"items":[{"url":"` + url + `"}]}`), Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Action("batch", added.BatchID, "pause"); err != nil {
		t.Fatalf("pause the batch: %v", err)
	}
	if err := c.Action("job", added.JobIDs[0], "resume"); err != nil {
		t.Fatalf("resume the job: %v", err)
	}
	var ae *APIError
	// A job id is not a batch id: the kind is not guessed.
	if err := c.Action("batch", added.JobIDs[0], "pause"); !errors.As(err, &ae) || ae.Status != 404 {
		t.Fatalf("a job id as a batch: %v", err)
	}
	if err := c.Action("jobs", added.JobIDs[0], "pause"); err == nil {
		t.Fatal("an unknown kind was sent")
	}
	h, err := c.Health()
	if err != nil || h.Version != "test" || h.BrowserConnected {
		t.Fatalf("Health = %+v, %v", h, err)
	}
	if err := c.ForgetBatch(added.BatchID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Batch(added.BatchID); !errors.As(err, &ae) || ae.Status != 404 {
		t.Fatalf("the forgotten batch: %v", err)
	}
	if err := c.ForgetBatch(added.BatchID); !errors.As(err, &ae) || ae.Code != "not_found" {
		t.Fatalf("forgetting it again: %v", err)
	}
}
