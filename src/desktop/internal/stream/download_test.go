// SPDX-License-Identifier: GPL-3.0-or-later

package stream

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// contentOf is a piece's bytes in these tests: its URI repeated to n bytes.
func contentOf(p Piece, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = p.URI[i%len(p.URI)]
	}
	return b
}

// fakeGetter writes contentOf(piece, size) like download.Piece would: through path.part, then a
// rename. It counts calls and the most running at once, and can be told to fail a URI.
type fakeGetter struct {
	size    int
	delay   time.Duration
	fail    map[string]error
	mu      sync.Mutex
	calls   []string
	running atomic.Int32
	most    atomic.Int32
}

func (g *fakeGetter) get(ctx context.Context, p Piece, path string, onBytes func(int64)) (int, error) {
	g.mu.Lock()
	g.calls = append(g.calls, p.URI)
	g.mu.Unlock()
	n := g.running.Add(1)
	defer g.running.Add(-1)
	for {
		m := g.most.Load()
		if n <= m || g.most.CompareAndSwap(m, n) {
			break
		}
	}
	select {
	case <-time.After(g.delay):
	case <-ctx.Done():
		return 1, ctx.Err()
	}
	if err := g.fail[p.URI]; err != nil {
		return 1, err
	}
	data := contentOf(p, g.size)
	if err := os.WriteFile(path+".part", data, 0o644); err != nil {
		return 1, err
	}
	onBytes(int64(len(data)))
	return 1, os.Rename(path+".part", path)
}

func plan(tracks ...[]string) *Plan {
	p := &Plan{Kind: "hls"}
	for i, uris := range tracks {
		t := PlanTrack{Name: []string{"video", "audio"}[i], Bandwidth: 8000}
		for _, u := range uris {
			t.Pieces = append(t.Pieces, Piece{URI: "https://cdn.example.com/" + u, Length: -1, Duration: 2})
		}
		p.Tracks = append(p.Tracks, t)
	}
	return p
}

func makeURIs(prefix string, n int) []string {
	var out []string
	for i := range n {
		out = append(out, fmt.Sprintf("%s%d.ts", prefix, i))
	}
	return out
}

// Every piece lands in its file, at most Connections at a time, and progress ends at all done
// with the exact size.
func TestJobDownloadsEveryPiece(t *testing.T) {
	g := &fakeGetter{size: 1000, delay: 5 * time.Millisecond}
	var last Progress
	j := &Job{Plan: plan(makeURIs("v", 12), makeURIs("a", 6)), Dir: filepath.Join(t.TempDir(), "talk.parts"), Connections: 3,
		Get: g.get, OnProgress: func(p Progress) { last = p }, Every: time.Millisecond}
	if err := j.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(g.calls) != 18 || g.most.Load() > 3 || g.most.Load() < 2 {
		t.Errorf("%d calls, at most %d at once; want 18, 3 at most (and more than 1)", len(g.calls), g.most.Load())
	}
	files := j.Files()
	if len(files) != 2 || len(files[0]) != 12 || len(files[1]) != 6 || filepath.Base(files[1][5]) != "audio-00005.ts" {
		t.Fatalf("files = %v", files)
	}
	for t2, track := range j.Plan.Tracks {
		for i, p := range track.Pieces {
			got, err := os.ReadFile(files[t2][i])
			if err != nil || string(got) != string(contentOf(p, 1000)) {
				t.Fatalf("%s: %v", files[t2][i], err)
			}
		}
	}
	if last != (Progress{Done: 18, Total: 18, Received: 18000, Size: 18000, Requests: 18}) {
		t.Errorf("last progress = %+v", last)
	}
}

// Running again fetches only what is missing: finished pieces stay, a .part is counted as received.
func TestJobSkipsFinishedPieces(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "x.parts")
	p := plan(makeURIs("v", 5))
	g := &fakeGetter{size: 100}
	j := &Job{Plan: p, Dir: dir, Get: g.get}
	if err := j.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	os.Remove(j.Files()[0][3])
	os.WriteFile(j.Files()[0][3]+".part", make([]byte, 40), 0o644)
	g2 := &fakeGetter{size: 100}
	var first Progress
	j2 := &Job{Plan: p, Dir: dir, Get: g2.get, OnProgress: func(pr Progress) {
		if first.Total == 0 {
			first = pr
		}
	}, Every: time.Hour}
	if err := j2.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(g2.calls) != 1 || g2.calls[0] != p.Tracks[0].Pieces[3].URI {
		t.Fatalf("second run fetched %v, want piece 3 only", g2.calls)
	}
	// The one report (Every is an hour) is the last one: all done.
	if first.Done != 5 || first.Received != 540 { // 4 kept + the .part's 40 + 100 written (the fake doesn't continue the .part)
		t.Errorf("progress = %+v", first)
	}
}

