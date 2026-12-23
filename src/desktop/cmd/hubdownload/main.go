// SPDX-License-Identifier: GPL-3.0-or-later

// Command hubdownload is HubDownload's desktop app (spec v2 contract 12): a window and a tray icon
// over the engine. It is a client of the engine's API, like hubdl; it finds the engine through
// the data folder's api.json and starts `hubdl serve` (hubdl.exe next to this program) when none
// is running. Closing the window hides it; downloads go on. The tray's Exit stops the engine and
// quits.
//
// Built on Wails v3.1.0. Build (from src/desktop/):
//
//	go build -tags production -ldflags "-H windowsgui" -o ../bin/hubdownload.exe ./cmd/hubdownload
package main

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/bridge"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	ver "github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/version"
)

// The window's pages: index.html is the Downloads page. Wails' asset server needs an index.html,
// or it answers every page with an error (pages_test.go). frontend/lib/ is the extension's lib/
// (shared_test.go keeps it the same); frontend/test/ (node tests) stays out of the program.
//
//go:embed frontend/*.html frontend/*.js frontend/*.css frontend/*.png frontend/lib/*.js
var frontend embed.FS

//go:embed frontend/icon.png
var icon []byte

func main() {
	site, err := pages()
	if err != nil {
		log.Fatal(err)
	}
	dir, err := store.DefaultDir()
	if err != nil {
		log.Fatal(err)
	}
	engine := &link{dir: dir, start: func() error { return startEngine(dir) }, wait: 10 * time.Second}
	exe, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	// Start with Windows: the Run value follows the choice (on unless unticked), and the program's
	// place, at every start.
	start := &startup{path: filepath.Join(dir, prefsFile), exe: exe, run: registryRun{}}
	if err := start.Apply(); err != nil {
		log.Printf("start with Windows: %v", err)
	}

	// Chrome: make its registration right at every start, so no terminal step is needed. This runs
	// before application.New on purpose: Wails' single instance makes a second launch exit inside
	// application.New, and that second launch is how the user re-registers ("open the app once").
	service := &App{link: engine}
	if err := registerWithChrome(exe, dir, os.Getenv(store.DirEnv), bridge.ChromeRegistry()); err != nil {
		log.Printf("register with Chrome: %v", err)
		service.chromeProblem = err.Error()
	}

	var window *application.WebviewWindow
	notes := notifications.New()
	app := application.New(application.Options{
		Name:        "HubDownload",
		Description: "HubDownload " + ver.Version,
		Icon:        icon,
		Services:    []application.Service{application.NewService(service), application.NewService(notes)},
		Assets:      application.AssetOptions{Handler: application.BundledAssetFileServer(site)},
		// One app per user: starting it again brings the running one forward (on the page it names,
		// when the engine started it for Chrome's popup), unless it was started only to be running
		// (--tray: Windows at sign-in, or Chrome's relay).
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "io.github.huynhhuuthang.hubdownload",
			OnSecondInstanceLaunch: func(d application.SecondInstanceData) {
				switch {
				case window == nil:
				case pageArg(d.Args) != "":
					openPage(window, pageArg(d.Args))
				case !trayOnly(d.Args):
					show(window)
				}
			},
		},
		Windows: application.WindowsOptions{DisableQuitOnLastWindowClosed: true}, // it lives in the tray
	})

	window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:      "main",
		Title:     "HubDownload",
		Width:     1180,
		Height:    720, // fits a 1366 x 768 screen above the taskbar
		MinWidth:  680,
		MinHeight: 480,
		URL:       startURL(os.Args[1:]), // index.html, the Downloads page, unless --page names another
		Hidden:    trayOnly(os.Args[1:]) && pageArg(os.Args[1:]) == "",
	})
	// Notifications: a click opens the window on the toast's batch.
	send := func(t toast) {
		err := notes.SendNotification(notifications.NotificationOptions{
			ID: fmt.Sprintf("hubdownload-%d", time.Now().UnixNano()), Title: t.Title, Body: t.Body,
			Data: map[string]any{"batch": t.Batch},
		})
		if err != nil {
			log.Printf("notification: %v", err)
		}
	}
	notes.OnNotificationResponse(func(r notifications.NotificationResult) {
		batch, _ := r.Response.UserInfo["batch"].(string)
		openBatch(window, batch)
	})

	// Closing the window hides it: the app keeps running in the tray, like IDM. The first time
	// ever, a notification says so.
	window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		window.Hide()
		e.Cancel()
		if start.FirstClose() {
			go send(closeToast)
		}
	})

	tray := app.SystemTray.New()
	tray.SetIcon(icon)
	tray.SetTooltip("HubDownload")
	menu := app.NewMenu()
	menu.Add("Open HubDownload").OnClick(func(*application.Context) { show(window) })
	menu.AddSeparator()
	menu.Add("Pause all").OnClick(func(*application.Context) { trayAction(app, "Pause all", engine.PauseAll) })
	menu.Add("Resume all").OnClick(func(*application.Context) { trayAction(app, "Resume all", engine.ResumeAll) })
	menu.AddSeparator()
	startItem := menu.AddCheckbox("Start with Windows", start.Enabled())
	startItem.OnClick(func(ctx *application.Context) {
		on := ctx.IsChecked()
		if err := start.Set(on); err != nil {
			startItem.SetChecked(!on)
			app.Dialog.Warning().SetTitle("Start with Windows").SetMessage(err.Error()).Show()
		}
	})
	menu.AddSeparator()
	menu.Add("Exit").OnClick(func(*application.Context) { go exit(app, engine) })
	tray.SetMenu(menu)
	tray.OnClick(func() { show(window) })
	tray.OnDoubleClick(func() { show(window) })

	service.savePath = func(name, kind, pattern string) (string, error) {
		d := app.Dialog.SaveFile().SetFilename(name).AddFilter(kind, pattern).AttachToWindow(window)
		if dl := downloadsDir(); dl != "" {
			d.SetDirectory(dl)
		}
		return d.PromptForSingleSelection()
	}
	service.openPath = func(kind, pattern string) (string, error) {
		d := app.Dialog.OpenFile().AddFilter(kind, pattern).AttachToWindow(window)
		if dl := downloadsDir(); dl != "" {
			d.SetDirectory(dl)
		}
		return d.PromptForSingleSelection()
	}

	go engine.Status() // find or start the engine now, even with the window hidden
	// The engine's events, for the window's page (it can't open the stream itself).
	// The notifications and the tray's speed come from the same events.
	watch := newWatcher(time.Now(), send)
	fwd := &forwarder{link: engine, every: 100 * time.Millisecond, retry: time.Second,
		emit: func(evs []pageEvent) { app.Event.Emit("engine", evs) },
		watch: func(ev pageEvent) {
			if page := showPage(ev); page != "" { // Chrome's popup asked for a page (POST /ui/show)
				openPage(window, page)
				return
			}
			watch.event(ev, time.Now())
		}}
	go fwd.run(context.Background())
	// Every 2 s: the tray's tooltip, and the notifications that waited for their minute.
	go func() {
		shown := ""
		for range time.Tick(2 * time.Second) {
			watch.tick(time.Now())
			if text := tooltip(engine.Status(), watch.speed()); text != shown {
				shown = text
				tray.SetTooltip(text)
			}
		}
	}()

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

