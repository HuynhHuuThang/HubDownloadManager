// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"slices"
	"strings"
	"testing"
)

// span is a segment's [start, end] and how far it got, for compact comparisons.
type span struct{ start, written, next, end int64 }

func spans(sg *segmenter) []span {
	var out []span
	for _, s := range sg.segments {
		out = append(out, span{s.start, s.written, s.next, s.end})
	}
	return out
}

// writeChunk claims and commits n bytes of s, like a worker writing one chunk.
func writeChunk(t *testing.T, sg *segmenter, s *segment, n int64) (keep int64, last bool) {
	t.Helper()
	offset, keep, last := sg.claim(s, n)
	sg.commit(s, offset+keep)
	return keep, last
}

func TestNewSegmenterSplitsEvenly(t *testing.T) {
	sg := newSegmenter(10, 3, 1, true)
	want := []span{{0, 0, 0, 3}, {4, 4, 4, 7}, {8, 8, 8, 9}}
	if got := spans(sg); !slices.Equal(got, want) {
		t.Fatalf("segments = %v, want %v", got, want)
	}
	for i := range 3 {
		if s := sg.take(); s == nil || s.id != i {
			t.Fatalf("take %d = %v, want segment %d from the pending queue", i, s, i)
		}
	}
}

func TestStealCutsTheBiggestInHalf(t *testing.T) {
	sg := newSegmenter(10, 3, 1, true)
	sg.take()
	sg.take()
	sg.take()
	// Unclaimed: 4, 4, 2 bytes. The tie goes to the lower id, which keeps the first half.
	thief := sg.take()
	if thief == nil {
		t.Fatal("no steal")
	}
	want := []span{{0, 0, 0, 1}, {4, 4, 4, 7}, {8, 8, 8, 9}, {2, 2, 2, 3}}
	if got := spans(sg); !slices.Equal(got, want) {
		t.Fatalf("segments = %v, want %v", got, want)
	}
	if sg.steals != 1 {
		t.Fatalf("steals = %d", sg.steals)
	}
}

func TestStealPicksTheMostUnclaimed(t *testing.T) {
	sg := newSegmenter(3000, 3, 100, true)
	a, b, c := sg.take(), sg.take(), sg.take()
	writeChunk(t, sg, a, 900) // 100 left
	writeChunk(t, sg, b, 200) // 800 left: the victim
	writeChunk(t, sg, c, 500) // 500 left
	thief := sg.take()
	if thief == nil || b.end != 1599 || thief.start != 1600 {
		t.Fatalf("thief %v, b.end %d: want b cut at 1200 + 400", thief, b.end)
	}
}

func TestStealFloor(t *testing.T) {
	for _, tc := range []struct {
		name               string
		total              int64
		wantVictimEnd      int64 // -1: no steal
		wantThiefStart     int64
		wantThiefUnclaimed int64
	}{
		{"exactly 2 x floor splits into two floors", 200, 99, 100, 100},
		{"one byte short does not split", 199, -1, 0, 0},
		{"odd size: the thief takes the extra byte", 201, 99, 100, 101},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sg := newSegmenter(tc.total, 1, 100, true)
			victim := sg.take()
			thief := sg.take()
			if tc.wantVictimEnd < 0 {
				if thief != nil {
					t.Fatalf("stole %v from %d bytes with floor 100", thief, tc.total)
				}
				return
			}
			if thief == nil {
				t.Fatal("no steal")
			}
			if victim.end != tc.wantVictimEnd || thief.start != tc.wantThiefStart || thief.end-thief.next+1 != tc.wantThiefUnclaimed {
				t.Fatalf("victim end %d, thief [%d, %d]", victim.end, thief.start, thief.end)
			}
		})
	}
}

func TestStealNeverTakesClaimedBytes(t *testing.T) {
	sg := newSegmenter(400, 1, 100, true)
	s := sg.take()
	offset, keep, _ := sg.claim(s, 150) // claimed, not yet written
	thief := sg.take()                  // unclaimed: 250 bytes, cut at 150 + 125
	if thief == nil || thief.start != 275 || s.end != 274 {
		t.Fatalf("thief %v, victim end %d; want the cut at 275", thief, s.end)
	}
	sg.commit(s, offset+keep)

	keep, last := writeChunk(t, sg, s, 200)
	if keep != 125 || !last {
		t.Fatalf("victim's next chunk kept %d (last %v), want 125 and last: its end moved", keep, last)
	}
	if s.state != segDone {
		t.Fatalf("victim state %v, want done", s.state)
	}
}

