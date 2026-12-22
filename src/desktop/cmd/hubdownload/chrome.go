// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/bridge"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
)

// findHubdl is the hubdl.exe next to the program at exe, with links resolved. startEngine uses it too.
func findHubdl(exe string) (string, error) {
	hubdl := filepath.Join(filepath.Dir(exe), "hubdl.exe")
	if _, err := os.Stat(hubdl); err != nil {
		return "", errors.New("hubdl.exe isn't next to hubdownload.exe (" + filepath.Dir(exe) + ")")
	}
	if real, err := filepath.EvalSymlinks(hubdl); err == nil {
		hubdl = real
	}
	return hubdl, nil
}

// registerWithChrome makes Chrome know the hubdl.exe next to the app at exe. dirOverride is HUBDL_DIR's value.
func registerWithChrome(exe, dir, dirOverride string, reg bridge.Registry) error {
	if dirOverride != "" {
		return errors.New("HUBDL_DIR is set, so this copy leaves Chrome alone. Run hubdl install to register it.")
	}
	hubdl, err := findHubdl(exe)
	if err != nil {
		return err
	}
	_, err = bridge.Installer{Dir: dir, Exe: hubdl, Registry: reg}.Ensure()
	return err
}

// ChromeLink is what Settings' Chrome section shows.
type ChromeLink struct {
	Connected bool   `json:"connected"`         // a relay is connected to the engine
	Problem   string `json:"problem,omitempty"` // why registering at this start failed
}

// ChromeLink says whether Chrome's relay is connected to the engine, and why registering failed at
// this start, if it did. An engine that doesn't answer counts as not connected.
func (a *App) ChromeLink() ChromeLink {
	out := ChromeLink{Problem: a.chromeProblem}
	a.link.use(func(c *client.Client) error {
		h, err := c.Health()
		out.Connected = err == nil && h.BrowserConnected
		return err
	})
	return out
}
