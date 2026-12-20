// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"cmp"
	"fmt"
	"slices"
	"sync"
)

// The segmenter decides which worker downloads which bytes (design: docs/design/dynamic_segmentation.md,
// sections 3 to 5). It has no network or disk code, so it is tested with plain numbers.
//
// A worker's loop is take → (claim → write → commit)… → take. When a worker runs out of work it steals
// the second half of the segment with the most unclaimed bytes, so one slow connection can't hold
// up the whole file.

type segState int

const (
	segPending segState = iota // on the pending queue, no worker
	segActive                  // owned by exactly one worker
	segDone                    // every byte up to end is written
)

func (s segState) String() string { return [...]string{"pending", "active", "done"}[s] }

// segment is a byte range of the file. Its fields are guarded by segmenter.mu.
type segment struct {
	id      int
	start   int64 // first byte, fixed when the segment is created
	written int64 // [start, written) is on disk
	next    int64 // [start, next) is claimed by the owner; next >= written
	end     int64 // last byte that still belongs here, inclusive; only a steal moves it, and only down
	state   segState

	attempts int // failed requests in a row; only the owner touches it, like next and written
}

func (s *segment) unclaimed() int64 { return s.end - s.next + 1 }

// SavedSegment is what the store keeps for an unfinished segment. It records written, never next:
// bytes claimed but not yet written when the engine stopped are downloaded again, never skipped.
type SavedSegment struct{ Start, Written, End int64 }

// segmenter is one job's segments. One mutex guards everything, and it is never held during
// network I/O, disk I/O or a rate-limiter wait: every method is a few lines of arithmetic.
type segmenter struct {
	mu       sync.Mutex
	total    int64
	floor    int64 // splitFloor: no steal creates a piece smaller than this
	dynamic  bool  // false: never steal (the POC's fixed split)
	segments []*segment
	pending  []*segment
	steals   int
}

// newSegmenter splits total bytes into n equal segments, all pending.
func newSegmenter(total int64, n int, floor int64, dynamic bool) *segmenter {
	sg := &segmenter{total: total, floor: max(floor, 1), dynamic: dynamic}
	if total > 0 {
		for _, r := range split(total, max(n, 1)) {
			sg.add(r.Start, r.Start, r.End)
		}
	}
	return sg
}

// restoreSegmenter rebuilds a job from its saved unfinished segments. The gaps between them were
// finished before the engine stopped, so they come back as done segments: the segments still
// cover the whole file, and progress counts those bytes.
func restoreSegmenter(total, floor int64, dynamic bool, saved []SavedSegment) (*segmenter, error) {
	saved = slices.Clone(saved)
	slices.SortFunc(saved, func(a, b SavedSegment) int { return cmp.Compare(a.Start, b.Start) })
	sg := &segmenter{total: total, floor: max(floor, 1), dynamic: dynamic}
	pos := int64(0) // first byte not yet covered by a segment
	for _, s := range saved {
		switch {
		case s.Start < 0 || s.End >= total || s.Start > s.End:
			return nil, fmt.Errorf("saved segment [%d, %d] is outside the %d-byte file", s.Start, s.End, total)
		case s.Start < pos:
			return nil, fmt.Errorf("saved segment [%d, %d] would overlap the one before it", s.Start, s.End)
		case s.Written < s.Start || s.Written > s.End+1:
			return nil, fmt.Errorf("saved segment [%d, %d] has written = %d", s.Start, s.End, s.Written)
		}
		if pos < s.Start {
			sg.add(pos, s.Start, s.Start-1) // finished before the stop
		}
		sg.add(s.Start, s.Written, s.End)
		pos = s.End + 1
	}
	if pos < total {
		sg.add(pos, total, total-1)
	}
	return sg, nil
}

// add appends a segment; unfinished ones go on the pending queue. Callers hold mu or own sg alone.
func (sg *segmenter) add(start, written, end int64) *segment {
	s := &segment{id: len(sg.segments), start: start, written: written, next: written, end: end, state: segDone}
	if written <= end {
		s.state = segPending
		sg.pending = append(sg.pending, s)
	}
	sg.segments = append(sg.segments, s)
	return s
}

