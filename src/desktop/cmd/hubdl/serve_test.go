// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/api"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// From T2 (docs/design/engine_lifetime.md): a second `hubdl serve` exits quietly with 0 while
// the first one keeps running.
func TestSecondServeExitsQuietly(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(store.DirEnv, dir)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	old := serveContext
	serveContext = func() (context.Context, context.CancelFunc) { return context.WithCancel(ctx) }
	t.Cleanup(func() { serveContext = old })

	first := make(chan int, 1)
	go func() {
		code, _, _ := runCLI("serve")
		first <- code
	}()
	var info api.Info
	deadline := time.Now().Add(20 * time.Second)
	for info.Port == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the engine never wrote api.json")
		}
		select {
		case code := <-first:
			t.Fatalf("the first serve exited with %d", code)
		case <-time.After(5 * time.Millisecond):
		}
		info, _ = api.ReadInfo(dir)
	}

	start := time.Now()
	code, out, errOut := runCLI("serve")
	if code != 0 || out != "" || errOut != "" {
		t.Fatalf("second serve: code %d, stdout %q, stderr %q; want 0 and silence", code, out, errOut)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("the second serve took %v", time.Since(start))
	}
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/v1/health", info.Port))
	if err != nil {
		t.Fatalf("the first engine stopped: %v", err)
	}
	resp.Body.Close()

	stop()
	select {
	case code := <-first:
		if code != 0 {
			t.Fatalf("the first serve exited with %d after a clean stop", code)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the first serve did not stop")
	}
}

func TestServeRejectsBadArguments(t *testing.T) {
	t.Setenv(store.DirEnv, t.TempDir())
	for _, args := range [][]string{{"--port", "70000"}, {"--port", "-1"}, {"extra"}, {"--nope"}} {
		code, _, errOut := runCLI(append([]string{"serve"}, args...)...)
		if code != 2 || !strings.Contains(errOut, "serve") && !strings.Contains(errOut, "flag") {
			t.Errorf("%v: code %d, stderr %q; want 2 and a usage message", args, code, errOut)
		}
	}
}
