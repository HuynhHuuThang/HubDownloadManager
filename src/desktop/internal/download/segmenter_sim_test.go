// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"cmp"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

// The simulation drives the segmenter the way real workers do, with a fake clock instead of a
// network. Each step, every worker (in random order) does one thing: take, claim, commit, or fail
// and release. So other workers' steals land between one worker's claim and its commit, which is
// exactly where a locking mistake would show. The design's invariants are checked after every
// single operation.

type simWorker struct {
	speed int64 // the most bytes one chunk can carry
	wait  int   // steps until its request answers or its backoff ends
	seg   *segment
	// a claimed chunk that isn't committed yet
	claimed      bool
	offset, keep int64
	last, gone   bool
}

type sim struct {
	t         *testing.T
	rng       *rand.Rand
	desc      string // the parameters, printed with any failure so it can be replayed
	sg        *segmenter
	workers   []*simWorker
	dropRate  float64 // chance that a request fails at any one step
	latency   int     // steps between sending a request and the first byte
	committed [][2]int64
	progress  int64
	steps     int
	drops     int // releases; inFlight counts those that dropped a claimed chunk
	inFlight  int
}

func (s *sim) fail(format string, args ...any) {
	s.t.Helper()
	s.t.Fatalf("%s, step %d: %s", s.desc, s.steps, fmt.Sprintf(format, args...))
}

// run drives the workers until all of them exit, then checks the file came out complete.
func (s *sim) run() {
	s.t.Helper()
	for s.steps = 1; ; s.steps++ {
		if s.steps > 5_000_000 {
			s.fail("did not finish")
		}
		active := 0
		for _, i := range s.rng.Perm(len(s.workers)) {
			if w := s.workers[i]; !w.gone {
				active++
				s.act(w)
				s.check()
			}
		}
		if active == 0 {
			break
		}
	}

	if !s.sg.finished() || s.progress != s.sg.total {
		s.fail("workers exited with progress %d of %d", s.progress, s.sg.total)
	}
	// Every byte was committed exactly once: no gaps, no double writes.
	slices.SortFunc(s.committed, func(a, b [2]int64) int { return cmp.Compare(a[0], b[0]) })
	pos := int64(0)
	for _, c := range s.committed {
		if c[0] != pos {
			s.fail("committed bytes jump from %d to %d", pos, c[0])
		}
		pos = c[1]
	}
	if pos != s.sg.total {
		s.fail("committed bytes end at %d of %d", pos, s.sg.total)
	}
}

// act makes w do its next single operation.
func (s *sim) act(w *simWorker) {
	if w.wait > 0 {
		w.wait--
		return
	}
	switch {
	case w.seg == nil:
		if w.seg = s.sg.take(); w.seg == nil {
			w.gone = true // nothing worth taking: the worker exits
			return
		}
		w.wait = s.latency
	case s.rng.Float64() < s.dropRate: // the connection drops, with or without a chunk in flight
		s.drops++
		if w.claimed {
			s.inFlight++
		}
		s.sg.release(w.seg)
		w.seg, w.claimed = nil, false
		w.wait = s.rng.IntN(4) // backoff
	case !w.claimed:
		n := 1 + s.rng.Int64N(w.speed)
		w.offset, w.keep, w.last = s.sg.claim(w.seg, n)
		if w.keep < 1 {
			s.fail("claim on an active segment returned %d bytes", w.keep)
		}
		w.claimed = true
	default:
		s.sg.commit(w.seg, w.offset+w.keep)
		s.committed = append(s.committed, [2]int64{w.offset, w.offset + w.keep})
		w.claimed = false
		if w.last {
			if w.seg.state != segDone {
				s.fail("segment %d: the last chunk is committed but its state is %v", w.seg.id, w.seg.state)
			}
			w.seg = nil
		}
	}
}

// check asserts the design's invariants (section 5).
func (s *sim) check() {
	s.t.Helper()
	sg := s.sg
	owners := map[*segment]int{}
	for _, w := range s.workers {
		if w.seg != nil {
			owners[w.seg]++
		}
	}
	segs := slices.Clone(sg.segments)
	for _, g := range segs {
		if !(g.start <= g.written && g.written <= g.next && g.next <= g.end+1) {
			s.fail("segment %d: start %d, written %d, next %d, end %d", g.id, g.start, g.written, g.next, g.end)
		}
		want := 0
		if g.state == segActive {
			want = 1
		}
		if owners[g] != want {
			s.fail("segment %d is %v with %d owners", g.id, g.state, owners[g])
		}
	}
	slices.SortFunc(segs, func(a, b *segment) int { return cmp.Compare(a.start, b.start) })
	pos := int64(0)
	for _, g := range segs {
		if g.start != pos {
			s.fail("segments jump from byte %d to %d (gap or overlap)", pos, g.start)
		}
		pos = g.end + 1
	}
	if pos != sg.total {
		s.fail("segments end at byte %d of %d", pos, sg.total)
	}
	p := sg.progress()
	if p < s.progress || p > sg.total {
		s.fail("progress went from %d to %d (total %d)", s.progress, p, sg.total)
	}
	s.progress = p
}

