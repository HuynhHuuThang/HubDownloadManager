// SPDX-License-Identifier: GPL-3.0-or-later

package bridge

import (
	"errors"

	"golang.org/x/sys/windows/registry"
)

// ChromeRegistry is Chrome's per-user list of native hosts,
// HKCU\Software\Google\Chrome\NativeMessagingHosts. Per-user needs no administrator rights.
//
// Run from a normal terminal: an MSIX-packaged app (Claude desktop is one) gives the programs it
// starts a private copy of HKCU, which Chrome never reads. A program inside can't tell (it has no
// package identity of its own; checked 2026-11-06), so `hubdl install` says so instead.
func ChromeRegistry() Registry { return hkcu{base: `Software\Google\Chrome\NativeMessagingHosts`} }

type hkcu struct{ base string }

func (h hkcu) Set(name, manifestPath string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, h.base+`\`+name, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue("", manifestPath)
}

func (h hkcu) Get(name string) (string, bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, h.base+`\`+name, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer k.Close()
	v, _, err := k.GetStringValue("")
	// A default value that isn't a string is as good as none: Ensure writes a right one.
	if errors.Is(err, registry.ErrNotExist) || errors.Is(err, registry.ErrUnexpectedType) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

func (h hkcu) Delete(name string) (bool, error) {
	err := registry.DeleteKey(registry.CURRENT_USER, h.base+`\`+name)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (h hkcu) Where(name string) string { return `HKCU\` + h.base + `\` + name }
