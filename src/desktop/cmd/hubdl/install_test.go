// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/bridge"
)

// memRegistry stands in for HKCU: no test writes the real registry (the user runs install).
type memRegistry map[string]string

func (m memRegistry) Set(name, path string) error { m[name] = path; return nil }
func (m memRegistry) Get(name string) (string, bool, error) {
	v, ok := m[name]
	return v, ok, nil
}
func (m memRegistry) Delete(name string) (bool, error) {
	_, ok := m[name]
	delete(m, name)
	return ok, nil
}
func (m memRegistry) Where(name string) string { return `HKCU\Test\` + name }

func testInstallEnv(t *testing.T) (installEnv, memRegistry, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "hubdl.exe")
	os.WriteFile(exe, []byte("MZ"), 0o755)
	reg := memRegistry{}
	var out, errOut bytes.Buffer
	return installEnv{dir: t.TempDir(), exe: exe, reg: reg, stdout: &out, stderr: &errOut}, reg, &out, &errOut
}

const testID = "abcdefghijklmnopabcdefghijklmnop"

func TestInstallCommand(t *testing.T) {
	env, reg, out, errOut := testInstallEnv(t)
	other := strings.Repeat("p", 32)
	if code := install(env, []string{"--extension-id", testID + "," + other}); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	manifest := filepath.Join(env.dir, bridge.HostName+".json")
	if reg[bridge.HostName] != manifest {
		t.Fatalf("registry %v", reg)
	}
	var m bridge.Manifest
	data, _ := os.ReadFile(manifest)
	if json.Unmarshal(data, &m) != nil || m.Path != env.exe || len(m.AllowedOrigins) != 2 {
		t.Fatalf("manifest %s", data)
	}
	for _, want := range []string{env.exe, manifest, `HKCU\Test\` + bridge.HostName, "chrome-extension://" + testID + "/", "Start menu"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	const note = "Opening the HubDownload app registers it again, and so does Windows starting it at sign-in while Start with Windows is on."
	out.Reset()
	if code := uninstall(env, nil); code != 0 || !strings.Contains(out.String(), "Removed "+manifest) || len(reg) != 0 {
		t.Fatalf("uninstall: exit %d, registry %v\n%s", code, reg, out)
	}
	if !strings.Contains(out.String(), note) {
		t.Errorf("uninstall output lacks %q:\n%s", note, out)
	}
	out.Reset()
	if code := uninstall(env, nil); code != 0 || !strings.Contains(out.String(), "Nothing to remove") {
		t.Fatalf("second uninstall: exit %d\n%s", code, out)
	}
	if strings.Contains(out.String(), note) {
		t.Errorf("uninstall that removed nothing still says %q:\n%s", note, out)
	}
}

// Without --extension-id the relay is registered for the Media Sniffer's fixed id.
func TestInstallCommandDefaultID(t *testing.T) {
	env, reg, out, errOut := testInstallEnv(t)
	if code := install(env, nil); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	manifest := filepath.Join(env.dir, bridge.HostName+".json")
	if reg[bridge.HostName] != manifest {
		t.Fatalf("registry %v", reg)
	}
	var m bridge.Manifest
	data, _ := os.ReadFile(manifest)
	want := "chrome-extension://" + bridge.MediaSnifferID + "/"
	if json.Unmarshal(data, &m) != nil || len(m.AllowedOrigins) != 1 || m.AllowedOrigins[0] != want {
		t.Fatalf("manifest %s", data)
	}
	if !strings.Contains(out.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
}

func TestInstallCommandLineErrors(t *testing.T) {
	for _, args := range [][]string{{"--extension-id"}, {"--extension-id", ""}, {"--extension-id", " , "}, {testID}, {"--extension-id", testID, "extra"}, {"--browser", "edge"}} {
		env, reg, _, _ := testInstallEnv(t)
		if code := install(env, args); code != 2 || len(reg) != 0 {
			t.Errorf("install %q: exit %d, registry %v; want 2 and nothing written", args, code, reg)
		}
	}
	env, reg, _, errOut := testInstallEnv(t)
	if code := install(env, []string{"--extension-id", "not-an-id"}); code != 1 || len(reg) != 0 || !strings.Contains(errOut.String(), "chrome://extensions") {
		t.Fatalf("bad id: exit %d, registry %v, %s", code, reg, errOut)
	}
	if code := uninstall(env, []string{"x"}); code != 2 {
		t.Fatalf("uninstall x: exit %d", code)
	}
}

// What Chrome actually runs: hubdl.exe chrome-extension://<id>/ --parent-window=0.
func TestChromeOrigin(t *testing.T) {
	if o, ok := chromeOrigin([]string{"chrome-extension://" + testID + "/", "--parent-window=0"}); !ok || !strings.Contains(o, testID) {
		t.Fatalf("Chrome's command line: %q %v", o, ok)
	}
	for _, args := range [][]string{nil, {"native-host"}, {"add", "chrome-extension://x/"}} {
		if _, ok := chromeOrigin(args); ok {
			t.Errorf("%q taken for Chrome", args)
		}
	}
}