func newSim(t *testing.T, seed uint64, total int64, speeds []int64, floor int64, dynamic bool, dropRate float64, latency int) *sim {
	s := &sim{
		t:        t,
		rng:      rand.New(rand.NewPCG(seed, 0x5e9)),
		desc:     fmt.Sprintf("seed %d: total %d, workers %d, floor %d, dynamic %v, drop %.3f, latency %d", seed, total, len(speeds), floor, dynamic, dropRate, latency),
		sg:       newSegmenter(total, len(speeds), floor, dynamic),
		dropRate: dropRate,
		latency:  latency,
	}
	for _, sp := range speeds {
		s.workers = append(s.workers, &simWorker{speed: sp})
	}
	return s
}

func TestSegmenterSimulation(t *testing.T) {
	var runs, steals, drops, inFlight int
	defer func() {
		// A pass only means something if the hard cases happened, so make sure they did.
		t.Logf("%d runs: %d steals, %d drops (%d with a chunk in flight)", runs, steals, drops, inFlight)
		if steals < 1000 || inFlight < 100 {
			t.Errorf("too few steals or in-flight drops to trust this test")
		}
	}()
	for seed := range uint64(1000) {
		r := rand.New(rand.NewPCG(seed, 1))
		var total int64
		switch r.IntN(3) { // tiny files find boundary bugs, bigger ones find steal bugs
		case 0:
			total = r.Int64N(12)
		case 1:
			total = 1 + r.Int64N(5000)
		default:
			total = 1 + r.Int64N(2<<20)
		}
		speeds := make([]int64, 1+r.IntN(16))
		for i := range speeds {
			speeds[i] = 1 + r.Int64N(64*1024)
		}
		floor := []int64{1, 7, 100, 1024, 32 * 1024, 128 * 1024}[r.IntN(6)]
		dropRate := []float64{0, 0, 0.01, 0.05}[r.IntN(4)]
		s := newSim(t, seed, total, speeds, floor, r.IntN(4) > 0, dropRate, r.IntN(3))
		s.run()
		runs, steals, drops, inFlight = runs+1, steals+s.sg.steals, drops+s.drops, inFlight+s.inFlight
	}
}

// The design (section 3) expects about N × log2(size / (N × floor)) steals: 4 × 11 = 44 for 1 GiB,
// 4 connections and 128 KiB. Few steals means few extra requests to the server.
func TestStealCountBound(t *testing.T) {
	const (
		total = 1 << 30
		chunk = 64 * 1024
		floor = 128 * 1024
	)
	expected := 4 * math.Log2(total/(4*floor))
	for _, tc := range []struct {
		name   string
		speeds []int64
	}{
		{"equal speeds", []int64{chunk, chunk, chunk, chunk}},
		{"one 4x slower", []int64{chunk / 4, chunk, chunk, chunk}},
		{"all different", []int64{chunk / 8, chunk / 3, chunk / 2, chunk}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSim(t, 7, total, tc.speeds, floor, true, 0, 1)
			s.run()
			t.Logf("%d steals (design estimate %.0f)", s.sg.steals, expected)
			if float64(s.sg.steals) > 2*expected {
				t.Fatalf("%d steals, more than twice the design's estimate of %.0f", s.sg.steals, expected)
			}
		})
	}
}

// With one connection 4x slower, the fixed split waits for it; stealing shares its work out.
// Ideal times: fixed = the slow worker's quarter at 1/4 speed = 1 unit; dynamic = the whole file at
// 3.25 speeds ≈ 0.31 units.
func TestDynamicSplitBeatsFixedOnUnevenSpeeds(t *testing.T) {
	const chunk = 64 * 1024
	speeds := []int64{chunk / 4, chunk, chunk, chunk}
	steps := func(dynamic bool) int {
		s := newSim(t, 3, 64<<20, speeds, 128*1024, dynamic, 0, 1)
		s.run()
		return s.steps
	}
	fixed, dynamic := steps(false), steps(true)
	t.Logf("fixed: %d steps, dynamic: %d steps (%.2fx)", fixed, dynamic, float64(dynamic)/float64(fixed))
	if float64(dynamic) > 0.5*float64(fixed) {
		t.Fatalf("dynamic took %d steps and fixed %d: stealing should at least halve the time", dynamic, fixed)
	}
}
