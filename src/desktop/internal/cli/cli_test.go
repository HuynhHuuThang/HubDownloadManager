// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

func TestFlagsMayFollowArguments(t *testing.T) {
	fs := newFlags("add", &bytes.Buffer{})
	var d downloadFlags
	d.register(fs)
	pos, err := parseArgs(fs, []string{"list.json", "--wait", "--parallel", "5", "more.json", "--name", "x"})
	if err != nil || !slices.Equal(pos, []string{"list.json", "more.json"}) || !d.wait || d.parallel != 5 || d.name != "x" {
		t.Fatalf("pos %v, flags %+v, %v", pos, d, err)
	}
}

func TestParseDelay(t *testing.T) {
	for in, want := range map[string][2]int{"500-2000": {500, 2000}, "300": {300, 300}, " 0 - 10 ": {0, 10}} {
		lo, hi, err := parseDelay(in)
		if err != nil || [2]int{lo, hi} != want {
			t.Errorf("%q: %d-%d, %v", in, lo, hi, err)
		}
	}
	for _, in := range []string{"", "abc", "1-", "-5", "1-2-3"} {
		if _, _, err := parseDelay(in); err == nil {
			t.Errorf("%q parsed", in)
		}
	}
}

// Only the flags given become overrides; the engine's defaults fill in the rest. A relative
// folder is made absolute here, since the engine runs in another folder.
func TestSettingsHoldOnlyTheFlagsGiven(t *testing.T) {
	fs := newFlags("add", &bytes.Buffer{})
	var d downloadFlags
	d.register(fs)
	if _, err := parseArgs(fs, []string{"--rpm", "0", "--delay", "500-2000", "--folder", "dl", "--wait"}); err != nil {
		t.Fatal(err)
	}
	raw, err := d.settings(fs)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	json.Unmarshal(raw, &got)
	abs, _ := filepath.Abs("dl")
	if len(got) != 3 || got["requestsPerMinute"] != 0.0 || got["folder"] != abs ||
		got["delayMs"].(map[string]any)["min"] != 500.0 || got["delayMs"].(map[string]any)["max"] != 2000.0 {
		t.Fatalf("settings = %s", raw)
	}

	fs = newFlags("add", &bytes.Buffer{})
	d = downloadFlags{}
	d.register(fs)
	fs.Parse([]string{"--wait"})
	if raw, err := d.settings(fs); raw != nil || err != nil {
		t.Fatalf("no setting flags gave %s, %v", raw, err)
	}
}

// The engine's settings complaints are shown with the flag names.
func TestRejectedNamesTheFlag(t *testing.T) {
	var stderr bytes.Buffer
	e := Env{Stderr: &stderr}
	ae := &client.APIError{Code: "invalid_settings", Message: "2 errors in the settings", Details: []json.RawMessage{
		json.RawMessage(`{"item":-1,"field":"settings.maxActiveFiles","severity":"error","message":"must be 1 to 64, got 100"}`),
		json.RawMessage(`{"item":-1,"field":"settings.delayMs.max","severity":"error","message":"must be 0 to 600000, got -1"}`),
	}}
	if code := e.rejected("add", ae); code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	for _, want := range []string{"error   --parallel: must be 1 to 64, got 100", "error   --delay: must be 0 to 600000"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr.String())
		}
	}
	ae.Details = append(ae.Details, json.RawMessage(`{"item":0,"field":"url","severity":"error","message":"is required"}`))
	if code := e.rejected("add", ae); code != 1 {
		t.Fatalf("a bad list: exit %d, want 1", code)
	}
}

// When the engine can't be reached, the message says why and what to do.
func TestConnectFailureSaysWhatToDo(t *testing.T) {
	var stderr bytes.Buffer
	dir := t.TempDir()
	e := Env{Dir: dir, Start: func() error { return errors.New("boom") }, Wait: 100 * time.Millisecond, Stdout: &bytes.Buffer{}, Stderr: &stderr}
	if code := Status(e, nil); code != 1 {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{"can't reach the engine", "boom", "hubdl serve", filepath.Join(dir, client.LogFile)} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr.String())
		}
	}
}

func TestSummaryText(t *testing.T) {
	s := scheduler.Summary{Jobs: 10, Counts: map[store.JobState]int{store.StateDone: 6, store.StateFailed: 1, store.StateDownloading: 2, store.StateQueued: 1}}
	if got := summaryText(s); got != "6/10 done, 1 failed, 3 to go" {
		t.Fatalf("got %q", got)
	}
	// A stream job that ffmpeg is joining is named apart from the rest (spec v2 contract 14).
	s.Counts[store.StateJoining] = 1
	s.Counts[store.StateQueued] = 0
	if got := summaryText(s); got != "6/10 done, 1 failed, 2 to go, 1 joining" {
		t.Fatalf("with joining: got %q", got)
	}
	s.Counts[store.StateDownloading] = 0
	if got := summaryText(s); got != "6/10 done, 1 failed, 1 joining" {
		t.Fatalf("only joining: got %q", got)
	}
	for n, want := range map[int64]string{512: "512 B", 1536: "1.5 KiB", 12 << 20: "12.0 MiB", 3 << 30: "3.00 GiB"} {
		if got := byteSize(n); got != want {
			t.Errorf("byteSize(%d) = %q, want %q", n, got, want)
		}
	}
}

