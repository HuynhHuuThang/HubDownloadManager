// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	ver "github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/version"
)

// App is the service the window's page calls (wails.Call.ByName("main.App.Status")). Every
// exported method here is callable from the page, so it stays small: the page never gets the
// engine's token, and the engine refuses requests with an Origin anyway (contract 4), so the page
// reaches the engine only through these methods.
type App struct {
	link *link
	// chromeProblem is why registering with Chrome failed at this start; "" when it worked.
	chromeProblem string
	// savePath asks where to save a file, suggesting name, of a kind ("CSV report") and pattern
	// ("*.csv"): the path, or "" when canceled. openPath asks for a file to open. Both are set
	// once the window exists (dialogs over it).
	savePath func(name, kind, pattern string) (string, error)
	openPath func(kind, pattern string) (string, error)
}

// Status is the status line: is the engine connected, its version, how many downloads are on
// their way.
func (a *App) Status() Status { return a.link.Status() }

// About is the app's version and the git commit it was built from, for the status line's right
// end: which code is running.
func (a *App) About() ver.Build { return ver.Get() }

// pageArg is the page the app was asked to open on: --page=downloads, review or settings (the engine
// starts it so for POST /ui/show). "" for none, or for any other page.
func pageArg(args []string) string {
	for _, a := range args {
		if page, ok := strings.CutPrefix(a, "--page="); ok && pageURLs[page] != "" {
			return page
		}
	}
	return ""
}

// pageURLs are the window's pages by name, as /ui/show names them.
var pageURLs = map[string]string{"downloads": "/index.html", "review": "/review.html", "settings": "/settings.html"}

// showPage reads a `show` event (POST /ui/show, for a connected app): the page it names, or "".
func showPage(ev pageEvent) string {
	if ev.Name != "show" {
		return ""
	}
	var s struct {
		Page string `json:"page"`
	}
	if json.Unmarshal(ev.Data, &s) != nil || pageURLs[s.Page] == "" {
		return ""
	}
	return s.Page
}

// trayOnly reports whether the app was started with --tray (by Windows at sign-in): it then starts
// in the tray, without opening its window.
func trayOnly(args []string) bool {
	return slices.Contains(args, "--tray") || slices.Contains(args, "-tray")
}

// exitQuestion is what Exit asks when downloads are still on their way.
func exitQuestion(active int) string {
	what := "1 download is"
	if active != 1 {
		what = fmt.Sprintf("%d downloads are", active)
	}
	return what + " still on the way. Exit stops the engine too; they continue from where they" +
		" stopped the next time HubDownload starts.\n\nExit anyway?"
}
