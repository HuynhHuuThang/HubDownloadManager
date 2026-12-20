// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/sys/windows/registry"
)

// Start with Windows (spec v2 contract 12, T38): on by default, the app writes its own value in
// HKCU\Software\Microsoft\Windows\CurrentVersion\Run, HubDownload → "<path>\hubdownload.exe"
// --tray, and removes it when unticked in the tray. Nothing else in the registry is touched.

const (
	runKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	runName    = "HubDownload"
	prefsFile  = "app.json" // in the data folder, next to the engine's files
)

// runCommand is the Run value for the program at exe: it starts hidden in the tray.
func runCommand(exe string) string { return `"` + exe + `" --tray` }

// runValue reads and writes the app's one Run value.
type runValue interface {
	get() (value string, ok bool, err error)
	set(value string) error
	remove() error
}

// registryRun is the real Run value, in the signed-in user's registry.
type registryRun struct{}

func (registryRun) get() (string, bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer k.Close()
	v, _, err := k.GetStringValue(runName)
	if errors.Is(err, registry.ErrNotExist) {
		return "", false, nil
	}
	return v, err == nil, err
}

func (registryRun) set(value string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(runName, value)
}

func (registryRun) remove() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.DeleteValue(runName); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

// prefs are the app's own choices, in the data folder's app.json. The engine's settings are the
// engine's; these only concern the app.
type prefs struct {
	StartWithWindows *bool `json:"startWithWindows,omitempty"` // nil: never chosen, so on
	CloseNoticeShown bool  `json:"closeNoticeShown,omitempty"` // the first close's notification went
}

// startup keeps the Run value in step with the user's choice. Safe for concurrent use.
type startup struct {
	path string   // app.json
	exe  string   // this program
	run  runValue // registryRun{} in the real app

	mu sync.Mutex
}

func (s *startup) load() prefs {
	var p prefs
	if data, err := os.ReadFile(s.path); err == nil {
		_ = json.Unmarshal(data, &p) // a broken file is as if never written: the defaults
	}
	return p
}

func (s *startup) save(p prefs) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// Enabled says whether the app starts with Windows: on unless the user unticked it.
func (s *startup) Enabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return enabled(s.load())
}

func enabled(p prefs) bool { return p.StartWithWindows == nil || *p.StartWithWindows }

// Apply makes the Run value match the choice, at every start: written (or rewritten, when the
// program moved) when on, removed when off.
func (s *startup) Apply() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.apply(enabled(s.load()))
}

func (s *startup) apply(on bool) error {
	have, ok, err := s.run.get()
	if err != nil {
		return fmt.Errorf("read the Run value: %w", err)
	}
	if !on {
		if ok {
			if err := s.run.remove(); err != nil {
				return fmt.Errorf("remove the Run value: %w", err)
			}
		}
		return nil
	}
	if want := runCommand(s.exe); !ok || have != want {
		if err := s.run.set(want); err != nil {
			return fmt.Errorf("write the Run value: %w", err)
		}
	}
	return nil
}

// Set is the tray's checkbox: it keeps the choice and applies it.
func (s *startup) Set(on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.apply(on); err != nil {
		return err
	}
	p := s.load()
	p.StartWithWindows = &on
	return s.save(p)
}

// FirstClose says whether this is the first time ever the window is closed (then a notification
// says the app stays in the tray), and remembers that it was.
func (s *startup) FirstClose() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.load()
	if p.CloseNoticeShown {
		return false
	}
	p.CloseNoticeShown = true
	_ = s.save(p) // not saved: it says so again next time, which is better than never
	return true
}
