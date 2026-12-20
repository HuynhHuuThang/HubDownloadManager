// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
)

// starts records what would have been started.
type starts struct{ calls [][]string }

func (s *starts) app(fail error) func(string, ...string) error {
	return func(app string, args ...string) error {
		s.calls = append(s.calls, append([]string{"app", app}, args...))
		return fail
	}
}

func (s *starts) engine(exe, dir string) error {
	s.calls = append(s.calls, []string{"engine", exe, dir})
	return nil
}

// binDir is a folder with hubdl.exe, and the app next to it when withApp.
func binDir(t *testing.T, withApp bool) (hubdl, app string) {
	t.Helper()
	dir := t.TempDir()
	hubdl, app = filepath.Join(dir, "hubdl.exe"), filepath.Join(dir, client.AppFile)
	if err := os.WriteFile(hubdl, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if withApp {
		if err := os.WriteFile(app, nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return hubdl, app
}

// POST /ui/show with no app connected: serve starts hubdownload.exe from its own folder, on the page.
func TestAppStarter(t *testing.T) {
	hubdl, app := binDir(t, true)
	var s starts
	if err := appStarter(hubdl, s.app(nil))("review"); err != nil {
		t.Fatal(err)
	}
	if want := [][]string{{"app", app, "--page=review"}}; !reflect.DeepEqual(s.calls, want) {
		t.Fatalf("started %v, want %v", s.calls, want)
	}

	alone, _ := binDir(t, false)
	err := appStarter(alone, s.app(nil))("downloads")
	if err == nil || !strings.Contains(err.Error(), "hubdownload.exe isn't next to hubdl.exe") {
		t.Fatalf("without the app: %v", err)
	}
	if len(s.calls) != 1 {
		t.Fatalf("started %v", s.calls)
	}
}

// When Chrome needs the engine and none runs, the relay starts the app in the tray (it starts the
// engine); without the app, or when it can't start, the bare engine (T39).
func TestRelayStarter(t *testing.T) {
	hubdl, app := binDir(t, true)
	var s starts
	if err := relayStarter(hubdl, "D:\\data", s.app(nil), s.engine)(); err != nil {
		t.Fatal(err)
	}
	if want := [][]string{{"app", app, "--tray"}}; !reflect.DeepEqual(s.calls, want) {
		t.Fatalf("started %v, want %v", s.calls, want)
	}

	s = starts{}
	if err := relayStarter(hubdl, "D:\\data", s.app(errors.New("access denied")), s.engine)(); err != nil {
		t.Fatal(err)
	}
	if want := [][]string{{"app", app, "--tray"}, {"engine", hubdl, "D:\\data"}}; !reflect.DeepEqual(s.calls, want) {
		t.Fatalf("app refused: started %v, want %v", s.calls, want)
	}

	alone, _ := binDir(t, false)
	s = starts{}
	if err := relayStarter(alone, "D:\\data", s.app(nil), s.engine)(); err != nil {
		t.Fatal(err)
	}
	if want := [][]string{{"engine", alone, "D:\\data"}}; !reflect.DeepEqual(s.calls, want) {
		t.Fatalf("no app: started %v, want %v", s.calls, want)
	}
}
