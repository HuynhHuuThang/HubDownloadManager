// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"net/http"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

const floor32k = 32 * 1024 // the spec's smallest splitFloor; small files need it to steal at all

// /uneven/: the first connection runs at a quarter of the others' speed. With a fixed split the file
// waits for it; with dynamic split the fast connections take over its remaining bytes (Spec #6).
func TestUnevenDynamicBeatsFixed(t *testing.T) {
	content := testserver.Bytes(1 << 20)
	run := func(dynamic bool) (time.Duration, Result) {
		// A server per run: only the first connection a server accepts is slow.
		url := newServer(t).Handle("/uneven.bin", &testserver.File{
			Content: content, BytesPerSecond: 1 << 20, SlowFirstConnection: 256 * 1024,
		})
		start := time.Now()
		res, err, _ := fetch(t, Request{URL: url, Connections: 4, DynamicSplit: dynamic, SplitFloor: floor32k, Retries: 3}, fast)
		if err != nil {
			t.Fatal(err)
		}
		assertFile(t, res.Path, content)
		return time.Since(start), res
	}
	fixedTime, fixed := run(false)
	dynamicTime, dynamic := run(true)
	t.Logf("fixed %v, dynamic %v (%.1fx), %d steals", fixedTime, dynamicTime, float64(fixedTime)/float64(dynamicTime), dynamic.Steals)
	if fixed.Steals != 0 || dynamic.Steals == 0 {
		t.Fatalf("steals: fixed %d, dynamic %d; want 0 and more than 0", fixed.Steals, dynamic.Steals)
	}
	if float64(fixedTime) < 1.6*float64(dynamicTime) {
		t.Fatalf("dynamic took %v and fixed %v: less than 1.6x faster", dynamicTime, fixedTime)
	}
}

// Drops in the middle of stolen segments: released segments must be retried without gaps or overlaps.
func TestFlakyWithSteals(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(2 << 20)
	url := s.Handle("/flaky-uneven.bin", &testserver.File{
		Content: content, DropAfter: 150_000, BytesPerSecond: 4 << 20, SlowFirstConnection: 512 * 1024,
	})

	res, err, _ := fetch(t, Request{URL: url, Connections: 4, DynamicSplit: true, SplitFloor: floor32k, Retries: 3}, fast)
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, res.Path, content)
	if res.Steals == 0 {
		t.Fatal("no steals happened, so this test proved nothing about them")
	}
	t.Logf("%d steals, %d requests", res.Steals, len(s.Requests("/flaky-uneven.bin")))
}

// A server that allows 2 connections answers 429 to the others. Those workers leave instead of
// failing the job, and the remaining 2 finish the file.
func TestTooManyRequestsLowersConnections(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(1 << 20)
	url := s.Handle("/limited.bin", &testserver.File{Content: content, MaxConcurrent: 2, BytesPerSecond: 2 << 20})

	res, err, _ := fetch(t, Request{URL: url, Connections: 4, DynamicSplit: true, SplitFloor: floor32k, Retries: 3}, fast)
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, res.Path, content)
	limited := 0
	for _, r := range s.Requests("/limited.bin") {
		if r.Status == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited == 0 {
		t.Fatal("the server never answered 429, so this test proved nothing")
	}
}

// A CDN that caps each reply at 100 000 bytes isn't failing: the worker asks again from where the
// reply ended, without spending a retry. Retries: 0 proves it.
func TestCappedRanges(t *testing.T) {
	for _, dynamic := range []bool{false, true} {
		s := newServer(t)
		content := testserver.Bytes(512 * 1024)
		url := s.Handle("/capped.bin", &testserver.File{Content: content, MaxRangeBytes: 100_000})

		res, err, _ := fetch(t, Request{URL: url, Connections: 2, DynamicSplit: dynamic, SplitFloor: floor32k, Retries: 0}, fast)
		if err != nil {
			t.Fatalf("dynamic=%v: %v", dynamic, err)
		}
		assertFile(t, res.Path, content)
	}
}
