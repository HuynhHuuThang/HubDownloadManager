// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Settings are the global download defaults (spec contract 3), kept in settings.json. A batch
// can override any of them (BatchSettings). The defaults are polite; load testing raises them on
// purpose, and there is no hidden ceiling beyond the ranges in Validate.
type Settings struct {
	MaxActiveFiles     int        `json:"maxActiveFiles"`
	ConnectionsPerFile int        `json:"connectionsPerFile"`
	MinPartSize        int64      `json:"minPartSize"`
	DynamicSplit       bool       `json:"dynamicSplit"`
	SplitFloor         int64      `json:"splitFloor"`
	DelayMs            DelayRange `json:"delayMs"`
	RequestsPerMinute  int        `json:"requestsPerMinute"` // per host; 0 means no limit
	Retries            int        `json:"retries"`
	Timeouts           Timeouts   `json:"timeouts"`
	Folder             string     `json:"folder"`
	// CategoryFolders sorts files by kind inside Folder: "Video", "Music"… (internal/category), then
	// the item's own folder. Missing in a batch saved before it existed means off, so that batch's
	// files stay together.
	CategoryFolders bool   `json:"categoryFolders"`
	Cookies         string `json:"cookies"` // "auto", "browser" or "none" (contract 2)
	Resolve         string `json:"resolve"` // "off" or "browser" (contract 8); "" in older batch records means off
	// PosterClick lets a resolve tab get one click on a page-filling poster, for player pages that make no
	// <video> until someone clicks (T18d). Off by default; only used with Resolve "browser".
	PosterClick bool `json:"posterClick"`
	// FFmpegPath is where ffmpeg is, for joining stream pieces (spec v2 contract 9): the program or
	// its folder. Empty: look on PATH. Global only: a batch can't set it, so a list can never
	// choose which program the engine runs.
	FFmpegPath string `json:"ffmpegPath,omitempty"`
	// MaxBytesPerSecond is the speed limit for everything the engine downloads (spec v2 contract
	// 10): 0 is none, else 64 KiB/s to 10 GiB/s. Global only, like FFmpegPath: one cap for every
	// batch can't be a batch's to set.
	MaxBytesPerSecond int64 `json:"maxBytesPerSecond,omitempty"`
}

// DelayRange is a random wait, uniform between Min and Max milliseconds, between request starts to one host.
type DelayRange struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// Timeouts are in seconds.
type Timeouts struct {
	Connect  int `json:"connect"`
	IdleRead int `json:"idleRead"` // no bytes for this long fails the request
}

// BatchSettings are one batch's settings: the defaults with its overrides, plus the TLS options,
// which exist only per batch and never as a global default.
type BatchSettings struct {
	Settings
	CACert             string `json:"caCert,omitempty"` // an extra CA (PEM file) to trust, for self-signed test sites
	InsecureSkipVerify bool   `json:"insecureSkipVerify,omitempty"`
}

// Defaults returns the spec's defaults.
func Defaults() Settings {
	home, _ := os.UserHomeDir() // %USERPROFILE% on Windows; if missing, Validate reports the folder
	return Settings{
		MaxActiveFiles:     3,
		ConnectionsPerFile: 4,
		MinPartSize:        1 << 20,
		DynamicSplit:       true,
		SplitFloor:         128 << 10,
		Retries:            3,
		Timeouts:           Timeouts{Connect: 15, IdleRead: 30},
		Folder:             filepath.Join(home, "Downloads", "HubDownload"),
		CategoryFolders:    true,
		Cookies:            "auto",
		Resolve:            "off",
	}
}

// FieldError is one invalid setting.
type FieldError struct {
	Field   string `json:"field"` // as in the JSON: "delayMs.max"
	Message string `json:"message"`
}

func (e FieldError) Error() string { return e.Field + ": " + e.Message }

// ValidationError lists every invalid setting, not just the first, so one try fixes them all.
type ValidationError []FieldError

func (v ValidationError) Error() string {
	msgs := make([]string, len(v))
	for i, e := range v {
		msgs[i] = e.Error()
	}
	return strings.Join(msgs, "; ")
}

