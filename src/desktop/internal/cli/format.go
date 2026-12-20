// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"cmp"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// byteSize shows n as "512 B", "1.5 KiB", "12.0 MiB", "3.40 GiB".
func byteSize(n int64) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	case n < 1<<30:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	default:
		return fmt.Sprintf("%.2f GiB", float64(n)/(1<<30))
	}
}

// progressOf shows "1.5 MiB of 4.0 MiB", or just the bytes while the size is unknown.
func progressOf(received, size int64) string {
	if size <= 0 {
		return byteSize(received)
	}
	return byteSize(received) + " of " + byteSize(size)
}

// jobProgress is a job's PROGRESS: its bytes, and for a stream job its pieces first (spec v2 contract 14):
// "412 of 980 pieces, 38.2 MiB". A stream's size is only known once it is joined.
func jobProgress(j store.JobRecord) string {
	if j.Pieces == nil || j.Pieces.Total <= 0 {
		return progressOf(j.Received, j.Size)
	}
	return fmt.Sprintf("%d of %d pieces, %s", j.Pieces.Done, j.Pieces.Total, progressOf(j.Received, j.Size))
}

// summaryText is a batch in one line: "498/500 done, 2 failed"; stream jobs being joined by ffmpeg
// are named apart from the rest still to go: "18/20 done, 1 to go, 1 joining".
func summaryText(s scheduler.Summary) string {
	parts := []string{fmt.Sprintf("%d/%d done", s.Counts[store.StateDone], s.Jobs)}
	for _, st := range []store.JobState{store.StateFailed, store.StateCanceled, store.StatePaused} {
		if n := s.Counts[st]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, st))
		}
	}
	joining := s.Counts[store.StateJoining]
	if n := active(s) - joining; n > 0 {
		parts = append(parts, fmt.Sprintf("%d to go", n))
	}
	if joining > 0 {
		parts = append(parts, fmt.Sprintf("%d joining", joining))
	}
	if s.NeedsYou > 0 {
		parts = append(parts, fmt.Sprintf("%d needs you", s.NeedsYou))
	}
	if s.TLS == scheduler.TLSNotVerified {
		parts = append(parts, "TLS NOT VERIFIED")
	}
	return strings.Join(parts, ", ")
}

// fileOf names a job's file: the chosen path, else the list's name for it, else the URL's last part.
func fileOf(j store.JobRecord) string {
	switch {
	case j.Path != "":
		return filepath.Base(j.Path)
	case j.Item.FileName != "":
		return j.Item.FileName
	}
	if u, err := url.Parse(j.Item.URL); err == nil && path.Base(u.Path) != "/" && path.Base(u.Path) != "." {
		return path.Base(u.Path)
	}
	return "?"
}

// hostOf shows a URL's host only: signed URLs carry secrets in the query.
func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return "?"
}

// liveLine is --wait's progress display. On a console it redraws one line in place; into a file
// or a pipe it writes a line when something changed, at most every 2 s, so logs stay short.
type liveLine struct {
	w        io.Writer
	console  bool
	start    time.Time
	shown    string
	shownAt  time.Time
	width    int
	lastAt   time.Time
	lastSeen int64
	speed    float64 // current: smoothed over the last polls
	base     int64   // bytes already on disk at the first poll (a resumed batch)
	baseSet  bool
}

func newLiveLine(w io.Writer, now time.Time) *liveLine {
	return &liveLine{w: w, console: isConsole(w), start: now}
}

