// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
)

// Limit is `hubdl limit [MiB/s | off]` (spec v2 contracts 10 and 14): without an argument it shows
// the speed limit for everything the engine downloads; with one it sets it, for running downloads
// too. A number is MiB per second ("2", "0.5"); "off" (or "0") removes the limit.
func Limit(e Env, args []string) int {
	fs := newFlags("limit", e.Stderr)
	pos, err := parseArgs(fs, args)
	if err != nil {
		return 2
	}
	if len(pos) > 1 {
		return e.usage("limit [MiB/s | off]")
	}
	var bps int64
	if len(pos) == 1 {
		if bps, err = parseRate(pos[0]); err != nil {
			fmt.Fprintf(e.Stderr, "hubdl limit: %v\n", err)
			return 2
		}
	}
	c := e.connect("limit")
	if c == nil {
		return 1
	}
	if len(pos) == 0 {
		s, err := c.Settings()
		if err != nil {
			return e.fail("limit", err)
		}
		fmt.Fprintln(e.Stdout, limitText(s.MaxBytesPerSecond))
		return 0
	}
	s, err := c.ChangeSettings(map[string]any{"maxBytesPerSecond": bps})
	var ae *client.APIError
	if errors.As(err, &ae) && ae.Code == "invalid_settings" {
		fmt.Fprintf(e.Stderr, "hubdl limit: %s: the limit is 0.0625 (64 KiB/s) to 10240 MiB/s, or off\n", pos[0])
		return 1
	}
	if err != nil {
		return e.fail("limit", err)
	}
	fmt.Fprintln(e.Stdout, limitText(s.MaxBytesPerSecond))
	return 0
}

// parseRate reads MiB/s, or off, as bytes per second.
func parseRate(s string) (int64, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "off" || s == "none" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(strings.TrimSuffix(s, "mib/s"), 64)
	if err != nil || f < 0 || math.IsInf(f, 0) || math.IsNaN(f) {
		return 0, fmt.Errorf("%q: give MiB per second (like 2 or 0.5), or off", s)
	}
	return int64(math.Round(f * (1 << 20))), nil
}

func limitText(bps int64) string {
	if bps == 0 {
		return "speed limit: off"
	}
	return "speed limit: " + byteSize(bps) + "/s for everything"
}