// take gives a worker its next segment: the pending queue first, then a steal. nil means there
// is nothing worth taking, and the worker should exit.
func (sg *segmenter) take() *segment {
	sg.mu.Lock()
	defer sg.mu.Unlock()
	if len(sg.pending) > 0 {
		s := sg.pending[0]
		sg.pending = sg.pending[1:]
		s.state = segActive
		return s
	}
	if !sg.dynamic {
		return nil
	}
	return sg.steal()
}

// mayTake reports whether take would find something now: a waiting segment, or (with dynamic
// split) a segment big enough to cut. It claims nothing; take still decides.
func (sg *segmenter) mayTake() bool {
	sg.mu.Lock()
	defer sg.mu.Unlock()
	if len(sg.pending) > 0 {
		return true
	}
	if !sg.dynamic {
		return false
	}
	for _, s := range sg.segments {
		if s.state == segActive && s.unclaimed() >= 2*sg.floor {
			return true
		}
	}
	return false
}

// steal cuts the active segment with the most unclaimed bytes in half. The victim keeps
// [next, cut-1] and the thief gets [cut, end]. Both halves are at least floor bytes, and the cut
// is past next, so bytes the victim has already claimed are never given away.
func (sg *segmenter) steal() *segment {
	var victim *segment
	for _, s := range sg.segments {
		if s.state == segActive && (victim == nil || s.unclaimed() > victim.unclaimed()) {
			victim = s // ties keep the lower id
		}
	}
	if victim == nil || victim.unclaimed() < 2*sg.floor {
		return nil
	}
	cut := victim.next + victim.unclaimed()/2
	thief := &segment{id: len(sg.segments), start: cut, written: cut, next: cut, end: victim.end, state: segActive}
	victim.end = cut - 1
	sg.segments = append(sg.segments, thief)
	sg.steals++
	return thief
}

// want returns the bytes of s its owner should ask the server for: [next, end].
func (sg *segmenter) want(s *segment) (from, to int64) {
	sg.mu.Lock()
	defer sg.mu.Unlock()
	return s.next, s.end
}

// claim reserves up to n bytes of s for its owner to write at offset. keep is less than n when
// the end is near or moved down because of a steal; last says this was the segment's final chunk,
// so the owner should close its response and discard the rest.
func (sg *segmenter) claim(s *segment, n int64) (offset, keep int64, last bool) {
	sg.mu.Lock()
	defer sg.mu.Unlock()
	offset = s.next
	keep = max(min(n, s.unclaimed()), 0)
	s.next += keep
	return offset, keep, s.next > s.end
}

// commit records that [start, upTo) is on disk.
func (sg *segmenter) commit(s *segment, upTo int64) {
	sg.mu.Lock()
	defer sg.mu.Unlock()
	s.written = upTo
	if s.written > s.end {
		s.state = segDone
	}
}

// release hands back a segment whose request failed. Claimed but unwritten bytes become unclaimed
// again, and the segment waits on the pending queue for any worker, its old owner included.
func (sg *segmenter) release(s *segment) {
	sg.mu.Lock()
	defer sg.mu.Unlock()
	s.next = s.written
	if s.written > s.end {
		s.state = segDone
		return
	}
	s.state = segPending
	sg.pending = append(sg.pending, s)
}

// progress is the number of bytes on disk.
func (sg *segmenter) progress() int64 {
	sg.mu.Lock()
	defer sg.mu.Unlock()
	var n int64
	for _, s := range sg.segments {
		n += s.written - s.start
	}
	return n
}

// finished reports whether every byte is on disk.
func (sg *segmenter) finished() bool {
	sg.mu.Lock()
	defer sg.mu.Unlock()
	for _, s := range sg.segments {
		if s.state != segDone {
			return false
		}
	}
	return true
}

// stealCount is how many steals happened, for the job's report.
func (sg *segmenter) stealCount() int {
	sg.mu.Lock()
	defer sg.mu.Unlock()
	return sg.steals
}

// snapshot returns the unfinished segments for the store.
func (sg *segmenter) snapshot() []SavedSegment {
	sg.mu.Lock()
	defer sg.mu.Unlock()
	var out []SavedSegment
	for _, s := range sg.segments {
		if s.state != segDone {
			out = append(out, SavedSegment{Start: s.start, Written: s.written, End: s.end})
		}
	}
	return out
}
