// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"sync"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// Result.Requests is every request the server saw for the download, the probe included, and
// Result.Steals the dynamic-split steals. Reports (T12) show both per job.
func TestResultCountsRequestsAndSteals(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(1 << 20)
	url := s.Handle("/uneven.bin", &testserver.File{Content: content, BytesPerSecond: 2 << 20, SlowFirstConnection: 256 * 1024})
	res, err, _ := fetch(t, Request{URL: url, Connections: 4, MinPartSize: 64 * 1024, DynamicSplit: true, SplitFloor: 32 * 1024}, fast)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(s.Requests("/uneven.bin")); res.Requests != got {
		t.Fatalf("Result.Requests = %d, the server saw %d", res.Requests, got)
	}
	if res.Steals == 0 {
		t.Fatal("no steals counted on the uneven server")
	}
	if res.Requests < 1+4+res.Steals {
		t.Fatalf("%d requests for a probe, 4 parts and %d steals", res.Requests, res.Steals)
	}
}

// A failed download still says how many requests it cost. On a link that keeps dropping, a
// request can fail before the server's handler sees it; it was still sent, so it counts.
func TestFailedResultCountsRequests(t *testing.T) {
	s := newServer(t)
	url := s.Handle("/flaky.bin", &testserver.File{Content: testserver.Bytes(256 * 1024), DropAfter: 1000})
	res, err, _ := fetch(t, Request{URL: url, Connections: 2, MinPartSize: 64 * 1024, Retries: 1}, fast)
	if err == nil {
		t.Fatal("a connection that always drops succeeded")
	}
	if got := len(s.Requests("/flaky.bin")); res.Requests < got || got < 3 {
		t.Fatalf("Result.Requests = %d, the server saw %d", res.Requests, got)
	}
}

type progressLog struct {
	mu  sync.Mutex
	all []Progress
}

func (l *progressLog) add(p Progress) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.all = append(l.all, p)
}

// OnProgress hears the bytes on disk, the open connections and the requests so far, every
// Options.ProgressEvery, without waiting for a checkpoint.
func TestProgressIsLive(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(1 << 20)
	url := s.Handle("/slow.bin", &testserver.File{Content: content, BytesPerSecond: 256 * 1024}) // 4 × 256 KiB/s: about 1 s
	var log progressLog
	opts := fast
	opts.ProgressEvery = 50 * time.Millisecond
	res, err, _ := fetch(t, Request{URL: url, Connections: 4, MinPartSize: 64 * 1024, OnProgress: log.add}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(log.all) < 8 {
		t.Fatalf("%d progress reports in about a second at 50 ms", len(log.all))
	}
	maxConns, last := 0, int64(0)
	for _, p := range log.all {
		if p.Received < last || p.Size != int64(len(content)) || p.Requests > res.Requests {
			t.Fatalf("report %+v after %d bytes (%d requests in all)", p, last, res.Requests)
		}
		last, maxConns = p.Received, max(maxConns, p.Connections)
	}
	if maxConns < 2 || maxConns > 4 {
		t.Fatalf("at most %d connections open, want 2–4", maxConns)
	}
	if mid := log.all[len(log.all)/2]; mid.Received == 0 || mid.Received == int64(len(content)) {
		t.Fatalf("halfway report says %d bytes", mid.Received)
	}
}

// A server without Range streams on one connection; progress still comes in.
func TestProgressWithoutRange(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(512 * 1024)
	url := s.Handle("/plain.bin", &testserver.File{Content: content, NoRange: true, BytesPerSecond: 512 * 1024})
	var log progressLog
	opts := fast
	opts.ProgressEvery = 50 * time.Millisecond
	if _, err, _ := fetch(t, Request{URL: url, OnProgress: log.add}, opts); err != nil {
		t.Fatal(err)
	}
	if len(log.all) < 4 {
		t.Fatalf("%d progress reports", len(log.all))
	}
	for _, p := range log.all {
		if p.Connections != 1 || p.Requests != 1 {
			t.Fatalf("report %+v; want one connection and one request", p)
		}
	}
}

// Checkpoints carry the counts too, so a job resumed after a crash keeps adding to them.
func TestCheckpointsCarryCounts(t *testing.T) {
	s := newServer(t)
	url := s.Handle("/a.bin", &testserver.File{Content: testserver.Bytes(512 * 1024), BytesPerSecond: 1 << 20})
	var mu sync.Mutex
	var last Checkpoint
	req := Request{URL: url, Connections: 2, MinPartSize: 64 * 1024, OnCheckpoint: func(cp Checkpoint) {
		mu.Lock()
		defer mu.Unlock()
		last = cp
	}}
	opts := fast
	opts.CheckpointEvery = 20 * time.Millisecond
	res, err, _ := fetch(t, req, opts)
	if err != nil {
		t.Fatal(err)
	}
	if last.Requests != res.Requests || !last.Verifying {
		t.Fatalf("last checkpoint %+v, result %d requests", last, res.Requests)
	}
}

// Live progress ticks often, but checkpoints (disk writes in the scheduler) still come every
// CheckpointEvery, not on every tick.
func TestCheckpointsKeepTheirPace(t *testing.T) {
	s := newServer(t)
	url := s.Handle("/a.bin", &testserver.File{Content: testserver.Bytes(1 << 20), BytesPerSecond: 256 * 1024}) // about 1 s
	var mu sync.Mutex
	checkpoints, progress := 0, 0
	req := Request{URL: url, Connections: 4, MinPartSize: 64 * 1024,
		OnCheckpoint: func(Checkpoint) { mu.Lock(); checkpoints++; mu.Unlock() },
		OnProgress:   func(Progress) { mu.Lock(); progress++; mu.Unlock() },
	}
	opts := fast
	opts.CheckpointEvery, opts.ProgressEvery = 200*time.Millisecond, 20*time.Millisecond
	start := time.Now()
	if _, err, _ := fetch(t, req, opts); err != nil {
		t.Fatal(err)
	}
	// Besides the timed ones: one when the name is reserved, one when the workers stop, one before verifying.
	timed := checkpoints - 3
	want := int(time.Since(start) / opts.CheckpointEvery)
	if timed < want-2 || timed > want+1 || progress < 4*want {
		t.Fatalf("%d timed checkpoints and %d progress reports in %v; want about %d checkpoints", timed, progress, time.Since(start), want)
	}
}
