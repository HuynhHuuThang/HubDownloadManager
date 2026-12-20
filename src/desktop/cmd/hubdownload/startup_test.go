// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// fakeRun stands in for the registry's Run value: tests never touch the real one.
type fakeRun struct {
	value  string
	ok     bool
	writes int
	fail   error
}

func (f *fakeRun) get() (string, bool, error) { return f.value, f.ok, nil }
func (f *fakeRun) set(v string) error {
	if f.fail != nil {
		return f.fail
	}
	f.value, f.ok = v, true
	f.writes++
	return nil
}
func (f *fakeRun) remove() error {
	if f.fail != nil {
		return f.fail
	}
	f.value, f.ok = "", false
	f.writes++
	return nil
}

const exe = `C:\Program Files\HubDownload\hubdownload.exe`

func newStartup(t *testing.T, run *fakeRun) *startup {
	return &startup{path: filepath.Join(t.TempDir(), prefsFile), exe: exe, run: run}
}

// The app's own value, under the user's Run key, starting it hidden in the tray.
func TestRunValue(t *testing.T) {
	if runKeyPath != `Software\Microsoft\Windows\CurrentVersion\Run` || runName != "HubDownload" {
		t.Fatalf("Run value at %s\\%s", runKeyPath, runName)
	}
	if got := runCommand(exe); got != `"C:\Program Files\HubDownload\hubdownload.exe" --tray` {
		t.Fatalf("runCommand = %s", got)
	}
}

// On by default: the first start writes the value; later starts leave a right one alone and
// rewrite it when the program moved.
func TestStartWithWindowsIsOnByDefault(t *testing.T) {
	run := &fakeRun{}
	s := newStartup(t, run)
	if !s.Enabled() {
		t.Fatal("not on by default")
	}
	if err := s.Apply(); err != nil || run.value != runCommand(exe) || run.writes != 1 {
		t.Fatalf("Apply: %v, value %q, %d writes", err, run.value, run.writes)
	}
	if err := s.Apply(); err != nil || run.writes != 1 {
		t.Fatalf("Apply again: %v, %d writes", err, run.writes)
	}
	moved := &startup{path: s.path, exe: `D:\Apps\hubdownload.exe`, run: run}
	if err := moved.Apply(); err != nil || run.value != `"D:\Apps\hubdownload.exe" --tray` {
		t.Fatalf("after a move: %v, %q", err, run.value)
	}
}

// Unticked, the value goes and stays gone at the next start; ticked, it comes back.
func TestStartWithWindowsUnticked(t *testing.T) {
	run := &fakeRun{}
	s := newStartup(t, run)
	if err := s.Apply(); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(false); err != nil || run.ok {
		t.Fatalf("Set(false): %v, value there: %v", err, run.ok)
	}
	next := &startup{path: s.path, exe: exe, run: run} // the next start
	if next.Enabled() {
		t.Fatal("the choice wasn't kept")
	}
	if err := next.Apply(); err != nil || run.ok {
		t.Fatalf("the next start wrote it back: %v, %q", err, run.value)
	}
	// Someone (an older build) put it back: a start with the box unticked removes it.
	run.value, run.ok = runCommand(exe), true
	if err := next.Apply(); err != nil || run.ok {
		t.Fatalf("not removed: %v", err)
	}
	if err := next.Set(true); err != nil || !run.ok || run.value != runCommand(exe) || !next.Enabled() {
		t.Fatalf("Set(true): %v, %q", err, run.value)
	}
}

// A registry that refuses: the error says so, and the choice isn't kept, so the tray's box goes
// back to what is true.
func TestStartWithWindowsRefused(t *testing.T) {
	run := &fakeRun{value: runCommand(exe), ok: true, fail: errors.New("access denied")}
	s := newStartup(t, run)
	if err := s.Set(false); err == nil {
		t.Fatal("no error")
	}
	if !s.Enabled() || !run.ok {
		t.Fatal("a refused choice was kept")
	}
	run.ok = false // the value isn't there, and writing it is refused
	if err := s.Apply(); err == nil {
		t.Fatal("Apply: no error")
	}
}

// A broken app.json is as if never written.
func TestPrefsBrokenFile(t *testing.T) {
	s := newStartup(t, &fakeRun{})
	if err := os.WriteFile(s.path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !s.Enabled() {
		t.Fatal("a broken file turned it off")
	}
	if err := s.Set(false); err != nil || s.Enabled() {
		t.Fatalf("Set(false) over a broken file: %v", err)
	}
}

// The first close ever says the app stays in the tray; never again, even after a restart.
func TestFirstClose(t *testing.T) {
	s := newStartup(t, &fakeRun{})
	if !s.FirstClose() {
		t.Fatal("the first close said nothing")
	}
	if s.FirstClose() {
		t.Fatal("the second close said it again")
	}
	if (&startup{path: s.path, exe: exe, run: &fakeRun{}}).FirstClose() {
		t.Fatal("said again after a restart")
	}
	// Ticking Start with Windows keeps it said.
	if err := s.Set(true); err != nil || s.FirstClose() {
		t.Fatalf("Set lost it: %v", err)
	}
}
