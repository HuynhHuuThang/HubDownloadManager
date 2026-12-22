// SPDX-License-Identifier: GPL-3.0-or-later

// Package pages keeps the Pagination Controller's side of HubDownload in the engine (spec contract
// 15.5, docs/spec/integration.md): which controllers the extension's receiver answers, how long it
// waits after a page loads, and the recent messages both ways. They used to live in the
// extension's own storage; they moved here so the desktop app's Settings page can show and edit
// them (the app can't read Chrome's storage). The receiver reads the settings through the relay
// on every message and sends each activity line here.
//
// Files in the data folder: pages.json (the settings) and pages-activity.json (the last lines).
package pages

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	SettingsFile = "pages.json"
	ActivityFile = "pages-activity.json"
	// RelayManifest is the native messaging host's manifest that the app writes into the
	// data folder at start (or `hubdl install` does) (bridge.HostName + ".json", checked by bridge's tests): its allowed_origins are the extension IDs Chrome
	// lets talk to the relay, which is the ID to paste into the controller.
	RelayManifest = "com.hubdownload.relay.json"

	SettleDefault = 2  // seconds
	SettleMax     = 60 // seconds
	MaxAllowed    = 50 // controller IDs
	MaxActivity   = 200
	maxText       = 200 // a line's text, in bytes
	maxBody       = 1 << 20
)

// Chrome extension IDs are 32 letters from a to p.
var extensionID = regexp.MustCompile(`^[a-p]{32}$`)

// Settings are what the receiver needs: the controllers it answers and the wait before it
// collects a page's media.
type Settings struct {
	Allowed []string `json:"allowed"`
	SettleS int      `json:"settleS"`
}

// Defaults: no controller (the feature is off) and a 2 s wait.
func Defaults() Settings { return Settings{Allowed: []string{}, SettleS: SettleDefault} }

// FieldError is one invalid setting, as the engine's other settings report them.
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// ValidationError lists every invalid setting.
type ValidationError []FieldError

func (v ValidationError) Error() string {
	msgs := make([]string, len(v))
	for i, e := range v {
		msgs[i] = e.Field + ": " + e.Message
	}
	return strings.Join(msgs, "; ")
}

// Validate checks every ID and the wait. Duplicates are not an error: clean drops them.
func (s Settings) Validate() error {
	var v ValidationError
	if len(s.Allowed) > MaxAllowed {
		v = append(v, FieldError{"allowed", fmt.Sprintf("at most %d controllers, got %d", MaxAllowed, len(s.Allowed))})
	}
	for i, id := range s.Allowed {
		if !extensionID.MatchString(id) {
			shown := id
			if len(shown) > 40 {
				shown = shown[:40] + "…"
			}
			v = append(v, FieldError{"allowed", fmt.Sprintf("line %d: %q isn't an extension ID: 32 letters from a to p", i+1, shown)})
		}
	}
	if s.SettleS < 0 || s.SettleS > SettleMax {
		v = append(v, FieldError{"settleS", fmt.Sprintf("must be 0 to %d seconds, got %d", SettleMax, s.SettleS)})
	}
	if len(v) == 0 {
		return nil
	}
	return v
}

// clean drops duplicate IDs, keeping the first, and never leaves Allowed nil (it is [] in JSON).
func (s Settings) clean() Settings {
	out := Settings{Allowed: []string{}, SettleS: s.SettleS}
	for _, id := range s.Allowed {
		if !slices.Contains(out.Allowed, id) {
			out.Allowed = append(out.Allowed, id)
		}
	}
	return out
}

// Note is one activity line: a message from a controller and HubDownload's answer ("in"), or a
// message HubDownload sent and the controller's answer ("out"). At is in Unix milliseconds.
type Note struct {
	At         int64  `json:"at"`
	Dir        string `json:"dir"`
	Controller string `json:"controller,omitempty"`
	Type       string `json:"type,omitempty"`
	PageID     string `json:"pageId,omitempty"`
	Page       string `json:"page,omitempty"`
	Text       string `json:"text,omitempty"`
	Result     string `json:"result,omitempty"`
}

// Book holds the settings and the activity. It is safe for concurrent use.
type Book struct {
	dir string

	mu       sync.Mutex
	settings Settings
	saved    bool // pages.json exists: the extension's old copy is never moved over it
	activity []Note
}

// Open loads dir's pages.json and pages-activity.json. It always returns a usable Book. A
// pages.json that can't be read or checked is reported as the error, and the Book starts from the
// defaults, which answer no controller (a guess could answer the wrong one); it counts as saved,
// so the extension's older copy isn't moved over it. Saving in the app replaces the file. An
// activity file that can't be read is skipped: it is only a convenience.
func Open(dir string) (*Book, error) {
	b := &Book{dir: dir, settings: Defaults()}
	path := filepath.Join(dir, SettingsFile)
	var bad error
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		b.saved, bad = true, err
	default:
		var s Settings
		if err := json.Unmarshal(data, &s); err != nil {
			b.saved, bad = true, fmt.Errorf("%s: %w", path, err)
		} else if err := s.Validate(); err != nil {
			b.saved, bad = true, fmt.Errorf("%s: %w", path, err)
		} else {
			b.settings, b.saved = s.clean(), true
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, ActivityFile)); err == nil {
		var notes []Note
		if json.Unmarshal(data, &notes) == nil {
			b.activity = trim(notes)
		}
	}
	return b, bad
}

