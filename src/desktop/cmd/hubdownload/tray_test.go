// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

func TestSpeedText(t *testing.T) {
	for in, want := range map[int64]string{
		0: "0 KB/s", -5: "0 KB/s", 1: "1 KB/s", 1024: "1 KB/s", 512 * 1024: "512 KB/s",
		1024 * 1024: "1.0 MB/s", 3565158: "3.4 MB/s", 2 * 1024 * 1024 * 1024: "2.0 GB/s",
	} {
		if got := speedText(in); got != want {
			t.Errorf("speedText(%d) = %q, want %q", in, got, want)
		}
	}
}

// "HubDownload: 2 downloading, 3.4 MB/s", and the speed limit when there is one (spec v2 #12).
func TestTooltip(t *testing.T) {
	cases := []struct {
		s     Status
		speed int64
		want  string
	}{
		{Status{Error: "no engine"}, 0, "HubDownload: engine not connected"},
		{Status{Connected: true}, 0, "HubDownload: nothing downloading"},
		{Status{Connected: true, Active: 2}, 3565158, "HubDownload: 2 downloading, 3.4 MB/s"},
		{Status{Connected: true, Active: 1, SpeedLimit: 2 << 20}, 2 << 20, "HubDownload: 1 downloading, 2.0 MB/s, limited to 2.0 MB/s"},
		{Status{Connected: true, SpeedLimit: 512 << 10}, 0, "HubDownload: nothing downloading, limited to 512 KB/s"},
	}
	for _, c := range cases {
		if got := tooltip(c.s, c.speed); got != c.want {
			t.Errorf("tooltip(%+v, %d) = %q, want %q", c.s, c.speed, got, c.want)
		}
	}
}

// Pause all pauses every unfinished batch and leaves finished ones alone; Resume all resumes
// what is paused.
func TestPauseAllResumeAll(t *testing.T) {
	d := newDownloads(t)
	l := d.app.link
	slowJob := d.slow.JobIDs[0]
	waitFor(t, func() bool { return d.state(t, slowJob) == store.StateDownloading })

	n, err := l.PauseAll()
	if err != nil || n != 1 {
		t.Fatalf("PauseAll = %d, %v; want the one unfinished batch", n, err)
	}
	waitFor(t, func() bool { return d.state(t, slowJob) == store.StatePaused })
	if s := d.state(t, d.done.JobIDs[0]); s != store.StateDone {
		t.Fatalf("the finished batch's job is %s", s)
	}
	if n, err := l.PauseAll(); err != nil || n != 1 { // pausing a paused batch is no error
		t.Fatalf("PauseAll again = %d, %v", n, err)
	}

	n, err = l.ResumeAll()
	if err != nil || n != 1 {
		t.Fatalf("ResumeAll = %d, %v", n, err)
	}
	waitFor(t, func() bool { s := d.state(t, slowJob); return s != store.StatePaused })
	if n, err := l.ResumeAll(); err != nil || n != 0 {
		t.Fatalf("ResumeAll with nothing paused = %d, %v", n, err)
	}
	if s := d.state(t, d.done.JobIDs[0]); s != store.StateDone {
		t.Fatalf("the finished batch's job is %s", s)
	}
}
