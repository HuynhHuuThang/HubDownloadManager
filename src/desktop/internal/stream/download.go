// SPDX-License-Identifier: GPL-3.0-or-later

package stream

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// Job downloads a Plan's pieces into a folder of their own: one file per piece, named by
// PieceFile. A piece whose file is there is done and never fetched again, so running the job again
// after a pause, a failure or a restart fetches only what is missing.
type Job struct {
	Plan        *Plan
	Dir         string // the .parts folder; created if missing
	Connections int    // pieces downloading at once; less than 1 means 1
	// Get downloads one piece into path (its bytes in path + ".part" until it is complete),
	// telling onBytes as they arrive, and returns the requests it sent.
	Get func(ctx context.Context, p Piece, path string, onBytes func(int64)) (requests int, err error)
	// Keys fetches AES-128 keys (aes.go). Nil: an encrypted piece fails the job.
	Keys       *Keys
	OnProgress func(Progress) // every Every while running, and once at the end
	Every      time.Duration  // default 500 ms
}

// Progress is how far a Job is.
type Progress struct {
	Done, Total int   // pieces
	Received    int64 // bytes on disk: finished pieces and the .part files of running ones
	Size        int64 // the estimated total, exact once every piece is in
	Requests    int   // sent by this run
	Active      int   // pieces downloading right now
}

// Files lists each track's piece files, in playing order: what joining needs.
func (j *Job) Files() [][]string {
	out := make([][]string, len(j.Plan.Tracks))
	for t, track := range j.Plan.Tracks {
		for i, p := range track.Pieces {
			out[t] = append(out[t], filepath.Join(j.Dir, PieceFile(track.Name, i, p)))
		}
	}
	return out
}

// task is one piece still to download.
type task struct {
	track, index int
	piece        Piece
	path         string
}

// Run downloads every missing piece, Connections at a time. The first piece that fails stops the
// others and is the error; the pieces already finished stay.
func (j *Job) Run(ctx context.Context) error {
	if err := os.MkdirAll(j.Dir, 0o755); err != nil {
		return err
	}
	st := &runState{job: j, done: make([][]int64, len(j.Plan.Tracks))}
	var todo []task
	for t, track := range j.Plan.Tracks {
		st.done[t] = make([]int64, len(track.Pieces))
		for i, p := range track.Pieces {
			path := filepath.Join(j.Dir, PieceFile(track.Name, i, p))
			st.total++
			// A decrypted piece is shorter than its byte range (the padding is gone), so only a clear one
			// is held to the range's length.
			if fi, err := os.Stat(path); err == nil && (p.Length < 0 || p.Key != nil || fi.Size() == p.Length) {
				st.done[t][i] = fi.Size() + 1 // +1: a piece can be empty and still done
				st.doneCount++
				st.received.Add(fi.Size())
				continue
			}
			for _, partial := range []string{path + ".part", path + ".enc", path + ".enc.part"} {
				if fi, err := os.Stat(partial); err == nil {
					st.received.Add(fi.Size()) // Get continues it, or it is decrypted
				}
			}
			todo = append(todo, task{track: t, index: i, piece: p, path: path})
		}
	}

	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	tasks := make(chan task)
	var wg sync.WaitGroup
	for range max(j.Connections, 1) {
		wg.Go(func() {
			for t := range tasks {
				st.active.Add(1)
				n, err := j.get(ctx, t, func(b int64) { st.received.Add(b) })
				st.active.Add(-1)
				st.requests.Add(int64(n))
				if err != nil {
					stop(fmt.Errorf("%s piece %d of %d (%s): %w", j.Plan.Tracks[t.track].Name, t.index+1,
						len(j.Plan.Tracks[t.track].Pieces), hostOf(t.piece.URI), err))
					continue
				}
				st.finished(t)
			}
		})
	}
	stopReports := func() {}
	if j.OnProgress != nil {
		stopReports = every(cmp.Or(j.Every, 500*time.Millisecond), func() { j.OnProgress(st.progress()) })
	}
	go func() {
		defer close(tasks)
		for _, t := range todo {
			select {
			case tasks <- t:
			case <-ctx.Done():
				return
			}
		}
	}()
	wg.Wait()
	stopReports()
	if j.OnProgress != nil {
		j.OnProgress(st.progress())
	}
	if err := context.Cause(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return err // a piece failed: its error, not the "canceled" it caused in the others
	}
	return ctx.Err()
}

