// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// T22: a batch's own settings come back with it, so a client (the review page's download dialog) can check that
// the batch got exactly the settings it sent. Fields it didn't send are the engine's defaults.
func TestBatchSummaryHasItsSettings(t *testing.T) {
	e := newEnv(t, 1)
	sent := map[string]any{
		"maxActiveFiles": 2, "connectionsPerFile": 3, "delayMs": map[string]int{"min": 100, "max": 900},
		"requestsPerMinute": 120, "retries": 5, "folder": e.folder, "cookies": "none", "resolve": "browser",
		"posterClick": true,
	}
	w := e.do("POST", "/v1/batches", map[string]any{
		"list":     map[string]any{"items": []map[string]string{{"url": "https://a.example/v.mp4"}}},
		"settings": sent,
	})
	expectStatus(t, w, 201)
	id := decode[struct {
		BatchID string `json:"batchId"`
	}](t, w).BatchID

	w = e.do("GET", "/v1/batches/"+id, nil)
	expectStatus(t, w, 200)
	got := decode[struct {
		Settings store.BatchSettings `json:"settings"`
	}](t, w).Settings
	want := store.Defaults()
	want.MaxActiveFiles, want.ConnectionsPerFile, want.DelayMs = 2, 3, store.DelayRange{Min: 100, Max: 900}
	want.RequestsPerMinute, want.Retries, want.Folder, want.CategoryFolders = 120, 5, e.folder, false
	want.Cookies, want.Resolve, want.PosterClick = "none", "browser", true
	if got.Settings != want || got.CACert != "" || got.InsecureSkipVerify {
		t.Fatalf("settings\n%+v\nwant\n%+v", got, want)
	}
}
