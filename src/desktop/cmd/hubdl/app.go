// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"fmt"
	"path/filepath"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
)

// How hubdl starts the desktop app (spec v2 contract 12, T39). The app, hubdownload.exe, lives next
// to hubdl.exe. start is client.StartApp; tests record the call instead.

// appStarter is `hubdl serve`'s StartApp: for POST /ui/show with no app connected, the app is
// started with its window on page.
func appStarter(exe string, start func(app string, args ...string) error) func(page string) error {
	return func(page string) error {
		app, ok := client.AppNextTo(exe)
		if !ok {
			return fmt.Errorf("%s isn't next to hubdl.exe (%s)", client.AppFile, filepath.Dir(exe))
		}
		return start(app, "--page="+page)
	}
}

// relayStarter is how Chrome's relay starts HubDownload when Chrome needs the engine and none is
// running: the app, in the tray, which starts the engine (so its tray icon, notifications and Exit
// are there whenever downloads run). Without the app next to hubdl.exe, or when it can't be
// started, the bare engine, as in v1.
func relayStarter(exe, dir string, startApp func(app string, args ...string) error, startEngine func(exe, dir string) error) func() error {
	return func() error {
		if app, ok := client.AppNextTo(exe); ok {
			if err := startApp(app, "--tray"); err == nil {
				return nil
			}
		}
		return startEngine(exe, dir)
	}
}
