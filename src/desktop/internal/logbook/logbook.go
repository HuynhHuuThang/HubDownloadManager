// SPDX-License-Identifier: GPL-3.0-or-later

// Package logbook is the review log in the engine (spec v2 contract 11): what log mode captured in
// Chrome, kept as log.json in the data folder so the desktop app can show it. The entries are v1's
// (contract 6, T19), one per exact URL, each with a stable id made from its URL.
//
// No cookie and no Authorization value ever reaches the file: an entry only says hasAuthorization.
// A token that arrives with an entry or an imported list is kept in this process's memory only, the
// way v1 kept it in Chrome's session storage; the API asks Chrome for the others when it needs them.
package logbook

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
)

// File is the log, in the data folder.
const File = "log.json"

// Entry is one logged item: v1's entry (the extension's lib/log.js), plus its id.
type Entry struct {
	ID          string            `json:"id"` // ID(URL): stable, and never the URL itself in a path
	URL         string            `json:"url"`
	Page        string            `json:"page,omitempty"`
	Title       string            `json:"title,omitempty"`
	FileName    string            `json:"fileName,omitempty"` // set in the review window
	Folder      string            `json:"folder,omitempty"`   // set in the review window
	ContentType string            `json:"contentType,omitempty"`
	Size        int64             `json:"size,omitempty"`
	CapturedAt  time.Time         `json:"capturedAt,omitzero"`
	ExpiresAt   time.Time         `json:"expiresAt,omitzero"`
	Kind        string            `json:"kind"`          // "media" or "playlist"
	Tag         string            `json:"tag,omitempty"` // "HLS" or "DASH" for a playlist
	Scanned     bool              `json:"scanned,omitempty"`
	Imported    bool              `json:"imported,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"` // Referer, User-Agent: never Cookie or Authorization
	// HasAuthorization: the request had an Authorization header. Its value is in memory (Token) or
	// in Chrome, never here.
	HasAuthorization bool `json:"hasAuthorization,omitempty"`
}

// ID is an entry's id: the first 16 hex digits of its URL's SHA-256.
func ID(url string) string {
	sum := sha256.Sum256([]byte(url))
	return hex.EncodeToString(sum[:8])
}

// Change is what one operation did, for the `log` event.
type Change struct {
	Added   []Entry  `json:"added"`
	Changed []Entry  `json:"changed"`
	Removed []string `json:"removed"` // ids
}

func (c Change) empty() bool { return len(c.Added)+len(c.Changed)+len(c.Removed) == 0 }

// Book is the log. It is safe for concurrent use.
type Book struct {
	path string

	mu       sync.Mutex
	entries  []Entry        // in the order they were logged
	index    map[string]int // id → position
	tokens   map[string]string
	onChange func(Change)
}

// Open loads dir's log.json, or starts an empty log. An entry that somehow holds a Cookie or an
// Authorization header loses it on the way in.
func Open(dir string) (*Book, error) {
	b := &Book{path: filepath.Join(dir, File), index: map[string]int{}, tokens: map[string]string{}}
	data, err := os.ReadFile(b.path)
	if errors.Is(err, fs.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return nil, err
	}
	var saved []Entry
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("%s: %w", b.path, err)
	}
	for _, e := range saved {
		e.ID = ID(e.URL)
		e.Headers, _ = withoutCredentials(e.Headers)
		if _, ok := b.index[e.ID]; !ok {
			b.index[e.ID] = len(b.entries)
			b.entries = append(b.entries, e)
		}
	}
	return b, nil
}

// OnChange sets who hears about changes (the API's event hub). It is called with the lock held,
// so it must return quickly and must not call the Book.
func (b *Book) OnChange(f func(Change)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.onChange = f
}

// Entries returns the log in order.
func (b *Book) Entries() []Entry {
	b.mu.Lock()
	defer b.mu.Unlock()
	return clone(b.entries)
}

// Get returns the entries with these ids, in log order; unknown ids are left out.
func (b *Book) Get(ids []string) []Entry {
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []Entry
	for _, e := range b.entries {
		if want[e.ID] {
			out = append(out, e)
		}
	}
	return clone(out)
}

// Token is an entry's kept Authorization, from this run of the engine; "" when it has none here.
func (b *Book) Token(id string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.tokens[id]
}

// Add logs entries, already checked (Check). The first capture of a URL stays; a later one that
// brings an Authorization header marks the entry as having one. tokens are Authorization values by
// URL, kept in memory only.
func (b *Book) Add(entries []Entry, tokens map[string]string) (Change, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var c Change
	for _, e := range entries {
		e.ID = ID(e.URL)
		if tok := tokens[e.URL]; tok != "" {
			b.tokens[e.ID] = tok
			e.HasAuthorization = true
		}
		i, ok := b.index[e.ID]
		switch {
		case !ok:
			b.index[e.ID] = len(b.entries)
			b.entries = append(b.entries, e)
			c.Added = append(c.Added, e)
		case e.HasAuthorization && !b.entries[i].HasAuthorization:
			b.entries[i].HasAuthorization = true
			c.Changed = append(c.Changed, b.entries[i])
		}
	}
	return c, b.commit(c)
}

