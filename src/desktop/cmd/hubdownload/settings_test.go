// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"slices"
	"testing"
)

const controllerID = "abcdefghijklmnopabcdefghijklmnop"

// The Settings page loads the engine's defaults, ffmpeg and the Pagination Controller's settings
// in one call, and saves each part through the engine, which checks every value.
func TestSettingsPage(t *testing.T) {
	f := newFakeEngine(t)
	app := &App{link: f.link()}

	view, err := app.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if view.Settings.MaxActiveFiles == 0 || view.FFmpeg == nil || view.Pages.SettleS != 2 || view.Pages.Saved || view.DataDir != f.dir {
		t.Fatalf("view %+v", view)
	}

	saved, err := app.SaveSettings(map[string]any{"maxActiveFiles": 5})
	if err != nil || !saved.OK || saved.Settings.MaxActiveFiles != 5 || saved.FFmpeg == nil {
		t.Fatalf("save: %+v, %v", saved, err)
	}
	// A refusal is an answer with each field, and nothing changes.
	saved, err = app.SaveSettings(map[string]any{"maxActiveFiles": 0, "retries": 99})
	if err != nil || saved.OK || len(saved.Details) != 2 || saved.Details[0].Field != "maxActiveFiles" || saved.Message == "" {
		t.Fatalf("refused: %+v, %v", saved, err)
	}
	if view, _ := app.LoadSettings(); view.Settings.MaxActiveFiles != 5 {
		t.Fatalf("a refused save changed the settings: %d", view.Settings.MaxActiveFiles)
	}

	pages, err := app.SavePages(map[string]any{"allowed": []string{controllerID}, "settleS": 4})
	if err != nil || !pages.OK || !slices.Equal(pages.Pages.Allowed, []string{controllerID}) || pages.Pages.SettleS != 4 || !pages.Pages.Saved {
		t.Fatalf("pages: %+v, %v", pages, err)
	}
	pages, err = app.SavePages(map[string]any{"allowed": []string{"not-an-id"}})
	if err != nil || pages.OK || len(pages.Details) != 1 || pages.Details[0].Field != "allowed" {
		t.Fatalf("pages refused: %+v, %v", pages, err)
	}
}

func TestPagesActivity(t *testing.T) {
	f := newFakeEngine(t)
	app := &App{link: f.link()}
	got, err := app.PagesActivity()
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("activity %v, %v", got, err)
	}
	if err := app.ClearPagesActivity(); err != nil {
		t.Fatal(err)
	}
}