func TestOneByteFile(t *testing.T) {
	sg := newSegmenter(1, 4, 128*1024, true)
	if len(sg.segments) != 1 {
		t.Fatalf("%d segments for a 1-byte file", len(sg.segments))
	}
	s := sg.take()
	if sg.take() != nil {
		t.Fatal("stole from a 1-byte segment")
	}
	if keep, last := writeChunk(t, sg, s, 64*1024); keep != 1 || !last {
		t.Fatalf("keep %d, last %v", keep, last)
	}
	if sg.progress() != 1 || !sg.finished() {
		t.Fatalf("progress %d, finished %v", sg.progress(), sg.finished())
	}
}

func TestEmptySegmenter(t *testing.T) {
	sg := newSegmenter(0, 4, 1, true)
	if sg.take() != nil || !sg.finished() {
		t.Fatal("an empty file has nothing to download and is finished at once")
	}
}

func TestFixedSplitNeverSteals(t *testing.T) {
	sg := newSegmenter(1<<20, 2, 1, false)
	sg.take()
	sg.take()
	if s := sg.take(); s != nil {
		t.Fatalf("dynamic=false stole %v", s)
	}
}

func TestReleasePutsTheSegmentBack(t *testing.T) {
	sg := newSegmenter(1000, 2, 100, true)
	a := sg.take()
	sg.take()
	writeChunk(t, sg, a, 100)
	sg.claim(a, 50) // claimed, then the request fails before the write
	sg.release(a)
	if a.state != segPending || a.next != a.written || a.written != 100 {
		t.Fatalf("after release: %+v; want pending with next = written = 100", *a)
	}
	// The pending queue comes before any steal.
	if s := sg.take(); s != a || sg.steals != 0 {
		t.Fatalf("take = %v (steals %d), want the released segment back", s, sg.steals)
	}
}

func TestProgress(t *testing.T) {
	sg := newSegmenter(1000, 2, 100, true)
	a, b := sg.take(), sg.take()
	writeChunk(t, sg, a, 300)
	sg.claim(b, 200) // claimed but not written: not progress yet
	if got := sg.progress(); got != 300 {
		t.Fatalf("progress = %d, want 300", got)
	}
}

func TestSnapshotAndRestore(t *testing.T) {
	sg := newSegmenter(1000, 2, 100, true)
	a, b := sg.take(), sg.take()
	writeChunk(t, sg, a, 500) // a is done
	writeChunk(t, sg, b, 120)
	sg.claim(b, 80) // in flight when the engine stops: must be downloaded again

	saved := sg.snapshot()
	if want := []SavedSegment{{Start: 500, Written: 620, End: 999}}; !slices.Equal(saved, want) {
		t.Fatalf("snapshot = %v, want %v (done segments left out, written not next)", saved, want)
	}

	r, err := restoreSegmenter(1000, 100, true, saved)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.progress(); got != 620 {
		t.Fatalf("restored progress = %d, want 620 (the done range counts)", got)
	}
	s := r.take()
	if s == nil || s.next != 620 || s.end != 999 {
		t.Fatalf("restored take = %v, want [620, 999]", s)
	}
}

func TestRestoreRejectsBadSnapshots(t *testing.T) {
	for _, tc := range []struct {
		name  string
		saved []SavedSegment
		want  string
	}{
		{"past the end", []SavedSegment{{Start: 900, Written: 900, End: 1000}}, "outside"},
		{"overlap", []SavedSegment{{0, 0, 499}, {400, 400, 999}}, "overlap"},
		{"written beyond end", []SavedSegment{{Start: 0, Written: 600, End: 499}}, "written"},
		{"written before start", []SavedSegment{{Start: 100, Written: 50, End: 499}}, "written"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := restoreSegmenter(1000, 100, true, tc.saved)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one about %q", err, tc.want)
			}
		})
	}
}
