// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/logbook"
)

// `hubdl log` lists the engine's review log (spec v2 contract 14): one line per entry, in the order logged, with
// the kind, a mark for a kept token, and the name set for it; --json gives the entries as the API does.
func TestLogCommand(t *testing.T) {
	h := newHome(t)
	if code, out, errOut := h.hubdl("log"); code != 0 || !strings.Contains(out, "the review log is empty") {
		t.Fatalf("empty log: %d\n%s\n%s", code, out, errOut)
	}
	h.stopEngine() // the engine reads log.json when it starts

	saved := []logbook.Entry{
		{URL: "https://cdn.example/talk.mp4", Kind: "media", FileName: "talk.mp4", Folder: "talks"},
		{URL: "https://cdn.example/show/master.m3u8", Kind: "playlist", Tag: "HLS", HasAuthorization: true,
			Headers: map[string]string{"Authorization": "Bearer ON-DISK"}}, // dropped when the log is read
	}
	data, _ := json.Marshal(saved)
	if err := os.WriteFile(filepath.Join(h.dir, logbook.File), data, 0o600); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := h.hubdl("log")
	if code != 0 {
		t.Fatalf("hubdl log: %d\n%s", code, errOut)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 || !strings.Contains(lines[2], "2 entries in the review log") {
		t.Fatalf("want 2 lines and a count:\n%s", out)
	}
	first, second := strings.Fields(lines[0]), strings.Fields(lines[1])
	if first[0] != logbook.ID(saved[0].URL) || first[1] != "media" || !strings.HasSuffix(lines[0], "→ talks/talk.mp4") {
		t.Errorf("first line: %q", lines[0])
	}
	if second[0] != logbook.ID(saved[1].URL) || second[1] != "playlist" || second[2] != "HLS" || second[3] != "token" {
		t.Errorf("second line: %q", lines[1])
	}
	if strings.Contains(out, "ON-DISK") {
		t.Error("a token value was printed")
	}

	code, out, _ = h.hubdl("log", "--json")
	var got []logbook.Entry
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || len(got) != 2 || got[1].Tag != "HLS" || got[1].Headers != nil {
		t.Errorf("--json: %d %v\n%s", code, err, out)
	}
	if code, _, errOut := h.hubdl("log", "extra"); code != 2 || !strings.Contains(errOut, "usage: hubdl log") {
		t.Errorf("an argument: %d %s", code, errOut)
	}
}

// `hubdl log export` writes the review log as a list (spec v2 contract 14): without --with-credentials it holds
// no cookie and no token; with it, the tokens Chrome still has (here none: Chrome isn't connected, so the token
// entry is named for re-capture), and only to a file. Ids pick entries; an empty log or unknown ids say so.
func TestLogExportCommand(t *testing.T) {
	h := newHome(t)
	if code, _, errOut := h.hubdl("log", "export"); code != 1 || !strings.Contains(errOut, "the review log is empty: nothing to export") {
		t.Fatalf("empty log: %d %s", code, errOut)
	}
	h.stopEngine()
	saved := []logbook.Entry{
		{URL: "https://cdn.example/talk.mp4", Kind: "media", FileName: "talk.mp4", Folder: "talks"},
		{URL: "https://cdn.example/show/master.m3u8", Kind: "playlist", Tag: "HLS", HasAuthorization: true},
	}
	data, _ := json.Marshal(saved)
	if err := os.WriteFile(filepath.Join(h.dir, logbook.File), data, 0o600); err != nil {
		t.Fatal(err)
	}

	// To the screen: a list hubdl validate and hubdl add read.
	code, out, errOut := h.hubdl("log", "export")
	if code != 0 {
		t.Fatalf("export: %d %s", code, errOut)
	}
	l, problems := listformat.Parse([]byte(out))
	if l == nil || len(l.Items) != 2 || l.IncludesCredentials || l.Items[0].FileName != "talk.mp4" || l.Items[0].Folder != "talks" {
		t.Fatalf("list: %+v %v\n%s", l, problems, out)
	}
	if strings.Contains(out, "Authorization") || strings.Contains(out, "Cookie") {
		t.Fatalf("credentials in a plain export:\n%s", out)
	}
	// A plain export never asks Chrome for a token, so nothing is missing and nothing needs re-capture.
	if strings.Contains(errOut, "login token") {
		t.Fatalf("a plain export asked for tokens: %s", errOut)
	}
	if _, help, _ := h.hubdl("help"); !strings.Contains(help, "\n  log export ") {
		t.Fatalf("help doesn't list log export:\n%s", help)
	}

	// To a file, one entry by its id.
	file := filepath.Join(t.TempDir(), "one.json")
	code, _, errOut = h.hubdl("log", "export", "-o", file, logbook.ID(saved[0].URL))
	if code != 0 || !strings.Contains(errOut, "wrote 1 entry to "+file) {
		t.Fatalf("export -o: %d %s", code, errOut)
	}
	if one, _ := os.ReadFile(file); !strings.Contains(string(one), "talk.mp4") || strings.Contains(string(one), "master.m3u8") {
		t.Fatalf("one entry:\n%s", one)
	}

	// With credentials: to a file only.
	if code, _, errOut := h.hubdl("log", "export", "--with-credentials"); code != 2 || !strings.Contains(errOut, "goes to a file only: add -o FILE") {
		t.Fatalf("credentials to the screen: %d %s", code, errOut)
	}
	creds := filepath.Join(t.TempDir(), "creds.json")
	code, _, errOut = h.hubdl("log", "export", "--with-credentials", "-o", creds)
	if code != 0 || !strings.Contains(errOut, "wrote 2 entries to "+creds+", with credentials: keep it private") ||
		!strings.Contains(errOut, "1 without a login token: Chrome no longer has it") || !strings.Contains(errOut, logbook.ID(saved[1].URL)) {
		t.Fatalf("export --with-credentials: %d %s", code, errOut)
	}

	if code, _, errOut := h.hubdl("log", "export", "0123456789abcdef"); code != 1 || !strings.Contains(errOut, "nothing to export") {
		t.Fatalf("an unknown id: %d %s", code, errOut)
	}
}
