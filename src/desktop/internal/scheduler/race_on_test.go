// SPDX-License-Identifier: GPL-3.0-or-later

//go:build race

package scheduler

import "time"

// raceSlack widens timing checks under the race detector, which slows every instruction several
// times over: the time between the limiter letting a request go and the server seeing it then
// varies by more than the normal slack. The normal build checks the timing closely.
const raceSlack = 15 * time.Millisecond