// Edit sets an entry's file name and folder (nil leaves one as it is; "" clears it), checked like a
// list item's.
func (b *Book) Edit(id string, fileName, folder *string) (Entry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	i, ok := b.index[id]
	if !ok {
		return Entry{}, ErrNotFound
	}
	e := b.entries[i]
	if fileName != nil {
		e.FileName = *fileName
	}
	if folder != nil {
		e.Folder = *folder
	}
	checked, problems := Check([]Entry{e})
	if listformat.HasErrors(problems) {
		return Entry{}, &ProblemsError{problems}
	}
	b.entries[i] = checked[0]
	return checked[0], b.commit(Change{Changed: []Entry{checked[0]}})
}

// Delete removes the entries with these ids, and their kept tokens.
func (b *Book) Delete(ids []string) (Change, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	gone := map[string]bool{}
	for _, id := range ids {
		if _, ok := b.index[id]; ok {
			gone[id] = true
		}
	}
	return b.remove(gone)
}

// Clear empties the log.
func (b *Book) Clear() (Change, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	gone := map[string]bool{}
	for _, e := range b.entries {
		gone[e.ID] = true
	}
	return b.remove(gone)
}

// remove takes the gone ids out. Callers hold mu.
func (b *Book) remove(gone map[string]bool) (Change, error) {
	var c Change
	kept := b.entries[:0:0]
	for _, e := range b.entries {
		if gone[e.ID] {
			c.Removed = append(c.Removed, e.ID)
			delete(b.tokens, e.ID)
			continue
		}
		kept = append(kept, e)
	}
	b.entries = kept
	b.index = map[string]int{}
	for i, e := range b.entries {
		b.index[e.ID] = i
	}
	return c, b.commit(c)
}

// commit saves the log and tells the listener, when something changed. Callers hold mu.
func (b *Book) commit(c Change) error {
	if c.empty() {
		return nil
	}
	if err := b.save(); err != nil {
		return err
	}
	if b.onChange != nil {
		b.onChange(c)
	}
	return nil
}

// save writes log.json atomically (a temp file renamed over it), readable by this user only.
// Callers hold mu.
func (b *Book) save() error {
	data, err := json.MarshalIndent(b.entries, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(b.path), File+".*.tmp")
	if err != nil {
		return err
	}
	_, err = tmp.Write(append(data, '\n'))
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o600)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), b.path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// ErrNotFound: no entry with that id.
var ErrNotFound = errors.New("no log entry with that id")

// ProblemsError is a check that failed, with every problem and its entry.
type ProblemsError struct{ Problems []listformat.Problem }

func (e *ProblemsError) Error() string {
	var msgs []string
	for _, p := range e.Problems {
		if p.Severity == listformat.Error {
			msgs = append(msgs, p.Field+": "+p.Message)
		}
	}
	return strings.Join(msgs, "; ")
}

// Check cleans and checks entries the way a list's items are checked (listformat.Parse): the URL, the
// file name and folder, the headers. It returns the cleaned entries (Cookie and Authorization
// headers dropped: the caller keeps the token first) and the problems, by entry.
func Check(entries []Entry) ([]Entry, []listformat.Problem) {
	l := listformat.List{Format: listformat.Format, Version: listformat.Version}
	for _, e := range entries {
		headers, _ := withoutCredentials(e.Headers)
		l.Items = append(l.Items, listformat.Item{
			URL: e.URL, Page: e.Page, Title: e.Title, FileName: e.FileName, Folder: e.Folder,
			ContentType: e.ContentType, Size: e.Size, CapturedAt: e.CapturedAt, ExpiresAt: e.ExpiresAt, Headers: headers,
		})
	}
	data, _ := json.Marshal(l)
	parsed, problems := listformat.Parse(data)
	if parsed == nil {
		return nil, problems
	}
	out := make([]Entry, len(entries))
	for i, e := range entries {
		it := parsed.Items[i]
		e.URL, e.Page, e.Title, e.FileName, e.Folder = it.URL, it.Page, it.Title, it.FileName, it.Folder
		e.ContentType, e.Size, e.CapturedAt, e.ExpiresAt, e.Headers = it.ContentType, it.Size, it.CapturedAt, it.ExpiresAt, it.Headers
		if e.Kind != "playlist" {
			e.Kind = "media"
		}
		e.ID = ID(e.URL)
		out[i] = e
	}
	return out, problems
}

// withoutCredentials drops Cookie and Authorization, in any case, and returns the Authorization
// value it dropped.
func withoutCredentials(h map[string]string) (map[string]string, string) {
	var out map[string]string
	auth := ""
	for name, value := range h {
		switch strings.ToLower(name) {
		case "authorization":
			auth = value
		case "cookie":
		default:
			if out == nil {
				out = map[string]string{}
			}
			out[name] = value
		}
	}
	return out, auth
}

// Credentials splits what an entry's headers carry: the Authorization value (to keep in memory) and
// whether a Cookie was there (left out: cookies come live).
func Credentials(h map[string]string) (auth string, hadCookie bool) {
	for name, value := range h {
		switch strings.ToLower(name) {
		case "authorization":
			auth = value
		case "cookie":
			hadCookie = true
		}
	}
	return auth, hadCookie
}

func clone(es []Entry) []Entry {
	out := make([]Entry, len(es))
	for i, e := range es {
		if e.Headers != nil {
			h := make(map[string]string, len(e.Headers))
			for k, v := range e.Headers {
				h[k] = v
			}
			e.Headers = h
		}
		out[i] = e
	}
	return out
}
