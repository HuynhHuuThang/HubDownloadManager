// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// A reply that ends where its segment ends leaves its connection in the pool for the next request,
// so requests don't each pay a new TCP (and TLS) handshake. One worker resuming 8 saved segments
// makes 8 such requests in a row, all on one connection. This guards that nothing (closing a reply
// too early, say) breaks connection reuse.
// (With several workers, Go may open a spare connection while another returns to the pool, so
// counting connections is only exact with one.)
func TestFinishedRepliesReuseTheirConnection(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(512 * 1024)
	url := s.Handle("/seq.bin", &testserver.File{Content: content}) // no validator: resumes on size alone

	dir := t.TempDir()
	path := filepath.Join(dir, "seq.bin")
	if err := os.WriteFile(path+".part", make([]byte, len(content)), 0o644); err != nil {
		t.Fatal(err)
	}
	var segs []SavedSegment
	for _, r := range split(int64(len(content)), 8) {
		segs = append(segs, SavedSegment{Start: r.Start, Written: r.Start, End: r.End})
	}
	req := Request{URL: url, Dir: dir, Connections: 1, Resume: &Resume{Path: path, Size: int64(len(content)), Segments: segs}}
	res, err := New(fast).Get(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, res.Path, content)

	reqs := s.Requests("/seq.bin")
	conns := map[int64]bool{}
	for _, r := range reqs {
		conns[r.Conn] = true
	}
	if len(reqs) != 9 || len(conns) != 1 {
		t.Fatalf("%d requests on %d connections; want the probe and 8 segments on one", len(reqs), len(conns))
	}
}

// countingLimiter lets every request go at once and counts what the downloader asked of it.
type countingLimiter struct {
	mu              sync.Mutex
	waits, giveBack int
}

func (c *countingLimiter) Wait(context.Context) (func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.waits++
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.giveBack++
	}, nil
}

// Every request waits first, including the probe. A worker that sees nothing left to take stops
// without booking a slot: an empty slot would hold up every other request to the host (with
// --rpm 60, a second per finished worker; found in Checkpoint 2). A worker that saw work but lost
// it to another while it waited gives its slot back, which can happen at most rarely.
func TestEveryRequestWaitsAndFinishedWorkersDont(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(512 * 1024)
	url := s.Handle("/a.bin", &testserver.File{Content: content})
	lim := &countingLimiter{}

	res, err, _ := fetch(t, Request{URL: url, Connections: 4, Limiter: lim}, fast)
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, res.Path, content)
	requests := len(s.Requests("/a.bin"))
	if lim.waits != requests+lim.giveBack || lim.giveBack > 1 {
		t.Fatalf("%d waits and %d give-backs for %d requests; want a wait per request and no idle ones",
			lim.waits, lim.giveBack, requests)
	}
}
