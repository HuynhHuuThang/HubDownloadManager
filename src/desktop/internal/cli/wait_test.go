// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/api"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/download"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// Paused jobs never finish by themselves, so --wait stops waiting once only they are left,
// instead of hanging, and exits 1.
func TestWaitStopsWhenOnlyPausedJobsAreLeft(t *testing.T) {
	dir := t.TempDir()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- api.Run(ctx, api.RunConfig{Dir: dir, Version: "test", Log: io.Discard,
			Scheduler: scheduler.Options{Download: download.Options{RetryDelay: time.Millisecond}}})
	}()
	defer func() { stop(); <-done }()
	c, _, err := client.Ensure(dir, func() error { return nil }, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	srv := testserver.New()
	defer srv.Close()
	url := srv.Handle("/slow.bin", &testserver.File{Content: testserver.Bytes(4 << 20), BytesPerSecond: 128 * 1024})
	added, err := c.AddBatch(client.AddRequest{List: []byte(`{"items":[{"url":"` + url + `"}]}`), Settings: []byte(`{"folder":` + quote(t.TempDir()) + `}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Act(added.BatchID, "pause"); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	e := Env{Dir: dir, Poll: 20 * time.Millisecond, Stdout: &stdout, Stderr: &stderr}
	finished := make(chan int, 1)
	go func() { finished <- e.waitFor(c, added.BatchID) }()
	select {
	case code := <-finished:
		if code != 1 || !strings.Contains(stderr.String(), "1 jobs are paused") {
			t.Fatalf("exit %d, stderr %q", code, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("--wait is still waiting for a paused batch")
	}
}

func quote(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}
