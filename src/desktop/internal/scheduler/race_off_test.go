// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !race

package scheduler

import "time"

// raceSlack is 0 without the race detector; see race_on_test.go.
const raceSlack = 0 * time.Millisecond