// Into a pipe or a file, --wait writes a line when the counts change, at most every 2 s.
func TestLiveLineIsShortInLogs(t *testing.T) {
	var out bytes.Buffer
	t0 := time.Now()
	l := newLiveLine(&out, t0)
	s := scheduler.Summary{Jobs: 100, Counts: map[store.JobState]int{store.StateQueued: 100}}
	for i := range 100 {
		s.Counts = map[store.JobState]int{store.StateDone: i, store.StateQueued: 100 - i}
		l.show(s, t0.Add(time.Duration(i)*100*time.Millisecond)) // 10 s in all
	}
	if lines := strings.Count(out.String(), "\n"); lines < 4 || lines > 6 {
		t.Fatalf("%d lines in 10 s:\n%s", lines, out.String())
	}
	if strings.Contains(out.String(), "\r") {
		t.Fatal("carriage returns in a log")
	}
}

// Once the batch is finished, --wait shows the average speed of this wait, not the "current"
// speed, which falls towards zero after the last byte (Checkpoint 2 showed 340 KiB/s for a batch
// that averaged 8 MiB/s). The final line says how much came down and how long it took.
func TestFinishedBatchShowsTheAverage(t *testing.T) {
	for _, tc := range []struct {
		name        string
		before      int64 // bytes already on disk when the wait began (a resumed batch)
		live, final string
	}{
		{"fresh", 0, "40.0 MiB/s", "2/2 done · 100.0 MiB in 2.5s (40.0 MiB/s average)"},
		{"resumed", 30 << 20, "28.0 MiB/s", "2/2 done · 70.0 MiB in 2.5s (28.0 MiB/s average)"},
	} {
		t0 := time.Now()
		l := newLiveLine(&bytes.Buffer{}, t0)
		sum := func(received int64, finished bool) scheduler.Summary {
			c := map[store.JobState]int{store.StateDownloading: 2}
			if finished {
				c = map[store.JobState]int{store.StateDone: 2}
			}
			return scheduler.Summary{Jobs: 2, Counts: c, Received: received, Total: 100 << 20, Finished: finished}
		}
		l.show(sum(tc.before, false), t0)
		l.show(sum(60<<20, false), t0.Add(time.Second))
		l.show(sum(100<<20, false), t0.Add(2*time.Second))
		done := sum(100<<20, true)
		for i := range 5 { // polls that see no new bytes, as after the last byte
			l.show(done, t0.Add(2500*time.Millisecond+time.Duration(i)*time.Millisecond))
		}
		end := t0.Add(2500 * time.Millisecond)
		if got := l.text(done, end); !strings.Contains(got, tc.live) {
			t.Errorf("%s: live line %q, want %s", tc.name, got, tc.live)
		}
		if got := l.final(done, end); got != tc.final {
			t.Errorf("%s: final line %q, want %q", tc.name, got, tc.final)
		}
	}
}

// T18b: --resolve goes into the batch settings, and a resolving job is still on its way; the ones
// waiting for the user are counted as "needs you", so --wait keeps waiting for them.
func TestResolveFlagAndNeedsYou(t *testing.T) {
	fs := newFlags("add", &bytes.Buffer{})
	var d downloadFlags
	d.register(fs)
	if _, err := parseArgs(fs, []string{"--resolve", "browser"}); err != nil {
		t.Fatal(err)
	}
	if raw, err := d.settings(fs); err != nil || string(raw) != `{"resolve":"browser"}` {
		t.Fatalf("settings = %s, %v", raw, err)
	}
	if flagFields["resolve"] != "resolve" {
		t.Fatal("the engine's complaints about resolve wouldn't name --resolve")
	}

	// T18d: --poster-click goes with --resolve browser, and alone it says so instead of doing nothing.
	for args, want := range map[string]string{
		"--resolve browser --poster-click": `{"posterClick":true,"resolve":"browser"}`,
		"--category-folders off":           `{"categoryFolders":false}`,
		"--category-folders on":            `{"categoryFolders":true}`,
		"--poster-click":                   "needs --resolve browser",
		"--resolve off --poster-click":     "needs --resolve browser",
	} {
		fs := newFlags("add", &bytes.Buffer{})
		var d downloadFlags
		d.register(fs)
		if _, err := parseArgs(fs, strings.Fields(args)); err != nil {
			t.Fatal(err)
		}
		raw, err := d.settings(fs)
		if got := cmp.Or(string(raw), fmt.Sprint(err)); !strings.Contains(got, want) {
			t.Fatalf("%s: %s, want %s", args, got, want)
		}
	}
	if flagFields["poster-click"] != "posterClick" {
		t.Fatal("the engine's complaints about posterClick wouldn't name --poster-click")
	}

	s := scheduler.Summary{Jobs: 3, NeedsYou: 1, Counts: map[store.JobState]int{store.StateDone: 1, store.StateResolving: 2}}
	if got := summaryText(s); got != "1/3 done, 2 to go, 1 needs you" {
		t.Fatalf("got %q", got)
	}
	if active(s) != 2 {
		t.Fatalf("active = %d", active(s))
	}
}

