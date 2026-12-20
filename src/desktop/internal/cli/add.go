// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// downloadFlags are the batch settings add and add-url take (contract 7).
type downloadFlags struct {
	parallel, connections, rpm int
	delay, folder, cookies     string
	resolve                    string
	posterClick                bool
	categoryFolders            string
	name                       string
	wait                       bool
	caCert                     string
	insecure                   bool
}

// flagFields maps each setting flag to its field in the settings JSON, so the engine's
// complaints can be shown with the flag the user typed.
var flagFields = map[string]string{
	"parallel": "maxActiveFiles", "connections": "connectionsPerFile", "delay": "delayMs",
	"rpm": "requestsPerMinute", "folder": "folder", "cookies": "cookies", "resolve": "resolve",
	"ca-cert": "caCert", "insecure": "insecureSkipVerify", "poster-click": "posterClick", "category-folders": "categoryFolders",
}

func (d *downloadFlags) register(fs *flag.FlagSet) {
	fs.IntVar(&d.parallel, "parallel", 0, "files downloading at the same time (`N`, 1–64)")
	fs.IntVar(&d.connections, "connections", 0, "connections per file (`N`, 1–16)")
	fs.StringVar(&d.delay, "delay", "", "random wait between requests to one host, in ms (`MIN-MAX` or N)")
	fs.IntVar(&d.rpm, "rpm", 0, "requests per minute per host (`N`; 0 = no limit)")
	fs.StringVar(&d.folder, "folder", "", "where the files go (`DIR`)")
	fs.StringVar(&d.categoryFolders, "category-folders", "", "sort the files into Video, Music, Documents… inside the folder: on or off")
	fs.StringVar(&d.cookies, "cookies", "", "where cookies come from: auto, browser or none")
	fs.StringVar(&d.resolve, "resolve", "", "links that aren't media files: off, or browser (find the media in a Chrome tab)")
	fs.BoolVar(&d.posterClick, "poster-click", false, "with --resolve browser: the tab may click a page-filling poster once, for players that load nothing until clicked")
	fs.StringVar(&d.name, "name", "", "a name for the batch")
	fs.BoolVar(&d.wait, "wait", false, "wait until the batch finishes; exit 0 only if every file is done")
	fs.StringVar(&d.caCert, "ca-cert", "", "also trust this CA certificate (`FILE`, PEM), for a self-signed test site")
	fs.BoolVar(&d.insecure, "insecure", false, "accept any TLS certificate; the batch is marked TLS NOT VERIFIED")
}

// settings returns the batch overrides for the flags that were given, and only those: the
// engine's defaults fill in the rest.
func (d *downloadFlags) settings(fs *flag.FlagSet) (json.RawMessage, error) {
	out := map[string]any{}
	var err error
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "parallel":
			out["maxActiveFiles"] = d.parallel
		case "connections":
			out["connectionsPerFile"] = d.connections
		case "rpm":
			out["requestsPerMinute"] = d.rpm
		case "cookies":
			out["cookies"] = d.cookies
		case "resolve":
			out["resolve"] = d.resolve
		case "poster-click":
			out["posterClick"] = d.posterClick
		case "category-folders":
			if d.categoryFolders != "on" && d.categoryFolders != "off" {
				err = errors.Join(err, fmt.Errorf("--category-folders %q: want on or off", d.categoryFolders))
			}
			out["categoryFolders"] = d.categoryFolders == "on"
		case "folder":
			// The engine runs in its own folder, so a relative path must be made absolute here.
			abs, e := filepath.Abs(d.folder)
			out["folder"], err = abs, errors.Join(err, e)
		case "ca-cert":
			abs, e := filepath.Abs(d.caCert)
			out["caCert"], err = abs, errors.Join(err, e)
		case "insecure":
			out["insecureSkipVerify"] = d.insecure
		case "delay":
			lo, hi, e := parseDelay(d.delay)
			out["delayMs"], err = map[string]int{"min": lo, "max": hi}, errors.Join(err, e)
		}
	})
	// The click only happens in a resolve tab: on its own the flag would quietly do nothing.
	if d.posterClick && d.resolve != "browser" {
		err = errors.Join(err, errors.New("--poster-click needs --resolve browser"))
	}
	if err != nil || len(out) == 0 {
		return nil, err
	}
	return json.Marshal(out)
}

// parseDelay reads "500-2000" or "500" (milliseconds).
func parseDelay(s string) (lo, hi int, err error) {
	a, b, isRange := strings.Cut(s, "-")
	lo, err = strconv.Atoi(strings.TrimSpace(a))
	hi = lo
	if err == nil && isRange {
		hi, err = strconv.Atoi(strings.TrimSpace(b))
	}
	if err != nil {
		return 0, 0, fmt.Errorf("--delay %q: want MIN-MAX or N, in milliseconds", s)
	}
	return lo, hi, nil
}

