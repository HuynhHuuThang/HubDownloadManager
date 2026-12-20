// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// Status is `hubdl status [id]`: every batch, or one batch and its jobs, or one job.
func Status(e Env, args []string) int {
	fs := newFlags("status", e.Stderr)
	pos, err := parseArgs(fs, args)
	if err != nil {
		return 2
	}
	if len(pos) > 1 {
		return e.usage("status [batch-or-job-id]")
	}
	c := e.connect("status")
	if c == nil {
		return 1
	}
	if len(pos) == 0 {
		return e.batches(c)
	}
	sum, err := c.Batch(pos[0])
	if isNotFound(err) {
		return e.job(c, pos[0])
	}
	if err != nil {
		return e.fail("status", err)
	}
	fmt.Fprintf(e.Stdout, "batch %s %s\n%s\n%s\n\n", sum.ID, sum.Name, summaryText(sum), settingsText(sum.Settings))
	jobs, err := c.Jobs(sum.ID)
	if err != nil {
		return e.fail("status", err)
	}
	tw := tabwriter.NewWriter(e.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "JOB\tSTATE\tPROGRESS\tFILE\tERROR")
	for _, j := range jobs {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", j.ID, j.State, jobProgress(j), fileOf(j), cmp.Or(j.Error, j.Note))
	}
	tw.Flush()
	if lines := siteReminders(jobs, sum.ID); len(lines) > 0 {
		fmt.Fprintf(e.Stdout, "\n%s\n", strings.Join(lines, "\n"))
	}
	return 0
}

func (e Env) batches(c *client.Client) int {
	all, err := c.Batches()
	if err != nil {
		return e.fail("status", err)
	}
	if len(all) == 0 {
		fmt.Fprintln(e.Stdout, "no batches")
		return 0
	}
	tw := tabwriter.NewWriter(e.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "BATCH\tNAME\tDONE\tFAILED\tACTIVE\tPAUSED\tBYTES")
	for _, s := range all {
		fmt.Fprintf(tw, "%s\t%s\t%d/%d\t%d\t%d\t%d\t%s\n", s.ID, s.Name, s.Counts[store.StateDone], s.Jobs,
			s.Counts[store.StateFailed], active(s), s.Counts[store.StatePaused], progressOf(s.Received, s.Total))
	}
	tw.Flush()
	return 0
}

func (e Env) job(c *client.Client, id string) int {
	jobs, err := c.Jobs("")
	if err != nil {
		return e.fail("status", err)
	}
	for _, j := range jobs {
		if j.ID != id {
			continue
		}
		fmt.Fprintf(e.Stdout, "job %s (batch %s)\nstate:    %s\nprogress: %s\nfile:     %s\nurl host: %s\nattempts: %d, requests: %d, steals: %d\n",
			j.ID, j.BatchID, j.State, jobProgress(j), fileOf(j), hostOf(j.Item.URL), j.Attempts, j.Requests, j.Steals)
		if j.Error != "" {
			fmt.Fprintf(e.Stdout, "error:    %s\n", j.Error)
		}
		for _, line := range siteReminders([]store.JobRecord{j}, j.ID) {
			fmt.Fprintln(e.Stdout, line)
		}
		return 0
	}
	fmt.Fprintf(e.Stderr, "hubdl status: no batch or job %s\n", id)
	return 1
}

// RunAction is `hubdl pause|resume|cancel|retry <id>`, for a batch or a job.
func RunAction(e Env, action string, args []string) int {
	fs := newFlags(action, e.Stderr)
	pos, err := parseArgs(fs, args)
	if err != nil {
		return 2
	}
	if len(pos) != 1 {
		return e.usage(action + " <batch-or-job-id>")
	}
	c := e.connect(action)
	if c == nil {
		return 1
	}
	kind, err := c.Act(pos[0], action)
	if isNotFound(err) {
		fmt.Fprintf(e.Stderr, "hubdl %s: no batch or job %s\n", action, pos[0])
		return 1
	}
	if err != nil {
		return e.fail(action, err)
	}
	past := map[string]string{"pause": "paused", "resume": "resumed", "cancel": "canceled", "retry": "retrying"}[action]
	fmt.Fprintf(e.Stdout, "%s %s %s\n", past, kind, pos[0])
	return 0
}

// Report is `hubdl report <batch-id> [--csv] [-o FILE]`.
func Report(e Env, args []string) int {
	fs := newFlags("report", e.Stderr)
	asCSV := fs.Bool("csv", false, "CSV for a spreadsheet, instead of JSON")
	out := fs.String("o", "", "write to `FILE` instead of the screen")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return 2
	}
	if len(pos) != 1 {
		return e.usage("report <batch-id> [--csv] [-o FILE]")
	}
	c := e.connect("report")
	if c == nil {
		return 1
	}
	format := "json"
	if *asCSV {
		format = "csv"
	}
	data, err := c.Report(pos[0], format)
	if isNotFound(err) {
		fmt.Fprintf(e.Stderr, "hubdl report: no batch %s\n", pos[0])
		return 1
	}
	if err != nil {
		return e.fail("report", err)
	}
	if format == "json" {
		var pretty bytes.Buffer
		if json.Indent(&pretty, data, "", "  ") == nil {
			data = pretty.Bytes()
		}
	}
	if *out == "" {
		e.Stdout.Write(data)
		return 0
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		return e.fail("report", err)
	}
	fmt.Fprintf(e.Stderr, "wrote %s\n", *out)
	return 0
}
