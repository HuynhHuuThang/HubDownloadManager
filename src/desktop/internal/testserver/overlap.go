// SPDX-License-Identifier: GPL-3.0-or-later

package testserver

import (
	"slices"
	"time"
)

// Overlap returns the most requests in progress at once, and the longest stretch with more than
// limit. A client that closes a connection and opens a new one can briefly show one extra at the
// server during the teardown; longest tells that apart from a real extra connection.
func Overlap(reqs []Request, limit int) (peak int, longest time.Duration) {
	type event struct {
		at    time.Time
		delta int
	}
	var events []event
	for _, r := range reqs {
		if !r.Ended.IsZero() { // 404 and 429 replies are never in progress
			events = append(events, event{r.At, +1}, event{r.Ended, -1})
		}
	}
	slices.SortFunc(events, func(a, b event) int {
		if c := a.at.Compare(b.at); c != 0 {
			return c
		}
		return a.delta - b.delta // an end at the same instant as a start comes first
	})
	n := 0
	var since time.Time
	for _, ev := range events {
		n += ev.delta
		peak = max(peak, n)
		switch {
		case n > limit && since.IsZero():
			since = ev.at
		case n <= limit && !since.IsZero():
			longest = max(longest, ev.at.Sub(since))
			since = time.Time{}
		}
	}
	return peak, longest
}
