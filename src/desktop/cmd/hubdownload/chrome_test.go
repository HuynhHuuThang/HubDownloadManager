// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/bridge"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
)

// fakeRegistry is bridge.Registry in memory: the tests never write the real one.
type fakeRegistry struct {
	keys  map[string]string
	calls int
}

func (r *fakeRegistry) Set(name, path string) error {
	r.calls++
	if r.keys == nil {
		r.keys = map[string]string{}
	}
	r.keys[name] = path
	return nil
}

func (r *fakeRegistry) Get(name string) (string, bool, error) {
	r.calls++
	p, ok := r.keys[name]
	return p, ok, nil
}

func (r *fakeRegistry) Delete(name string) (bool, error) {
	r.calls++
	_, ok := r.keys[name]
	delete(r.keys, name)
	return ok, nil
}

func (r *fakeRegistry) Where(name string) string { return "fake:" + name }

func realPath(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRegisterWithChrome(t *testing.T) {
	app, dir := t.TempDir(), t.TempDir()
	exe := filepath.Join(app, "hubdownload.exe")
	hubdl := filepath.Join(app, "hubdl.exe")
	if err := os.WriteFile(hubdl, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := &fakeRegistry{}
	if err := registerWithChrome(exe, dir, "", reg); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(dir, bridge.HostName+".json")
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var m bridge.Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if realPath(t, m.Path) != realPath(t, hubdl) {
		t.Errorf("manifest path = %q, want %q", m.Path, hubdl)
	}
	if got := reg.keys[bridge.HostName]; got != manifest {
		t.Errorf("registry points at %q, want %q", got, manifest)
	}
}

func TestRegisterWithoutHubdl(t *testing.T) {
	app, dir := t.TempDir(), t.TempDir()
	manifest := filepath.Join(dir, bridge.HostName+".json")
	if err := os.WriteFile(manifest, []byte("earlier"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := &fakeRegistry{keys: map[string]string{bridge.HostName: "earlier-key"}}
	err := registerWithChrome(filepath.Join(app, "hubdownload.exe"), dir, "", reg)
	if err == nil || !strings.Contains(err.Error(), "hubdl.exe isn't next to hubdownload.exe") {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(manifest); string(b) != "earlier" {
		t.Errorf("manifest changed to %q", b)
	}
	if reg.keys[bridge.HostName] != "earlier-key" {
		t.Errorf("key changed to %q", reg.keys[bridge.HostName])
	}
}

func TestRegisterLeavesChromeAloneInAnotherDataFolder(t *testing.T) {
	app, dir := t.TempDir(), filepath.Join(t.TempDir(), "data")
	os.WriteFile(filepath.Join(app, "hubdl.exe"), []byte("x"), 0o644)
	reg := &fakeRegistry{}
	err := registerWithChrome(filepath.Join(app, "hubdownload.exe"), dir, `D:\other`, reg)
	if err == nil || !strings.Contains(err.Error(), "HUBDL_DIR") {
		t.Fatalf("err = %v", err)
	}
	if reg.calls != 0 {
		t.Errorf("the registry got %d calls", reg.calls)
	}
	if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
		t.Errorf("dir was touched: %v", statErr)
	}
}

func TestChromeLinkFollowsChrome(t *testing.T) {
	f := newFakeEngine(t)
	a := &App{link: f.link()}
	if got := a.ChromeLink(); got.Connected || got.Problem != "" {
		t.Fatalf("before Chrome: %+v", got)
	}
	c, err := client.Connect(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	chromeAnswers(t, c, nil, nil)
	waitFor(t, func() bool { return a.ChromeLink().Connected })

	b := &App{link: f.link(), chromeProblem: "access denied"}
	if got := b.ChromeLink(); !got.Connected || got.Problem != "access denied" {
		t.Errorf("connected with a problem: %+v", got)
	}
	f2 := newFakeEngine(t)
	d := &App{link: f2.link(), chromeProblem: "access denied"}
	if got := d.ChromeLink(); got.Connected || got.Problem != "access denied" {
		t.Errorf("not connected with a problem: %+v", got)
	}
}
