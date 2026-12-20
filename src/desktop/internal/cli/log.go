// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
)

// Log is `hubdl log [--json]` (spec v2 contract 14): the review log that log mode fills, in the order it was
// logged. One line per entry: its id, its kind (a playlist's HLS or DASH), "token" when it was captured with an
// Authorization header (the value stays in Chrome), the URL, and the file name and folder set for it. --json
// prints the entries as the API gives them.
func Log(e Env, args []string) int {
	if len(args) > 0 && args[0] == "export" {
		return LogExport(e, args[1:])
	}
	fs := newFlags("log", e.Stderr)
	asJSON := fs.Bool("json", false, "print the entries as JSON")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return 2
	}
	if len(pos) > 0 {
		return e.usage("log [--json]  or  hubdl log export [--with-credentials] [-o FILE] [id...]")
	}
	c := e.connect("log")
	if c == nil {
		return 1
	}
	entries, err := c.Log()
	if err != nil {
		return e.fail("log", err)
	}
	if *asJSON {
		data, err := json.MarshalIndent(entries, "", "  ")
		if err != nil {
			return e.fail("log", err)
		}
		fmt.Fprintln(e.Stdout, string(data))
		return 0
	}
	if len(entries) == 0 {
		fmt.Fprintln(e.Stdout, "the review log is empty")
		return 0
	}
	w := tabwriter.NewWriter(e.Stdout, 0, 0, 2, ' ', 0)
	for _, en := range entries {
		kind := en.Kind
		if en.Tag != "" {
			kind += " " + en.Tag
		}
		token := ""
		if en.HasAuthorization {
			token = "token"
		}
		var saveAs []string
		if en.Folder != "" {
			saveAs = append(saveAs, en.Folder)
		}
		if en.FileName != "" {
			saveAs = append(saveAs, en.FileName)
		}
		line := en.ID + "\t" + kind + "\t" + token + "\t" + en.URL
		if len(saveAs) > 0 {
			line += "  → " + strings.Join(saveAs, "/")
		}
		fmt.Fprintln(w, line)
	}
	w.Flush()
	n := "entries"
	if len(entries) == 1 {
		n = "entry"
	}
	fmt.Fprintf(e.Stdout, "%d %s in the review log\n", len(entries), n)
	return 0
}

// LogExport is `hubdl log export [--with-credentials] [-o FILE] [id...]` (spec v2 contract 14): the review log, or
// the entries named, as a HubDownload list (hubdl add and the app's Import read it). Without --with-credentials it
// holds no cookie and no token. With it, each entry's login token and the cookies Chrome would send now come along
// (Chrome must be open); that list only goes to a file (owner-only permissions where the system has them; on
// Windows the folder decides, so keep it in your own folders). Entries whose token Chrome no longer has go
// without it, and are named.
func LogExport(e Env, args []string) int {
	fs := newFlags("log export", e.Stderr)
	withCreds := fs.Bool("with-credentials", false, "include login tokens and Chrome's cookies (keep the file private)")
	out := fs.String("o", "", "write to `FILE` instead of the screen")
	ids, err := parseArgs(fs, args)
	if err != nil {
		return 2
	}
	if *withCreds && *out == "" {
		fmt.Fprintln(e.Stderr, "hubdl log export: a list with credentials goes to a file only: add -o FILE")
		return 2
	}
	c := e.connect("log export")
	if c == nil {
		return 1
	}
	if len(ids) == 0 {
		entries, err := c.Log()
		if err != nil {
			return e.fail("log export", err)
		}
		for _, en := range entries {
			ids = append(ids, en.ID)
		}
		if len(ids) == 0 {
			fmt.Fprintln(e.Stderr, "hubdl log export: the review log is empty: nothing to export")
			return 1
		}
	}
	reply, err := c.ExportLog(ids, *withCreds)
	if err != nil {
		return e.fail("log export", err)
	}
	if *out == "" {
		fmt.Fprint(e.Stdout, reply.Text)
	} else {
		perm := os.FileMode(0o644)
		if *withCreds {
			perm = 0o600
		}
		if err := writeNew(*out, []byte(reply.Text), perm); err != nil {
			return e.fail("log export", err)
		}
		n := "entries"
		if reply.Count == 1 {
			n = "entry"
		}
		with := ""
		if *withCreds {
			with = ", with credentials: keep it private"
		}
		fmt.Fprintf(e.Stderr, "wrote %d %s to %s%s\n", reply.Count, n, *out, with)
	}
	if len(reply.Recapture) > 0 {
		fmt.Fprintf(e.Stderr, "%d without a login token: Chrome no longer has it (open the page in Chrome again): %s\n",
			len(reply.Recapture), strings.Join(reply.Recapture, " "))
	}
	return 0
}

// writeNew writes data to path with perm, also when the file was there with looser permissions: it is replaced.
func writeNew(path string, data []byte, perm os.FileMode) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(path, data, perm)
}
