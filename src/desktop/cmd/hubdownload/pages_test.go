// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// The window's web view is served by Wails' own asset server, from the embedded pages. Without an
// index.html at their root it answers every page with a 500 and the window stays black (it
// happened in T36), so this serves them the way the app does: the start page, and everything it
// loads or links to (the Review log page too), down to each module's imports.
func TestPagesAreServed(t *testing.T) {
	site, err := pages()
	if err != nil {
		t.Fatal(err)
	}
	h := application.BundledAssetFileServer(site)
	get := func(p string) (int, string) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://wails.localhost"+p, nil))
		body, _ := io.ReadAll(rec.Result().Body)
		return rec.Code, string(body)
	}

	code, page := get("/") // the window's URL
	if code != http.StatusOK || !strings.Contains(page, "<title>HubDownload</title>") || !strings.Contains(page, `<h1 id="title">All Downloads</h1>`) {
		t.Fatalf("GET / = %d:\n%.300s", code, page)
	}

	// Everything the page and its modules load. /wails/ is Wails' runtime, served by Wails itself.
	refs := regexp.MustCompile(`(?:src|href)="([^"#:]+)"`)
	imports := regexp.MustCompile(`(?m)^\s*import\s(?:[^;]*?from\s+)?['"]([^'"]+)['"]`) // also import "./sidebar.js"
	todo := []string{"/icon.png", "/review.html", "/settings.html"}                     // the sidebar's links are made by sidebar.js
	for _, m := range refs.FindAllStringSubmatch(page, -1) {
		todo = append(todo, "/"+strings.TrimPrefix(m[1], "./"))
	}
	seen := map[string]bool{}
	for len(todo) > 0 {
		p := todo[0]
		todo = todo[1:]
		if seen[p] || strings.HasPrefix(p, "/wails/") {
			continue
		}
		seen[p] = true
		code, body := get(p)
		if code != http.StatusOK {
			t.Errorf("GET %s = %d", p, code)
			continue
		}
		if strings.HasSuffix(p, ".html") {
			for _, m := range refs.FindAllStringSubmatch(body, -1) {
				todo = append(todo, path.Join(path.Dir(p), m[1]))
			}
		}
		if strings.HasSuffix(p, ".js") {
			for _, m := range imports.FindAllStringSubmatch(body, -1) {
				next := m[1]
				if !strings.HasPrefix(next, "/") {
					next = path.Join(path.Dir(p), next)
				}
				todo = append(todo, next)
			}
		}
	}
	for _, want := range []string{"/app.js", "/sidebar.js", "/feed.js", "/dom.js", "/status.js", "/downloads.js", "/downloads_view.js", "/columns.js",
		"/table_row.js", "/details.js", "/menu.js", "/lib/downloads.js", "/lib/review.js", "/downloads.css", "/icon.png",
		"/review.html", "/review.js", "/review.css", "/review_rows.js", "/lib/dialog.js", "/lib/list_parser.js",
		"/settings.html", "/settings.js", "/settings.css", "/settings_form.js", "/pages_form.js", "/chrome_link.js"} {
		if !seen[want] {
			t.Errorf("%s was never loaded: the test's crawl is broken", want)
		}
	}
}