// A byte-range piece's file only counts as done when it has the range's length.
func TestJobRedoesAShortPiece(t *testing.T) {
	p := &Plan{Tracks: []PlanTrack{{Name: "video", Pieces: []Piece{{URI: "https://x/f.mp4", Length: 100}}}}}
	dir := t.TempDir()
	j := &Job{Plan: p, Dir: dir, Get: (&fakeGetter{size: 100}).get}
	os.WriteFile(j.Files()[0][0], make([]byte, 60), 0o644)
	g := &fakeGetter{size: 100}
	j.Get = g.get
	if err := j.Run(context.Background()); err != nil || len(g.calls) != 1 {
		t.Fatalf("a 60-byte file for a 100-byte piece: %v, %d calls", err, len(g.calls))
	}
}

// The first failing piece stops the rest and is the error, with the track, the position and the
// host, never the URL (signed URLs carry secrets). Finished pieces stay.
func TestJobStopsAtTheFirstFailure(t *testing.T) {
	p := plan(makeURIs("v", 30))
	boom := errors.New("server answered 404 Not Found")
	g := &fakeGetter{size: 10, delay: 2 * time.Millisecond, fail: map[string]error{p.Tracks[0].Pieces[4].URI: boom}}
	j := &Job{Plan: p, Dir: t.TempDir(), Connections: 2, Get: g.get}
	err := j.Run(context.Background())
	if !errors.Is(err, boom) || err.Error() != "video piece 5 of 30 (cdn.example.com): server answered 404 Not Found" {
		t.Fatalf("err = %v", err)
	}
	if len(g.calls) > 10 {
		t.Errorf("%d pieces were tried after the failure stopped the job", len(g.calls))
	}
	if _, err := os.Stat(j.Files()[0][0]); err != nil {
		t.Errorf("a finished piece was lost: %v", err)
	}
}

// Stopping (pause, shutdown) returns the context's error and keeps what is done.
func TestJobStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	g := &fakeGetter{size: 10, delay: 20 * time.Millisecond}
	j := &Job{Plan: plan(makeURIs("v", 50)), Dir: t.TempDir(), Connections: 4, Get: g.get}
	time.AfterFunc(50*time.Millisecond, cancel)
	if err := j.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if n := len(g.calls); n == 0 || n >= 50 {
		t.Errorf("%d pieces tried before the stop", n)
	}
}

// Before any piece is in, the size comes from the bandwidth (bits per second) over the duration;
// then from the average piece; byte-range lengths count as they are.
func TestEstimate(t *testing.T) {
	p := &Plan{Tracks: []PlanTrack{
		{Name: "video", Bandwidth: 8000, Pieces: []Piece{{URI: "a", Length: -1, Duration: 2}, {URI: "b", Length: -1, Duration: 2}, {URI: "c", Length: -1, Duration: 1}}},
		{Name: "audio", Pieces: []Piece{{URI: "i", Length: 50, Init: true}, {URI: "x", Length: 300, Offset: 50}}},
	}}
	st := &runState{job: &Job{Plan: p}, done: [][]int64{make([]int64, 3), make([]int64, 2)}}
	if got := st.estimate(); got != 5000+350 { // 8000 bit/s = 1000 B/s × 5 s, plus the audio's ranges
		t.Errorf("estimate before any piece = %d", got)
	}
	st.done[0][0] = 1201 // 1200 bytes finished
	if got := st.estimate(); got != 1200*3+350 {
		t.Errorf("estimate after one piece = %d", got)
	}
}

func TestReserveParts(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "talk (1).mp4"), nil, 0o644) // a finished earlier download
	var got []string
	for range 3 {
		p, err := ReserveParts(dir, "talk")
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, filepath.Base(p))
	}
	if want := []string{"talk.parts", "talk (2).parts", "talk (3).parts"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("reserved %v, want %v", got, want)
	}
}
