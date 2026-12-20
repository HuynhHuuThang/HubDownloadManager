// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/pages"
)

const ctrlA = "abcdefghijklmnopabcdefghijklmnop"

// Spec contract 15.5: the app's Settings page reads and saves the Pagination Controller's
// settings; GET says whether they were ever saved, and which extension the relay is installed for.
func TestPagesSettingsRoutes(t *testing.T) {
	e := newEnv(t, 1)
	got := decode[pagesReply](t, e.do("GET", "/v1/pages/settings", nil))
	if got.Saved || got.SettleS != pages.SettleDefault || got.Allowed == nil || len(got.Allowed) != 0 || got.Receivers == nil {
		t.Fatalf("before any save: %+v", got)
	}

	got = decode[pagesReply](t, e.do("PUT", "/v1/pages/settings", map[string]any{"allowed": []string{ctrlA, ctrlA}, "settleS": 5}))
	if !got.Saved || !slices.Equal(got.Allowed, []string{ctrlA}) || got.SettleS != 5 {
		t.Fatalf("after PUT: %+v", got)
	}

	reply := expectError(t, e.do("PUT", "/v1/pages/settings", map[string]any{"allowed": []string{"nope"}, "settleS": 99}), 400, "invalid_settings")
	if len(reply.Error.Details) != 2 {
		t.Fatalf("details %+v", reply.Error.Details)
	}
	expectError(t, e.do("PUT", "/v1/pages/settings", map[string]any{"wait": 1}), 400, "invalid_settings")
	if got := decode[pagesReply](t, e.do("GET", "/v1/pages/settings", nil)); got.SettleS != 5 || len(got.Allowed) != 1 {
		t.Fatalf("a refused PUT changed them: %+v", got)
	}

	os.WriteFile(filepath.Join(e.data, pages.RelayManifest), []byte(`{"allowed_origins":["chrome-extension://`+ctrlA+`/"]}`), 0o600)
	if got := decode[pagesReply](t, e.do("GET", "/v1/pages/settings", nil)); !slices.Equal(got.Receivers, []string{ctrlA}) {
		t.Fatalf("receivers %v", got.Receivers)
	}
	expectError(t, e.do("POST", "/v1/pages/settings", nil), 405, "method_not_allowed")
}

func TestPagesActivityRoutes(t *testing.T) {
	e := newEnv(t, 1)
	if got := decode[[]pages.Note](t, e.do("GET", "/v1/pages/activity", nil)); len(got) != 0 {
		t.Fatalf("activity %v", got)
	}
	expectStatus(t, e.do("POST", "/v1/pages/activity", map[string]any{"at": 1, "dir": "in", "type": "hello", "result": "ok"}), 204)
	expectStatus(t, e.do("POST", "/v1/pages/activity", []map[string]any{{"at": 2, "dir": "out", "type": "done"}}), 204)
	expectError(t, e.do("POST", "/v1/pages/activity", map[string]any{"at": 3, "dir": "up"}), 400, "invalid_request")
	got := decode[[]pages.Note](t, e.do("GET", "/v1/pages/activity", nil))
	if len(got) != 2 || got[0].Type != "hello" || got[1].Dir != "out" {
		t.Fatalf("activity %+v", got)
	}
	expectStatus(t, e.do("DELETE", "/v1/pages/activity", nil), 204)
	if got := decode[[]pages.Note](t, e.do("GET", "/v1/pages/activity", nil)); len(got) != 0 {
		t.Fatalf("after clear %v", got)
	}
}

func TestPagesRoutesWithoutABook(t *testing.T) {
	e := newEnv(t, 1)
	e.api = New(e.sched, Config{Token: testToken, Port: testPort, Version: "test"})
	expectError(t, e.do("GET", "/v1/pages/settings", nil), 501, "not_supported")
	expectError(t, e.do("GET", "/v1/pages/activity", nil), 501, "not_supported")
}
