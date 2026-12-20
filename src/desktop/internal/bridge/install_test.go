// SPDX-License-Identifier: GPL-3.0-or-later

package bridge

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/pages"
)

// fakeRegistry stands in for HKCU: tests never write the real registry.
type fakeRegistry struct {
	keys   map[string]string
	setErr error
}

func (f *fakeRegistry) Set(name, value string) error {
	if f.setErr != nil {
		return f.setErr
	}
	f.keys[name] = value
	return nil
}

func (f *fakeRegistry) Delete(name string) (bool, error) {
	_, ok := f.keys[name]
	delete(f.keys, name)
	return ok, nil
}

func (f *fakeRegistry) Where(name string) string { return `HKCU\Fake\` + name }

const (
	idA = "abcdefghijklmnopabcdefghijklmnop"
	idB = "ponmlkjihgfedcbaponmlkjihgfedcba"
)

func setup(t *testing.T) (Installer, *fakeRegistry) {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(t.TempDir(), "hubdl.exe")
	os.WriteFile(exe, []byte("MZ"), 0o755)
	reg := &fakeRegistry{keys: map[string]string{}}
	return Installer{Dir: dir, Exe: exe, Registry: reg}, reg
}

func TestInstallWritesTheManifestAndKey(t *testing.T) {
	in, reg := setup(t)
	path, err := in.Install([]string{idA, idB})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(in.Dir, HostName+".json"); path != want {
		t.Fatalf("manifest at %s, want %s", path, want)
	}
	if reg.keys[HostName] != path {
		t.Fatalf("registry %v, want %s -> %s", reg.keys, HostName, path)
	}
	data, _ := os.ReadFile(path)
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("manifest isn't JSON: %v\n%s", err, data)
	}
	want := Manifest{Name: HostName, Description: m.Description, Path: in.Exe, Type: "stdio",
		AllowedOrigins: []string{"chrome-extension://" + idA + "/", "chrome-extension://" + idB + "/"}}
	if m.Name != want.Name || m.Path != want.Path || m.Type != want.Type ||
		strings.Join(m.AllowedOrigins, " ") != strings.Join(want.AllowedOrigins, " ") || m.Description == "" {
		t.Fatalf("manifest %+v, want %+v", m, want)
	}

	// Installing again replaces both, with the new id list.
	if _, err := in.Install([]string{idB}); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	json.Unmarshal(data, &m)
	if len(m.AllowedOrigins) != 1 || m.AllowedOrigins[0] != "chrome-extension://"+idB+"/" {
		t.Fatalf("after reinstalling: %v", m.AllowedOrigins)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(in.Dir, "*.tmp")); len(leftovers) > 0 {
		t.Fatalf("temp files left: %v", leftovers)
	}
}

func TestInstallRefuses(t *testing.T) {
	in, reg := setup(t)
	for name, ids := range map[string][]string{
		"no id":           nil,
		"too short":       {"abc"},
		"letter after p":  {"abcdefghijklmnopabcdefghijklmnoz"},
		"capital letters": {"ABCDEFGHIJKLMNOPABCDEFGHIJKLMNOP"},
		"an origin":       {"chrome-extension://" + idA + "/"},
		"one bad of two":  {idA, "nope"},
	} {
		if _, err := in.Install(ids); err == nil {
			t.Errorf("%s: installed", name)
		}
	}

	for name, exe := range map[string]string{
		"relative": "hubdl.exe",
		"missing":  filepath.Join(t.TempDir(), "gone.exe"),
		"go run":   filepath.Join(t.TempDir(), "go-build123", "b001", "exe", "hubdl.exe"),
		"a folder": t.TempDir(),
	} {
		bad := in
		bad.Exe = exe
		if name == "go run" {
			os.MkdirAll(filepath.Dir(exe), 0o755)
			os.WriteFile(exe, []byte("MZ"), 0o755)
		}
		if _, err := bad.Install([]string{idA}); err == nil {
			t.Errorf("exe %s (%s): installed", name, exe)
		}
	}
	if len(reg.keys) != 0 {
		t.Fatalf("a refused install wrote the registry: %v", reg.keys)
	}
	if files, _ := os.ReadDir(in.Dir); len(files) != 0 {
		t.Fatalf("a refused install wrote files: %v", files)
	}
}

// When the registry write fails, the manifest doesn't stay behind half-installed.
func TestInstallCleansUpWhenTheRegistryFails(t *testing.T) {
	in, reg := setup(t)
	reg.setErr = errors.New("access denied")
	if _, err := in.Install([]string{idA}); err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("Install: %v", err)
	}
	if _, err := os.Stat(filepath.Join(in.Dir, HostName+".json")); !os.IsNotExist(err) {
		t.Fatalf("manifest left behind: %v", err)
	}
}

func TestUninstall(t *testing.T) {
	in, reg := setup(t)
	reg.keys["com.hubdownload.host"] = `D:\poc\com.hubdownload.host.json` // the POC's: not ours to remove
	path, _ := in.Install([]string{idA})
	removed, err := in.Uninstall()
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 2 || !strings.Contains(removed[0], HostName) || removed[1] != path {
		t.Fatalf("removed %q", removed)
	}
	if _, ok := reg.keys[HostName]; ok || reg.keys["com.hubdownload.host"] == "" {
		t.Fatalf("registry after uninstall: %v", reg.keys)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("manifest still there: %v", err)
	}
	// Nothing left to remove is fine.
	if removed, err := in.Uninstall(); err != nil || len(removed) != 0 {
		t.Fatalf("second uninstall: %q, %v", removed, err)
	}
}

// The app shows the extension IDs the relay is installed for, read by package pages from the
// manifest Install writes: the two names must agree.
func TestPagesReadsTheManifestInstallWrites(t *testing.T) {
	if pages.RelayManifest != HostName+".json" {
		t.Fatalf("pages.RelayManifest %q isn't %q", pages.RelayManifest, HostName+".json")
	}
}