// Add is `hubdl add <list.json> [flags]`.
func Add(e Env, args []string) int {
	fs := newFlags("add", e.Stderr)
	var d downloadFlags
	d.register(fs)
	pos, err := parseArgs(fs, args)
	if err != nil {
		return 2
	}
	if len(pos) != 1 {
		return e.usage("add <list.json> [--parallel N] [--connections N] [--delay MIN-MAX] [--rpm N] [--folder DIR] [--category-folders on|off] [--cookies auto|browser|none] [--resolve off|browser] [--poster-click] [--name NAME] [--wait] [--ca-cert FILE] [--insecure]")
	}
	data, err := os.ReadFile(pos[0])
	if err != nil {
		return e.fail("add", err)
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	// Check the list here first, as `hubdl validate` does: a broken file shouldn't start the engine.
	if list, problems := listformat.Parse(data); list == nil {
		for _, p := range problems {
			fmt.Fprintln(e.Stderr, p)
		}
		fmt.Fprintf(e.Stderr, "hubdl add: %s is not a valid list\n", pos[0])
		return 1
	}
	return e.submit("add", fs, &d, data)
}

// AddURL is `hubdl add-url <url>... [flags]`: a list made from the arguments.
func AddURL(e Env, args []string) int {
	fs := newFlags("add-url", e.Stderr)
	var d downloadFlags
	d.register(fs)
	urls, err := parseArgs(fs, args)
	if err != nil {
		return 2
	}
	if len(urls) == 0 {
		return e.usage("add-url <url>... [same flags as add]")
	}
	items := make([]map[string]string, len(urls))
	for i, u := range urls {
		items[i] = map[string]string{"url": u}
	}
	data, _ := json.Marshal(map[string]any{"format": listformat.Format, "version": listformat.Version, "items": items})
	return e.submit("add-url", fs, &d, data)
}

// submit sends the list with the flags' settings, and waits if asked.
func (e Env) submit(cmd string, fs *flag.FlagSet, d *downloadFlags, list []byte) int {
	settings, err := d.settings(fs)
	if err != nil {
		fmt.Fprintf(e.Stderr, "hubdl %s: %v\n", cmd, err)
		return 2
	}
	c := e.connect(cmd)
	if c == nil {
		return 1
	}
	added, err := c.AddBatch(client.AddRequest{List: list, Settings: settings, Name: d.name})
	var ae *client.APIError
	if errors.As(err, &ae) && (ae.Code == "invalid_list" || ae.Code == "invalid_settings") {
		return e.rejected(cmd, ae)
	}
	if err != nil {
		return e.fail(cmd, err)
	}
	for _, w := range added.Warnings {
		fmt.Fprintln(e.Stderr, w)
	}
	if d.insecure {
		fmt.Fprintln(e.Stderr, "hubdl: warning: TLS NOT VERIFIED: this batch accepts any certificate, so its downloads can be intercepted")
	}
	jobs := "jobs"
	if len(added.JobIDs) == 1 {
		jobs = "job"
	}
	fmt.Fprintf(e.Stdout, "batch %s: %d %s queued\n", added.BatchID, len(added.JobIDs), jobs)
	if !d.wait {
		return 0
	}
	return e.waitFor(c, added.BatchID)
}

// rejected prints every problem the engine found. Settings problems name the flag; when they are
// the only problems, the command line was wrong (exit 2).
func (e Env) rejected(cmd string, ae *client.APIError) int {
	listErrors := false
	for _, p := range ae.Problems() {
		if name, ok := strings.CutPrefix(p.Field, "settings."); ok {
			field, _, _ := strings.Cut(name, ".")
			for flagName, f := range flagFields {
				if f == field {
					name = "--" + flagName
				}
			}
			fmt.Fprintf(e.Stderr, "%-7s %s: %s\n", p.Severity, name, p.Message)
			continue
		}
		listErrors = listErrors || p.Severity == listformat.Error
		fmt.Fprintln(e.Stderr, p)
	}
	fmt.Fprintf(e.Stderr, "hubdl %s: the engine refused the batch: %s\n", cmd, ae.Message)
	if listErrors {
		return 1
	}
	return 2
}

// active counts a summary's jobs that are still on their way, resolving ones included (they may
// be waiting for the user in the browser: --wait keeps waiting for them).
func active(sum scheduler.Summary) int {
	n := 0
	for _, st := range []store.JobState{store.StateQueued, store.StateWaiting, store.StateProbing, store.StateDownloading, store.StateVerifying, store.StateResolving, store.StateJoining} {
		n += sum.Counts[st]
	}
	return n
}

// waitFor is --wait: a live summary until the batch finishes, then the failures. It exits 0 only
// if every job is done. Paused jobs never finish by themselves, so once nothing but paused jobs
// is left, it stops waiting. Ctrl+C stops waiting; the batch carries on in the engine.
func (e Env) waitFor(c *client.Client, id string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	live := newLiveLine(e.Stdout, time.Now())
	var sum scheduler.Summary
	for {
		var err error
		if sum, err = c.Batch(id); err != nil {
			live.end()
			return e.fail("add", err)
		}
		live.show(sum, time.Now())
		if sum.Finished {
			break
		}
		if active(sum) == 0 && sum.Counts[store.StatePaused] > 0 {
			live.end()
			fmt.Fprintf(e.Stderr, "hubdl: %d jobs are paused; stopped waiting (hubdl resume %s)\n", sum.Counts[store.StatePaused], id)
			return 1
		}
		select {
		case <-ctx.Done():
			live.end()
			fmt.Fprintf(e.Stderr, "hubdl: stopped waiting; the batch carries on in the engine (hubdl status %s)\n", id)
			return 1
		case <-time.After(e.Poll):
		}
	}
	live.end()
	fmt.Fprintln(e.Stdout, live.final(sum, time.Now()))
	if sum.Counts[store.StateDone] == sum.Jobs {
		return 0
	}
	if jobs, err := c.Jobs(id); err == nil {
		for _, j := range jobs {
			if j.State == store.StateFailed || j.State == store.StateCanceled {
				fmt.Fprintf(e.Stdout, "  %-8s %s  %s  %s\n", j.State, j.ID, fileOf(j), j.Error)
			}
		}
		for _, line := range siteReminders(jobs, id) {
			fmt.Fprintln(e.Stdout, line)
		}
	}
	fmt.Fprintf(e.Stdout, "Details: hubdl report %s\n", id)
	return 1
}