// Settings returns the settings now in force, and whether they were ever saved.
func (b *Book) Settings() (Settings, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return Settings{Allowed: slices.Clone(b.settings.Allowed), SettleS: b.settings.SettleS}, b.saved
}

// Change applies the fields named in body (a JSON object, as PUT /pages/settings sends), checks
// them and saves. Unknown fields are an error, as for the engine's other settings.
func (b *Book) Change(body []byte) (Settings, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	next := Settings{Allowed: slices.Clone(b.settings.Allowed), SettleS: b.settings.SettleS}
	if err := decodeStrict(body, &next); err != nil {
		return Settings{}, err
	}
	if next.Allowed == nil {
		next.Allowed = []string{} // "allowed": null means none
	}
	if err := next.Validate(); err != nil {
		return Settings{}, err
	}
	next = next.clean()
	if err := writeJSON(filepath.Join(b.dir, SettingsFile), next); err != nil {
		return Settings{}, err
	}
	b.settings, b.saved = next, true
	return Settings{Allowed: slices.Clone(next.Allowed), SettleS: next.SettleS}, nil
}

// Activity returns the kept lines, oldest first.
func (b *Book) Activity() []Note {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.activity)
}

// Add keeps notes (their text capped) and drops the oldest past MaxActivity. A note without a
// direction of "in" or "out" or without a time is refused, and nothing is kept.
func (b *Book) Add(notes []Note) error {
	for i, n := range notes {
		if n.Dir != "in" && n.Dir != "out" {
			return fmt.Errorf("note %d: dir must be \"in\" or \"out\", got %q", i+1, truncateUTF8(n.Dir, 20))
		}
		if n.At <= 0 {
			return fmt.Errorf("note %d: at must be a time in Unix milliseconds", i+1)
		}
		notes[i] = Note{At: n.At, Dir: n.Dir, Controller: truncateUTF8(n.Controller, 40), Type: truncateUTF8(n.Type, 20),
			PageID: truncateUTF8(n.PageID, 40), Page: truncateUTF8(n.Page, 20), Text: truncateUTF8(n.Text, maxText), Result: truncateUTF8(n.Result, 60)}
	}
	if len(notes) == 0 {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	next := trim(append(slices.Clone(b.activity), notes...))
	if err := writeJSON(filepath.Join(b.dir, ActivityFile), next); err != nil {
		return err
	}
	b.activity = next
	return nil
}

// Clear forgets the activity.
func (b *Book) Clear() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := writeJSON(filepath.Join(b.dir, ActivityFile), []Note{}); err != nil {
		return err
	}
	b.activity = nil
	return nil
}

// ReceiverIDs are the extension IDs the relay is registered for (written by the app at start, or by `hubdl install`): what to
// paste into the controller's Receiver ID. None when HubDownload isn't installed for Chrome.
func (b *Book) ReceiverIDs() []string {
	data, err := os.ReadFile(filepath.Join(b.dir, RelayManifest))
	if err != nil {
		return []string{}
	}
	var m struct {
		AllowedOrigins []string `json:"allowed_origins"`
	}
	if json.Unmarshal(data, &m) != nil {
		return []string{}
	}
	ids := []string{}
	for _, o := range m.AllowedOrigins {
		id := strings.TrimSuffix(strings.TrimPrefix(o, "chrome-extension://"), "/")
		if extensionID.MatchString(id) && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// ReadNotes reads POST /pages/activity's body: one note or an array of them.
func ReadNotes(body []byte) ([]Note, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > maxBody {
		return nil, fmt.Errorf("the body is larger than %d bytes", maxBody)
	}
	if bytes.HasPrefix(trimmed, []byte("[")) {
		var notes []Note
		if err := json.Unmarshal(trimmed, &notes); err != nil {
			return nil, err
		}
		if len(notes) > MaxActivity {
			return nil, fmt.Errorf("at most %d notes at once, got %d", MaxActivity, len(notes))
		}
		return notes, nil
	}
	var one Note
	if err := json.Unmarshal(trimmed, &one); err != nil {
		return nil, err
	}
	return []Note{one}, nil
}

func trim(notes []Note) []Note {
	if len(notes) > MaxActivity {
		notes = notes[len(notes)-MaxActivity:]
	}
	return notes
}

// truncateUTF8 shortens s to at most n bytes, on a character boundary.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// decodeStrict decodes one JSON object into v, rejecting unknown fields and anything after it.
func decodeStrict(data []byte, v any) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.Decode(&struct{}{}) != io.EOF {
		return errors.New("extra data after the JSON object")
	}
	return nil
}

// writeJSON writes v through a temp file and a rename, readable by this user only.
func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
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
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}
