// SPDX-License-Identifier: GPL-3.0-or-later

package stream

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ErrNoFFmpeg: stream jobs can't be joined without ffmpeg. The words are the spec's (contract 9).
var ErrNoFFmpeg = errors.New("stream jobs need ffmpeg: install it with `winget install ffmpeg`, or set its path in Settings")

// Tools are the programs joining uses.
type Tools struct {
	FFmpeg  string // the program
	FFprobe string // beside it, or on PATH; "" when there is none (only expect.duration needs it)
	Version string // as ffmpeg -version says, like "9.0.1-essentials_build-www.gyan.dev"
}

// FFmpeg finds ffmpeg: at the configured path (the ffmpegPath setting: the program, or its
// folder), else on PATH. The answer is kept for a few seconds, since health checks ask often; a
// new setting or a fresh install is seen within that time.
type FFmpeg struct {
	Configured func() string // the ffmpegPath setting; nil or "" means PATH

	mu   sync.Mutex
	key  string
	at   time.Time
	last Tools
	err  error
}

// findAgain is how long an answer is kept.
const findAgain = 10 * time.Second

// Find returns the tools, or ErrNoFFmpeg (wrapped with what was tried).
func (f *FFmpeg) Find() (Tools, error) {
	configured := ""
	if f.Configured != nil {
		configured = f.Configured()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.key == configured && time.Since(f.at) < findAgain && !f.at.IsZero() {
		return f.last, f.err
	}
	f.last, f.err = find(configured)
	f.key, f.at = configured, time.Now()
	return f.last, f.err
}

func find(configured string) (Tools, error) {
	exe := func(name string) string {
		if runtime.GOOS == "windows" {
			return name + ".exe"
		}
		return name
	}
	var t Tools
	if configured != "" {
		path := configured
		if fi, err := os.Stat(path); err == nil && fi.IsDir() {
			path = filepath.Join(path, exe("ffmpeg"))
		}
		if fi, err := os.Stat(path); err != nil || fi.IsDir() {
			return Tools{}, fmt.Errorf("%w (no ffmpeg at %s)", ErrNoFFmpeg, configured)
		}
		t.FFmpeg = path
	} else {
		path, err := exec.LookPath("ffmpeg")
		if err != nil {
			return Tools{}, ErrNoFFmpeg
		}
		t.FFmpeg = path
	}
	if probe := filepath.Join(filepath.Dir(t.FFmpeg), exe("ffprobe")); fileExists(probe) {
		t.FFprobe = probe
	} else if probe, err := exec.LookPath("ffprobe"); err == nil {
		t.FFprobe = probe
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := command(ctx, t.FFmpeg, "-hide_banner", "-version").Output()
	if err != nil {
		return Tools{}, fmt.Errorf("%w (%s doesn't run: %v)", ErrNoFFmpeg, t.FFmpeg, err)
	}
	t.Version = version(out)
	return t, nil
}

// version reads "ffmpeg version 9.0.1-essentials_build-www.gyan.dev Copyright …".
func version(out []byte) string {
	line, _, _ := bytes.Cut(out, []byte("\n"))
	if rest, ok := strings.CutPrefix(string(line), "ffmpeg version "); ok {
		v, _, _ := strings.Cut(rest, " ")
		return strings.TrimSpace(v)
	}
	return "unknown"
}

func fileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}