// get downloads one piece, and decrypts it when it is encrypted: into path + ".enc" first, then
// into path. A complete .enc from an earlier run is decrypted without downloading it again.
func (j *Job) get(ctx context.Context, t task, onBytes func(int64)) (int, error) {
	k := t.piece.Key
	if k == nil {
		return j.Get(ctx, t.piece, t.path, onBytes)
	}
	if j.Keys == nil {
		return 0, errors.New("an AES-128 piece, with no way to fetch its key")
	}
	enc, requests := t.path+".enc", 0
	if _, err := os.Stat(enc); err != nil {
		var err error
		if requests, err = j.Get(ctx, t.piece, enc, onBytes); err != nil {
			return requests, err
		}
	}
	key, err := j.Keys.Get(ctx, k.URI)
	if err != nil {
		return requests, fmt.Errorf("the AES-128 key: %w", err)
	}
	return requests, decryptFile(enc, t.path, key, IV(t.piece))
}

type runState struct {
	job       *Job
	mu        sync.Mutex
	done      [][]int64 // per track and piece: the finished size + 1, or 0 while missing
	doneCount int
	total     int
	received  atomic.Int64
	requests  atomic.Int64
	active    atomic.Int32
}

func (st *runState) finished(t task) {
	size := int64(0)
	if fi, err := os.Stat(t.path); err == nil {
		size = fi.Size()
	}
	st.mu.Lock()
	st.done[t.track][t.index] = size + 1
	st.doneCount++
	st.mu.Unlock()
}

func (st *runState) progress() Progress {
	st.mu.Lock()
	defer st.mu.Unlock()
	return Progress{
		Done: st.doneCount, Total: st.total, Received: st.received.Load(), Size: st.estimate(),
		Requests: int(st.requests.Load()), Active: int(st.active.Load()),
	}
}

// estimate is the total size (contract 9): per track, the known lengths of byte-range pieces plus,
// for the others, the average of the finished ones; before any is finished, the playlist's
// bandwidth over their duration. Exact once every piece is in. Callers hold mu.
func (st *runState) estimate() int64 {
	var total int64
	for t, track := range st.job.Plan.Tracks {
		var known, doneBytes int64
		var doneN, unknownN int
		var unknownDur float64
		for i, p := range track.Pieces {
			switch d := st.done[t][i]; {
			case d > 0:
				known += d - 1
			case p.Length >= 0:
				known += p.Length
			default:
				unknownN++
				unknownDur += p.Duration
				continue
			}
			if p.Length < 0 {
				doneBytes, doneN = doneBytes+st.done[t][i]-1, doneN+1
			}
		}
		switch {
		case unknownN == 0:
		case doneN > 0:
			known += doneBytes / int64(doneN) * int64(unknownN)
		default:
			known += int64(float64(track.Bandwidth) / 8 * unknownDur)
		}
		total += known
	}
	return total
}

// ReserveParts creates the folder for a stream's pieces in dir: "<stem>.parts", or "<stem> (1).parts"
// and so on when that name, or the final "<stem>.mp4" or "<stem>.mkv", is taken. Creating the
// folder is the reservation: two jobs can't get the same one.
func ReserveParts(dir, stem string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	for n := 0; n < 10000; n++ {
		name := stem
		if n > 0 {
			name = fmt.Sprintf("%s (%d)", stem, n)
		}
		base := filepath.Join(dir, name)
		if exists(base+".mp4") || exists(base+".mkv") {
			continue
		}
		err := os.Mkdir(base+".parts", 0o755)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		return base + ".parts", nil
	}
	return "", fmt.Errorf("no free name for %q in %s", stem, dir)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// hostOf gives the host for error messages, never the whole URL: signed URLs carry secrets.
func hostOf(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		return u.Host
	}
	return "server"
}

// every calls f every d until stop, which waits for a call in progress to end.
func every(d time.Duration, f func()) (stop func()) {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		t := time.NewTicker(d)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				f()
			case <-done:
				return
			}
		}
	})
	return func() {
		close(done)
		wg.Wait()
	}
}
