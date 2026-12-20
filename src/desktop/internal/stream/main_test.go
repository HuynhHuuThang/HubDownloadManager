// SPDX-License-Identifier: GPL-3.0-or-later

package stream

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestMain lets this test binary stand in for ffmpeg and ffprobe: run with HUBDL_FAKE_FFMPEG set,
// it acts as one of them instead of running the tests. That gives the failure paths a "ffmpeg"
// that fails on purpose, without needing a real one.
func TestMain(m *testing.M) {
	if mode := os.Getenv("HUBDL_FAKE_FFMPEG"); mode != "" {
		os.Exit(fakeFFmpeg(mode, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeFFmpeg modes:
//
//	ok      writes "joined as <format>" to the output
//	no-mp4  fails like ffmpeg does for a codec MP4 can't hold; Matroska works
//	fail    fails like ffmpeg does on pieces that aren't media
//	slow    waits 30 s (to be canceled)
//
// It appends its arguments, and any concat list's contents, to $HUBDL_FAKE_LOG. As ffprobe it
// answers $HUBDL_FAKE_DURATION (default 6.0).
func fakeFFmpeg(mode string, args []string) int {
	if slices.Contains(args, "-version") {
		fmt.Println("ffmpeg version fake-1.0 Copyright (c) the HubDownload tests")
		return 0
	}
	if slices.Contains(args, "-show_entries") {
		fmt.Println(valueOrDefault(os.Getenv("HUBDL_FAKE_DURATION"), "6.0"))
		return 0
	}
	if log := os.Getenv("HUBDL_FAKE_LOG"); log != "" {
		f, _ := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		fmt.Fprintln(f, strings.Join(args, " "))
		for i, a := range args {
			if a == "concat" && i+4 < len(args) && args[i+3] == "-i" { // -f concat -safe 0 -i LIST
				data, _ := os.ReadFile(args[i+4])
				f.Write(data)
			}
		}
		f.Close()
	}
	out, format := args[len(args)-1], ""
	for i := len(args) - 2; i >= 0; i-- {
		if args[i] == "-f" {
			format = args[i+1]
			break
		}
	}
	switch {
	case mode == "fail":
		fmt.Fprintln(os.Stderr, "[mpegts @ 0x1] Packet corrupt")
		fmt.Fprintln(os.Stderr, "video-00000.ts: Invalid data found when processing input")
		return 1
	case mode == "no-mp4" && format == "mp4":
		os.WriteFile(out, []byte("half"), 0o644) // ffmpeg may leave a partial file behind
		fmt.Fprintln(os.Stderr, "[mp4 @ 0x1] Could not find tag for codec vorbis in stream #1, codec not currently supported in container")
		return 1
	case mode == "slow":
		time.Sleep(30 * time.Second)
	}
	if err := os.WriteFile(out, []byte("joined as "+format), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func valueOrDefault(s, fallback string) string {
	if s != "" {
		return s
	}
	return fallback
}
