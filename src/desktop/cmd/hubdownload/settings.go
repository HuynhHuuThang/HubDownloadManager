// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/json"
	"errors"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	pagesbook "github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/pages"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// The Settings page (settings.html): the engine's download defaults (spec contract 3) and the
// Pagination Controller's settings and activity (spec contract 15.5). They used to be the Chrome
// extension's Settings page; they are the app's now, and Chrome has no settings page.

// SettingsView is everything the Settings page shows when it opens.
type SettingsView struct {
	Settings store.Settings       `json:"settings"`
	FFmpeg   *FFmpegInfo          `json:"ffmpeg"` // nil when /health didn't answer
	Pages    client.PagesSettings `json:"pages"`
	DataDir  string               `json:"dataDir"` // where api.json is, for the page's note
}

// FFmpegInfo is /health's ffmpeg, as lib's ffmpegText reads it.
type FFmpegInfo struct {
	Found   bool   `json:"found"`
	Version string `json:"version,omitempty"`
}

// FieldProblem is one field the engine refused: {field, message}, as fieldErrors reads them.
type FieldProblem struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// SavedSettings is SaveSettings' answer: the settings now in force, or why nothing was saved.
// A refusal is an answer, not an error, so the page can put each message next to its field.
type SavedSettings struct {
	OK       bool           `json:"ok"`
	Settings store.Settings `json:"settings"`
	FFmpeg   *FFmpegInfo    `json:"ffmpeg"`
	Message  string         `json:"message,omitempty"`
	Details  []FieldProblem `json:"details,omitempty"`
}

// SavedPages is SavePages' answer, the same way.
type SavedPages struct {
	OK      bool                 `json:"ok"`
	Pages   client.PagesSettings `json:"pages"`
	Message string               `json:"message,omitempty"`
	Details []FieldProblem       `json:"details,omitempty"`
}

// LoadSettings is the Settings page's first call.
func (a *App) LoadSettings() (SettingsView, error) {
	var out SettingsView
	err := a.link.use(func(c *client.Client) (err error) {
		if out.Settings, err = c.Settings(); err != nil {
			return err
		}
		if out.Pages, err = c.PagesSettings(); err != nil {
			return err
		}
		out.FFmpeg = ffmpegOf(c)
		return nil
	})
	out.DataDir = a.link.dir
	return out, err
}

// SaveSettings sends only what changed (PUT /settings), as lib/settings_form.js's changesFrom makes
// it. The engine checks every value.
func (a *App) SaveSettings(changes map[string]any) (SavedSettings, error) {
	var out SavedSettings
	err := a.link.use(func(c *client.Client) (err error) {
		out.Settings, err = c.ChangeSettings(changes)
		if err == nil {
			out.OK = true
			out.FFmpeg = ffmpegOf(c) // the engine looks for ffmpeg again at the new path
		}
		return err
	})
	if refused(err, &out.Message, &out.Details) {
		return out, nil
	}
	return out, err
}

// SavePages saves the Pagination Controller's settings: {allowed, settleS}.
func (a *App) SavePages(settings map[string]any) (SavedPages, error) {
	var out SavedPages
	err := a.link.use(func(c *client.Client) (err error) {
		out.Pages, err = c.ChangePagesSettings(settings)
		out.OK = err == nil
		return err
	})
	if refused(err, &out.Message, &out.Details) {
		return out, nil
	}
	return out, err
}

// PagesActivity is the receiver's recent messages, oldest first.
func (a *App) PagesActivity() ([]pagesbook.Note, error) {
	var out []pagesbook.Note
	err := a.link.use(func(c *client.Client) (err error) {
		out, err = c.PagesActivity()
		return err
	})
	if out == nil {
		out = []pagesbook.Note{}
	}
	return out, err
}

// ClearPagesActivity forgets the receiver's recent messages.
func (a *App) ClearPagesActivity() error {
	return a.link.use(func(c *client.Client) error { return c.ClearPagesActivity() })
}

// ffmpegOf asks /health whether the engine finds ffmpeg; nil when it doesn't answer.
func ffmpegOf(c *client.Client) *FFmpegInfo {
	h, err := c.Health()
	if err != nil {
		return nil
	}
	return &FFmpegInfo{Found: h.FFmpeg.Found, Version: h.FFmpeg.Version}
}

// refused reports whether err is the engine's 400 refusal of the values, and puts its message and
// field problems where the answer keeps them.
func refused(err error, message *string, details *[]FieldProblem) bool {
	var ae *client.APIError
	if !errors.As(err, &ae) || ae.Status != 400 {
		return false
	}
	*message = ae.Message
	for _, raw := range ae.Details {
		var p FieldProblem
		if json.Unmarshal(raw, &p) == nil && p.Message != "" {
			*details = append(*details, p)
		}
	}
	return true
}