// pages is what the window's web view is served: frontend/, as its root.
func pages() (fs.FS, error) { return fs.Sub(frontend, "frontend") }

// show brings the window to the front, from hidden or minimised.
func show(w *application.WebviewWindow) {
	w.Show()
	w.Restore()
	w.Focus()
}

// closeToast is the first close's notification.
var closeToast = toast{Title: "HubDownload is still running",
	Body: "Downloads go on in the background. Open HubDownload from its icon in the tray; Exit is in the icon's menu."}

// startURL is the page the window first loads: the one --page names, or the Downloads page.
func startURL(args []string) string {
	if page := pageArg(args); page != "" {
		return pageURLs[page]
	}
	return "/"
}

// openPage brings the window to the front on page ("downloads" or "review").
func openPage(w *application.WebviewWindow, page string) {
	if u := pageURLs[page]; u != "" {
		w.SetURL(u)
	}
	show(w)
}

// openBatch opens the window on the Downloads page, showing batch (a notification's): the page
// unfolds it, scrolls to it and marks it (#batch=…). A batch that isn't an engine id opens the
// window as it is.
func openBatch(w *application.WebviewWindow, batch string) {
	if batch != "" && engineID.MatchString(batch) {
		w.SetURL(batchURL(batch, time.Now()))
	}
	show(w)
}

// batchURL is the Downloads page on batch. The time makes each click a new address, so clicking
// the same notification twice shows the batch twice.
func batchURL(batch string, now time.Time) string {
	return fmt.Sprintf("/index.html#batch=%s&at=%d", url.QueryEscape(batch), now.UnixMilli())
}

// trayAction runs Pause all or Resume all; only a failure says anything (the window shows the rest).
func trayAction(app *application.App, name string, fn func() (int, error)) {
	if _, err := fn(); err != nil {
		app.Dialog.Warning().SetTitle(name).SetMessage(err.Error()).Show()
	}
}

// exit is the tray's Exit: ask first when downloads are on their way, then stop the engine (they
// save their progress and continue next time) and quit.
func exit(app *application.App, engine *link) {
	quit := func() {
		if err := engine.Stop(8 * time.Second); err != nil {
			app.Dialog.Warning().SetTitle("HubDownload").
				SetMessage(err.Error() + "\n\nThe app closes anyway; the engine may still be running.").Show()
		}
		app.Quit()
	}
	n := engine.Active()
	if n <= 0 { // nothing running, or no engine answers
		quit()
		return
	}
	q := app.Dialog.Question().SetTitle("Exit HubDownload").SetMessage(exitQuestion(n))
	yes := q.AddButton("Exit")
	yes.OnClick(func() { go quit() })
	no := q.AddButton("Keep running")
	q.SetDefaultButton(no).SetCancelButton(no)
	q.Show()
}

// downloadsDir is the user's Downloads folder, where the dialogs open; "" when there is none.
func downloadsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	dl := filepath.Join(home, "Downloads")
	if fi, err := os.Stat(dl); err != nil || !fi.IsDir() {
		return ""
	}
	return dl
}

// startEngine starts `hubdl serve` for dir, from the folder this program is in.
func startEngine(dir string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	hubdl, err := findHubdl(exe)
	if err != nil {
		return err
	}
	return client.StartEngine(hubdl, dir)
}