// T22: status shows a batch's settings on one line.
func TestSettingsText(t *testing.T) {
	s := store.BatchSettings{Settings: store.Defaults()}
	s.Folder = `D:\dl`
	if got := settingsText(s); got != `settings: 3 at a time, 4 connections each, no delay, no request limit, 3 retries, cookies auto, resolve off, folder D:\dl (by category)` {
		t.Fatalf("defaults: %s", got)
	}
	s.DelayMs, s.RequestsPerMinute, s.Resolve, s.PosterClick = store.DelayRange{Min: 100, Max: 900}, 120, "browser", true
	if got := settingsText(s); !strings.Contains(got, "delay 100-900 ms, 120 requests/min per host") || !strings.Contains(got, "resolve browser with poster click") {
		t.Fatalf("custom: %s", got)
	}
	s.Resolve, s.CategoryFolders = "", false
	if got := settingsText(s); strings.Contains(got, "by category") || !strings.Contains(got, "resolve off,") {
		t.Fatalf("an old batch: %s", got)
	}
}

func TestParseRate(t *testing.T) {
	for in, want := range map[string]int64{"2": 2 << 20, "0.5": 512 << 10, " OFF ": 0, "none": 0, "0": 0, "1.5MiB/s": 3 << 19} {
		if got, err := parseRate(in); err != nil || got != want {
			t.Errorf("parseRate(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "fast", "-1", "NaN", "Inf"} {
		if got, err := parseRate(in); err == nil {
			t.Errorf("parseRate(%q) = %d", in, got)
		}
	}
}

// T41: one reminder per site to open in Chrome, for failed jobs only, each with the retry.
func TestSiteReminders(t *testing.T) {
	jobs := []store.JobRecord{
		{State: store.StateFailed, OpenSite: "http://a.example/watch"},
		{State: store.StateFailed, OpenSite: "http://a.example/watch"}, // the same site: said once
		{State: store.StateFailed, Error: "server answered 404 Not Found"},
		{State: store.StateCanceled, OpenSite: "http://c.example/"}, // canceled: nothing to retry for it
		{State: store.StateFailed, OpenSite: "https://b.example/"},
	}
	want := []string{
		"needs the site's cookies: open http://a.example/watch in Chrome (sign in if it asks), then: hubdl retry B1",
		"needs the site's cookies: open https://b.example/ in Chrome (sign in if it asks), then: hubdl retry B1",
	}
	if got := siteReminders(jobs, "B1"); !slices.Equal(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if got := siteReminders(jobs[2:4], "B1"); len(got) != 0 {
		t.Fatalf("none needed, got %q", got)
	}
}

// A stream job's PROGRESS gives its pieces first; a file job's, its bytes (spec v2 contract 14).
func TestJobProgress(t *testing.T) {
	file := store.JobRecord{Received: 1536, Size: 4 << 20}
	if got := jobProgress(file); got != "1.5 KiB of 4.0 MiB" {
		t.Errorf("file job: %q", got)
	}
	stream := store.JobRecord{Received: 38 << 20, Pieces: &store.Pieces{Done: 412, Total: 980}}
	if got := jobProgress(stream); got != "412 of 980 pieces, 38.0 MiB" {
		t.Errorf("stream job: %q", got)
	}
	joined := store.JobRecord{Received: 50 << 20, Size: 50 << 20, Pieces: &store.Pieces{Done: 980, Total: 980}}
	if got := jobProgress(joined); got != "980 of 980 pieces, 50.0 MiB of 50.0 MiB" {
		t.Errorf("joined stream: %q", got)
	}
	unknown := store.JobRecord{Received: 100, Pieces: &store.Pieces{}} // the playlist isn't read yet
	if got := jobProgress(unknown); got != "100 B" {
		t.Errorf("pieces not known yet: %q", got)
	}
}
