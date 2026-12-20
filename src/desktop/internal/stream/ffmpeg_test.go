// SPDX-License-Identifier: GPL-3.0-or-later

package stream

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeInstall copies this test binary into a new folder as ffmpeg (and ffprobe, if asked), so the
// finder has a real program to find, which answers -version as "fake-1.0".
func fakeInstall(t *testing.T, withProbe bool) string {
	t.Helper()
	t.Setenv("HUBDL_FAKE_FFMPEG", "ok")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	names := []string{"ffmpeg"}
	if withProbe {
		names = append(names, "ffprobe")
	}
	for _, n := range names {
		if runtime.GOOS == "windows" {
			n += ".exe"
		}
		copyFile(t, self, filepath.Join(dir, n))
	}
	return dir
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
}

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// The ffmpegPath setting may name the folder or the program; ffprobe is taken from beside it.
func TestFindConfiguredFFmpeg(t *testing.T) {
	dir := fakeInstall(t, true)
	t.Setenv("PATH", "") // nothing on PATH: only the setting can find it
	for _, configured := range []string{dir, filepath.Join(dir, exe("ffmpeg"))} {
		tools, err := (&FFmpeg{Configured: func() string { return configured }}).Find()
		if err != nil {
			t.Fatalf("%s: %v", configured, err)
		}
		if tools.FFmpeg != filepath.Join(dir, exe("ffmpeg")) || tools.FFprobe != filepath.Join(dir, exe("ffprobe")) || tools.Version != "fake-1.0" {
			t.Errorf("%s: %+v", configured, tools)
		}
	}
}

// Without the setting, PATH is searched; with neither, the spec's message.
func TestFindFFmpegOnPath(t *testing.T) {
	dir := fakeInstall(t, false)
	t.Setenv("PATH", dir)
	tools, err := (&FFmpeg{}).Find()
	if err != nil || tools.FFmpeg != filepath.Join(dir, exe("ffmpeg")) || tools.FFprobe != "" {
		t.Fatalf("on PATH: %+v, %v (no ffprobe there)", tools, err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := (&FFmpeg{}).Find(); !errors.Is(err, ErrNoFFmpeg) || err.Error() != ErrNoFFmpeg.Error() {
		t.Fatalf("nowhere: %v", err)
	}
}

// A setting that points nowhere says where it looked.
func TestFindConfiguredButMissing(t *testing.T) {
	t.Setenv("PATH", fakeInstall(t, true)) // PATH has one, but the setting wins
	missing := filepath.Join(t.TempDir(), "ffmpeg", exe("ffmpeg"))
	_, err := (&FFmpeg{Configured: func() string { return missing }}).Find()
	if !errors.Is(err, ErrNoFFmpeg) || !strings.Contains(err.Error(), missing) {
		t.Fatalf("err = %v", err)
	}
}

// A new setting is seen at once (the answer is kept per setting), and so is a fresh install
// after the answer is stale.
func TestFindNoticesChanges(t *testing.T) {
	dir := fakeInstall(t, false)
	t.Setenv("PATH", "")
	configured := ""
	f := &FFmpeg{Configured: func() string { return configured }}
	if _, err := f.Find(); err == nil {
		t.Fatal("found ffmpeg with no setting and nothing on PATH")
	}
	configured = dir
	if _, err := f.Find(); err != nil {
		t.Fatalf("after setting the path: %v", err)
	}
}

func TestVersion(t *testing.T) {
	for out, want := range map[string]string{
		"ffmpeg version 9.0.1-essentials_build-www.gyan.dev Copyright (c) 2000-2026\nbuilt with gcc": "9.0.1-essentials_build-www.gyan.dev",
		"ffmpeg version n7.1 Copyright": "n7.1",
		"something else":                "unknown",
	} {
		if got := version([]byte(out)); got != want {
			t.Errorf("version(%q) = %q, want %q", out, got, want)
		}
	}
}