// Validate checks every setting against its range. It returns a ValidationError, or nil.
func (s Settings) Validate() error {
	var v ValidationError
	inRange := func(field string, got, lo, hi int64, bytes bool) bool {
		if got >= lo && got <= hi {
			return true
		}
		limits := fmt.Sprintf("%d to %d", lo, hi)
		if bytes {
			limits = fmt.Sprintf("%s to %s (%s)", byteSize(lo), byteSize(hi), limits)
		}
		v = append(v, FieldError{field, fmt.Sprintf("must be %s, got %d", limits, got)})
		return false
	}
	inRange("maxActiveFiles", int64(s.MaxActiveFiles), 1, 64, false)
	inRange("connectionsPerFile", int64(s.ConnectionsPerFile), 1, 16, false)
	inRange("minPartSize", s.MinPartSize, 64<<10, 64<<20, true)
	inRange("splitFloor", s.SplitFloor, 32<<10, 16<<20, true)
	minOK := inRange("delayMs.min", int64(s.DelayMs.Min), 0, 600000, false)
	maxOK := inRange("delayMs.max", int64(s.DelayMs.Max), 0, 600000, false)
	if minOK && maxOK && s.DelayMs.Min > s.DelayMs.Max {
		v = append(v, FieldError{"delayMs", fmt.Sprintf("min %d is larger than max %d", s.DelayMs.Min, s.DelayMs.Max)})
	}
	inRange("requestsPerMinute", int64(s.RequestsPerMinute), 0, 100000, false)
	inRange("retries", int64(s.Retries), 0, 10, false)
	inRange("timeouts.connect", int64(s.Timeouts.Connect), 1, 300, false)
	inRange("timeouts.idleRead", int64(s.Timeouts.IdleRead), 1, 3600, false)
	if !filepath.IsAbs(s.Folder) {
		v = append(v, FieldError{"folder", fmt.Sprintf("must be an absolute path, got %q", s.Folder)})
	}
	if s.Cookies != "auto" && s.Cookies != "browser" && s.Cookies != "none" {
		v = append(v, FieldError{"cookies", fmt.Sprintf(`must be "auto", "browser" or "none", got %q`, s.Cookies)})
	}
	if s.Resolve != "off" && s.Resolve != "browser" {
		v = append(v, FieldError{"resolve", fmt.Sprintf(`must be "off" or "browser", got %q`, s.Resolve)})
	}
	if s.MaxBytesPerSecond != 0 {
		inRange("maxBytesPerSecond", s.MaxBytesPerSecond, 64<<10, 10<<30, true)
	}
	if s.FFmpegPath != "" && !filepath.IsAbs(s.FFmpegPath) {
		v = append(v, FieldError{"ffmpegPath", fmt.Sprintf("must be an absolute path, got %q", s.FFmpegPath)})
	}
	if len(v) == 0 {
		return nil // a nil ValidationError in an error interface would not be == nil
	}
	return v
}

// Apply returns s with the fields of override (a JSON object, as PUT /settings sends) changed,
// then validated. Unknown fields are an error: a typo like "maxActivFiles" must not silently do nothing.
func (s Settings) Apply(override []byte) (Settings, error) {
	out := s
	if err := decodeStrict(override, &out); err != nil {
		return s, err
	}
	if err := out.Validate(); err != nil {
		return s, err
	}
	return out, nil
}

// Validate checks the settings and the TLS options: caCert is an absolute path (the engine runs in
// its own folder) and isn't combined with insecureSkipVerify, which would make it pointless.
// Whether the file holds a certificate is checked when the batch is added.
func (b BatchSettings) Validate() error {
	var v ValidationError
	if err := b.Settings.Validate(); err != nil {
		v = err.(ValidationError)
	}
	if b.CACert != "" && !filepath.IsAbs(b.CACert) {
		v = append(v, FieldError{"caCert", fmt.Sprintf("must be an absolute path, got %q", b.CACert)})
	}
	if b.CACert != "" && b.InsecureSkipVerify {
		v = append(v, FieldError{"caCert", "can't be used with insecureSkipVerify: trust one CA, or turn verification off"})
	}
	if len(v) == 0 {
		return nil
	}
	return v
}

// ForBatch returns a batch's settings: s with the batch's overrides, including the TLS options.
func (s Settings) ForBatch(override []byte) (BatchSettings, error) {
	for _, global := range []string{"ffmpegPath", "maxBytesPerSecond"} {
		if names(override)[strings.ToLower(global)] {
			return BatchSettings{}, ValidationError{{global, "is a global setting: a batch can't set it"}}
		}
	}
	out := BatchSettings{Settings: s}
	if err := decodeStrict(override, &out); err != nil {
		return BatchSettings{}, err
	}
	out.FFmpegPath, out.MaxBytesPerSecond = "", 0 // the engine reads the global ones; a batch record needs no copy
	if err := out.Validate(); err != nil {
		return BatchSettings{}, err
	}
	return out, nil
}

// names lists an override's top-level field names, in lowercase: encoding/json matches field names
// without regard to case, so "FFMPEGPATH" sets FFmpegPath too.
func names(override []byte) map[string]bool {
	var fields map[string]json.RawMessage
	json.Unmarshal(override, &fields) // a bad object fails in decodeStrict, with its own message
	out := map[string]bool{}
	for name := range fields {
		out[strings.ToLower(name)] = true
	}
	return out
}

// decodeStrict decodes one JSON object into v, rejecting unknown fields. Fields that are absent
// keep the value v already has. Empty input changes nothing.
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
		return errors.New("settings: extra data after the JSON object")
	}
	return nil
}

// LoadSettings reads settings.json. Without one, it returns the defaults. Fields missing from
// the file keep their defaults and unknown ones are ignored, so a file from an older or newer
// version still loads.
func (s *Store) LoadSettings() (Settings, error) {
	path := filepath.Join(s.dir, "settings.json")
	out := Defaults()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &out)
	}
	if err == nil {
		err = out.Validate()
	}
	if err != nil {
		return Defaults(), fmt.Errorf("%s: %w", path, err)
	}
	return out, nil
}

// SaveSettings validates and saves the global defaults.
func (s *Store) SaveSettings(settings Settings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	return s.writeJSON(filepath.Join(s.dir, "settings.json"), settings)
}

// byteSize shows 65536 as "64 KiB" and 67108864 as "64 MiB".
func byteSize(n int64) string {
	switch {
	case n >= 1<<20 && n%(1<<20) == 0:
		return fmt.Sprintf("%d MiB", n>>20)
	case n >= 1<<10 && n%(1<<10) == 0:
		return fmt.Sprintf("%d KiB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}
