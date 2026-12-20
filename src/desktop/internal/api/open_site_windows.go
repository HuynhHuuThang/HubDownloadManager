// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"errors"
	"os"
	"os/exec"

	"golang.org/x/sys/windows/registry"
)

// chromeAppPath is where Windows records chrome.exe's full path, per user or for everyone.
const chromeAppPath = `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\chrome.exe`

// openInChrome opens address in Chrome: a new tab when Chrome is running, else Chrome starts with it (and
// HubDownload's extension with it, which gives the cookies). Chrome, not the default browser: the cookies come
// from Chrome. Started and left alone.
func openInChrome(address string) error {
	chrome, err := findChrome()
	if err != nil {
		return err
	}
	cmd := exec.Command(chrome, address)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() // reap it: a running Chrome takes the tab and this one ends
	return nil
}

func findChrome() (string, error) {
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		k, err := registry.OpenKey(root, chromeAppPath, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		path, _, err := k.GetStringValue("")
		k.Close()
		if err != nil || path == "" {
			continue
		}
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	return "", errors.New("Chrome isn't installed, or Windows doesn't know where it is")
}
