// SPDX-License-Identifier: GPL-3.0-or-later

package logbook

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
)

func entry(url string) Entry {
	return Entry{URL: url, Kind: "media", Headers: map[string]string{"Referer": "https://site.example/watch"}}
}

func open(t *testing.T, dir string) *Book {
	t.Helper()
	b, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func add(t *testing.T, b *Book, tokens map[string]string, es ...Entry) Change {
	t.Helper()
	checked, problems := Check(es)
	if listformat.HasErrors(problems) { // a repeated URL is only a warning
		t.Fatalf("problems: %v", problems)
	}
	c, err := b.Add(checked, tokens)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// One entry per exact URL, with a stable id; the first capture stays, and a later one that brings
// a token marks the entry. The log survives a restart.
func TestOneEntryPerURL(t *testing.T) {
	dir := t.TempDir()
	b := open(t, dir)
	var heard []Change
	b.OnChange(func(c Change) { heard = append(heard, c) })
	c := add(t, b, nil, entry("https://cdn.example/a.mp4"), entry("https://cdn.example/b.mp4"), entry("https://cdn.example/a.mp4"))
	if len(c.Added) != 2 || c.Added[0].ID != ID("https://cdn.example/a.mp4") || len(c.Added[0].ID) != 16 {
		t.Fatalf("added %+v", c.Added)
	}
	first := b.Entries()[0]
	again := entry("https://cdn.example/a.mp4")
	again.Title = "a later capture"
	if c := add(t, b, nil, again); len(c.Added)+len(c.Changed) != 0 {
		t.Fatalf("a second capture changed the log: %+v", c)
	}
	c = add(t, b, map[string]string{"https://cdn.example/a.mp4": "Bearer SECRET-TOKEN"}, again)
	if len(c.Changed) != 1 || !c.Changed[0].HasAuthorization || c.Changed[0].Title != first.Title {
		t.Fatalf("with a token: %+v", c)
	}
	if b.Token(first.ID) != "Bearer SECRET-TOKEN" {
		t.Fatal("the token isn't kept in memory")
	}
	if len(heard) != 2 {
		t.Errorf("heard %d changes, want 2 (the no-op one says nothing)", len(heard))
	}

	again2 := open(t, dir) // a restart
	if got := again2.Entries(); len(got) != 2 || !got[0].HasAuthorization || got[1].URL != "https://cdn.example/b.mp4" {
		t.Fatalf("after a restart: %+v", got)
	}
	if again2.Token(first.ID) != "" {
		t.Fatal("a token survived a restart: it was on disk")
	}
	data, _ := os.ReadFile(filepath.Join(dir, File))
	if bytes.Contains(data, []byte("SECRET-TOKEN")) {
		t.Fatal("log.json holds the token")
	}
}

// Cookie and Authorization headers never reach an entry (Check drops them), even from a damaged
// log.json.
func TestNoCredentialsInEntries(t *testing.T) {
	e := entry("https://cdn.example/c.mp4")
	e.Headers = map[string]string{"Referer": "https://s/", "cookie": "sid=SECRET", "AUTHORIZATION": "Bearer SECRET"}
	checked, _ := Check([]Entry{e})
	if h := checked[0].Headers; len(h) != 1 || h["Referer"] != "https://s/" {
		t.Fatalf("headers after Check: %v", h)
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, File), []byte(`[{"url":"https://x/a.mp4","kind":"media","headers":{"Cookie":"sid=SECRET","Referer":"https://x/"}}]`), 0o600)
	if h := open(t, dir).Entries()[0].Headers; len(h) != 1 {
		t.Fatalf("a Cookie from the file survived: %v", h)
	}
}

// Edits are checked like a list's fileName and folder: a ".." folder is refused, names are cleaned.
func TestEdit(t *testing.T) {
	b := open(t, t.TempDir())
	add(t, b, nil, entry("https://cdn.example/a.mp4"))
	id := ID("https://cdn.example/a.mp4")
	name, folder := "my talk.mp4", "trip/day 1"
	e, err := b.Edit(id, &name, &folder)
	if err != nil || e.FileName != "my talk.mp4" || e.Folder != "trip/day 1" {
		t.Fatalf("edit: %+v, %v", e, err)
	}
	bad := "../outside"
	var pe *ProblemsError
	if _, err := b.Edit(id, nil, &bad); !errors.As(err, &pe) || !strings.Contains(err.Error(), "folder") {
		t.Fatalf("a .. folder: %v", err)
	}
	if got := b.Entries()[0]; got.Folder != "trip/day 1" {
		t.Fatalf("a refused edit changed the entry: %+v", got)
	}
	empty := ""
	if e, _ := b.Edit(id, &empty, nil); e.FileName != "" || e.Folder != "trip/day 1" {
		t.Fatalf("clearing the name: %+v", e)
	}
	if _, err := b.Edit("nope", &name, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id: %v", err)
	}
}

// Delete and Clear take the kept tokens with them.
func TestDeleteAndClear(t *testing.T) {
	b := open(t, t.TempDir())
	urls := []string{"https://x/1.mp4", "https://x/2.mp4", "https://x/3.mp4"}
	add(t, b, map[string]string{urls[0]: "Bearer ONE"}, entry(urls[0]), entry(urls[1]), entry(urls[2]))
	c, err := b.Delete([]string{ID(urls[0]), "unknown"})
	if err != nil || len(c.Removed) != 1 || b.Token(ID(urls[0])) != "" {
		t.Fatalf("delete: %+v, %v", c, err)
	}
	if got := b.Get([]string{ID(urls[2]), ID(urls[1])}); len(got) != 2 || got[0].URL != urls[1] {
		t.Fatalf("Get keeps log order: %+v", got)
	}
	c, err = b.Clear()
	if err != nil || len(c.Removed) != 2 || len(b.Entries()) != 0 {
		t.Fatalf("clear: %+v, %v", c, err)
	}
}

// A URL that isn't one is refused, with its entry's number.
func TestCheckRefusesBadEntries(t *testing.T) {
	_, problems := Check([]Entry{entry("https://x/ok.mp4"), {URL: "javascript:alert(1)"}})
	found := false
	for _, p := range problems {
		found = found || p.Item == 1 && p.Field == "url"
	}
	if !found {
		t.Fatalf("problems %v", problems)
	}
}