// isConsole: w is a terminal. Windows reports a console as a character device.
func isConsole(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func (l *liveLine) show(s scheduler.Summary, now time.Time) {
	if !l.baseSet {
		l.base, l.baseSet = s.Received, true
	}
	if !l.lastAt.IsZero() {
		if dt := now.Sub(l.lastAt).Seconds(); dt > 0 && s.Received >= l.lastSeen {
			l.speed += 0.5 * (float64(s.Received-l.lastSeen)/dt - l.speed)
		}
	}
	l.lastAt, l.lastSeen = now, s.Received
	line := l.text(s, now)
	if l.console {
		// No ANSI codes, which an old console shows as garbage: pad over the previous line instead.
		fmt.Fprintf(l.w, "\r%-*s", l.width, line)
		l.width = max(l.width, len(line))
		return
	}
	counts := summaryText(s)
	if counts != l.shown && now.Sub(l.shownAt) >= 2*time.Second || l.shownAt.IsZero() {
		fmt.Fprintln(l.w, line)
		l.shown, l.shownAt = counts, now
	}
}

// text is the live line. Once the batch is finished it shows the average speed: the current one
// falls towards zero with every poll after the last byte.
func (l *liveLine) text(s scheduler.Summary, now time.Time) string {
	elapsed := now.Sub(l.start).Truncate(time.Second)
	speed := l.speed
	if s.Finished {
		speed = l.average(s, now)
	}
	return fmt.Sprintf("%s · %s · %s/s · %v", summaryText(s), progressOf(s.Received, s.Total), byteSize(int64(speed)), elapsed)
}

// average is the speed of this wait: the bytes that came down since it began, over its time.
func (l *liveLine) average(s scheduler.Summary, now time.Time) float64 {
	if secs := now.Sub(l.start).Seconds(); secs > 0 {
		return float64(s.Received-l.base) / secs
	}
	return 0
}

// final is --wait's last line: "2/2 done · 107.0 MiB in 13s (8.2 MiB/s average)".
func (l *liveLine) final(s scheduler.Summary, now time.Time) string {
	return fmt.Sprintf("%s · %s in %s (%s/s average)", summaryText(s), byteSize(s.Received-l.base),
		shortDuration(now.Sub(l.start)), byteSize(int64(l.average(s, now))))
}

// shortDuration is "0.7s" or "2.5s" under 10 s, then whole seconds ("13s", "2m5s").
func shortDuration(d time.Duration) string {
	if d < 10*time.Second {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return d.Round(time.Second).String()
}

// end finishes the live line, so what follows starts on a new one.
func (l *liveLine) end() {
	if l.console && l.width > 0 {
		fmt.Fprintln(l.w)
	}
}

// settingsText is one line with a batch's settings, as `status <batch>` shows them (T22).
func settingsText(s store.BatchSettings) string {
	delay := "no delay"
	if s.DelayMs.Max > 0 {
		delay = fmt.Sprintf("delay %d-%d ms", s.DelayMs.Min, s.DelayMs.Max)
	}
	rpm := "no request limit"
	if s.RequestsPerMinute > 0 {
		rpm = fmt.Sprintf("%d requests/min per host", s.RequestsPerMinute)
	}
	resolve := "resolve " + cmp.Or(s.Resolve, "off")
	if s.Resolve == "browser" && s.PosterClick {
		resolve += " with poster click"
	}
	sorted := ""
	if s.CategoryFolders {
		sorted = " (by category)"
	}
	return fmt.Sprintf("settings: %d at a time, %d connections each, %s, %s, %d retries, cookies %s, %s, folder %s%s",
		s.MaxActiveFiles, s.ConnectionsPerFile, delay, rpm, s.Retries, s.Cookies, resolve, s.Folder, sorted)
}

// siteReminders says what to do about downloads that failed for want of a site's cookies (T41): one line per
// page to open in Chrome, each with the retry (retryID: the batch or the job). None when no job needs it.
func siteReminders(jobs []store.JobRecord, retryID string) []string {
	var lines []string
	seen := map[string]bool{}
	for _, j := range jobs {
		if j.State != store.StateFailed || j.OpenSite == "" || seen[j.OpenSite] {
			continue
		}
		seen[j.OpenSite] = true
		lines = append(lines, fmt.Sprintf("needs the site's cookies: open %s in Chrome (sign in if it asks), then: hubdl retry %s",
			j.OpenSite, retryID))
	}
	return lines
}
