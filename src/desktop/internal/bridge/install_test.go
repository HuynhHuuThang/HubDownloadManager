// SPDX-License-Identifier: GPL-3.0-or-later

package bridge

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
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
	sets   int
}

func (f *fakeRegistry) Set(name, value string) error {
	if f.setErr != nil {
		return f.setErr
	}
	f.sets++
	f.keys[name] = value
	return nil
}

func (f *fakeRegistry) Get(name string) (string, bool, error) {
	v, ok := f.keys[name]
	return v, ok, nil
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

func manifestPath(in Installer) string { return filepath.Join(in.Dir, HostName+".json") }

func readManifest(t *testing.T, in Installer) Manifest {
	t.Helper()
	data, err := os.ReadFile(manifestPath(in))
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("manifest isn't JSON: %v\n%s", err, data)
	}
	return m
}

func origin(id string) string { return "chrome-extension://" + id + "/" }

// MediaSnifferID is the id Chrome derives from the extension's manifest key: the first 32 hex
// digits of the key's SHA-256, with 0-f written as a-p.
func TestMediaSnifferIDMatchesItsKey(t *testing.T) {
	data, err := os.ReadFile("../../../extensions/media_sniffer/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	der, err := base64.StdEncoding.DecodeString(m.Key)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(der)
	hexed := hex.EncodeToString(sum[:])[:32]
	id := make([]byte, 32)
	for i := range id {
		d := hexed[i]
		if d >= 'a' {
			d = d - 'a' + 10
		} else {
			d -= '0'
		}
		id[i] = 'a' + d
	}
	if string(id) != MediaSnifferID {
		t.Fatalf("key gives %s, MediaSnifferID is %s", id, MediaSnifferID)
	}
}

func TestEnsureRegistersFromNothing(t *testing.T) {
	in, reg := setup(t)
	changed, err := in.Ensure()
	if err != nil || !changed {
		t.Fatalf("Ensure: %v, %v", changed, err)
	}
	if reg.keys[HostName] != manifestPath(in) {
		t.Fatalf("registry %v", reg.keys)
	}
	m := readManifest(t, in)
	if m.Path != in.Exe || strings.Join(m.AllowedOrigins, " ") != origin(MediaSnifferID) {
		t.Fatalf("manifest %+v", m)
	}
}

func TestEnsureLeavesARightRegistrationAlone(t *testing.T) {
	in, reg := setup(t)
	if _, err := in.Ensure(); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(manifestPath(in))
	fi, _ := os.Stat(manifestPath(in))
	changed, err := in.Ensure()
	if err != nil || changed {
		t.Fatalf("second Ensure: %v, %v", changed, err)
	}
	after, _ := os.ReadFile(manifestPath(in))
	fi2, _ := os.Stat(manifestPath(in))
	if reg.sets != 1 || !bytes.Equal(before, after) || !fi.ModTime().Equal(fi2.ModTime()) {
		t.Fatalf("a right registration was rewritten: sets %d", reg.sets)
	}
}

func TestEnsureRepairs(t *testing.T) {
	for name, damage := range map[string]func(in Installer, reg *fakeRegistry){
		"key gone":        func(in Installer, reg *fakeRegistry) { delete(reg.keys, HostName) },
		"key elsewhere":   func(in Installer, reg *fakeRegistry) { reg.keys[HostName] = `C:\other\x.json` },
		"manifest gone":   func(in Installer, reg *fakeRegistry) { os.Remove(manifestPath(in)) },
		"another exe":     func(in Installer, reg *fakeRegistry) { rewriteManifestPath(t, in, `C:\old\hubdl.exe`) },
		"broken manifest": func(in Installer, reg *fakeRegistry) { os.WriteFile(manifestPath(in), []byte("{broken"), 0o600) },
		"empty manifest":  func(in Installer, reg *fakeRegistry) { os.WriteFile(manifestPath(in), nil, 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			in, reg := setup(t)
			if _, err := in.Ensure(); err != nil {
				t.Fatal(err)
			}
			damage(in, reg)
			changed, err := in.Ensure()
			if err != nil || !changed {
				t.Fatalf("Ensure: %v, %v", changed, err)
			}
			m := readManifest(t, in)
			if reg.keys[HostName] != manifestPath(in) || m.Path != in.Exe ||
				strings.Join(m.AllowedOrigins, " ") != origin(MediaSnifferID) {
				t.Fatalf("not repaired: %v %+v", reg.keys, m)
			}
			if again, err := in.Ensure(); err != nil || again {
				t.Fatalf("after repair: %v, %v", again, err)
			}
		})
	}
}

func rewriteManifestPath(t *testing.T, in Installer, path string) {
	t.Helper()
	m := readManifest(t, in)
	m.Path = path
	data, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(manifestPath(in), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureKeepsOtherIDs(t *testing.T) {
	in, _ := setup(t)
	if _, err := in.Install([]string{idA, idB}); err != nil {
		t.Fatal(err)
	}
	m := readManifest(t, in)
	m.AllowedOrigins = append(m.AllowedOrigins, "chrome-extension://nope/")
	data, _ := json.MarshalIndent(m, "", "  ")
	os.WriteFile(manifestPath(in), data, 0o600)

	if changed, err := in.Ensure(); err != nil || !changed {
		t.Fatalf("Ensure: %v, %v", changed, err)
	}
	got := strings.Join(readManifest(t, in).AllowedOrigins, " ")
	if want := origin(idA) + " " + origin(idB) + " " + origin(MediaSnifferID); got != want {
		t.Fatalf("origins %q, want %q", got, want)
	}
}

func TestEnsureKeepsTheOldOneWhenRefused(t *testing.T) {
	in, reg := setup(t)
	if _, err := in.Install([]string{idA}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(manifestPath(in))
	// The key is gone too, so Ensure has to write the registry as well as the file.
	delete(reg.keys, HostName)
	reg.setErr = errors.New("access denied")
	newExe := filepath.Join(t.TempDir(), "hubdl.exe")
	os.WriteFile(newExe, []byte("MZ"), 0o755)
	in.Exe = newExe

	changed, err := in.Ensure()
	if err == nil || !strings.Contains(err.Error(), "access denied") || changed {
		t.Fatalf("Ensure: %v, %v", changed, err)
	}
	after, _ := os.ReadFile(manifestPath(in))
	if !bytes.Equal(before, after) {
		t.Fatalf("the old manifest was lost:\n%s\nnow\n%s", before, after)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(in.Dir, "*.tmp")); len(leftovers) > 0 {
		t.Fatalf("temp files left: %v", leftovers)
	}
}

func TestEnsureRefusesABadExe(t *testing.T) {
	in, reg := setup(t)
	in.Exe = filepath.Join(t.TempDir(), "gone.exe")
	changed, err := in.Ensure()
	if err == nil || changed {
		t.Fatalf("Ensure: %v, %v", changed, err)
	}
	if len(reg.keys) != 0 {
		t.Fatalf("registry written: %v", reg.keys)
	}
	if files, _ := os.ReadDir(in.Dir); len(files) != 0 {
		t.Fatalf("files written: %v", files)
	}
}

func TestEnsureOddFolder(t *testing.T) {
	in, _ := setup(t)
	dir := filepath.Join(t.TempDir(), "Tải về & công cụ")
	os.MkdirAll(dir, 0o755)
	in.Exe = filepath.Join(dir, "hubdl.exe")
	os.WriteFile(in.Exe, []byte("MZ"), 0o755)
	if _, err := in.Ensure(); err != nil {
		t.Fatal(err)
	}
	if m := readManifest(t, in); m.Path != in.Exe {
		t.Fatalf("path %q, want %q", m.Path, in.Exe)
	}
	if changed, err := in.Ensure(); err != nil || changed {
		t.Fatalf("second Ensure: %v, %v", changed, err)
	}
}

// A manifest somewhere else (hubdl install under HUBDL_DIR) can be the one Chrome uses: its ids stay.
func TestEnsureKeepsTheIDsOfTheManifestChromeUses(t *testing.T) {
	in, reg := setup(t)
	other := in
	other.Dir = t.TempDir()
	if _, err := other.Install([]string{idB}); err != nil {
		t.Fatal(err)
	}
	reg.keys[HostName] = manifestPath(other)

	if changed, err := in.Ensure(); err != nil || !changed {
		t.Fatalf("Ensure: %v, %v", changed, err)
	}
	got := strings.Join(readManifest(t, in).AllowedOrigins, " ")
	if want := origin(idB) + " " + origin(MediaSnifferID); got != want {
		t.Fatalf("origins %q, want %q", got, want)
	}
	if reg.keys[HostName] != manifestPath(in) {
		t.Fatalf("key points at %q, want %q", reg.keys[HostName], manifestPath(in))
	}
}

// A refused registry write leaves a working registration elsewhere as it was.
func TestEnsureKeepsAWorkingRegistrationElsewhereWhenRefused(t *testing.T) {
	in, reg := setup(t)
	other := in
	other.Dir = t.TempDir()
	if _, err := other.Install([]string{idA}); err != nil {
		t.Fatal(err)
	}
	reg.keys[HostName] = manifestPath(other)
	before, _ := os.ReadFile(manifestPath(other))
	reg.setErr = errors.New("access denied")

	if changed, err := in.Ensure(); err == nil || changed {
		t.Fatalf("Ensure: %v, %v", changed, err)
	}
	if reg.keys[HostName] != manifestPath(other) {
		t.Fatalf("key points at %q, want %q", reg.keys[HostName], manifestPath(other))
	}
	if after, _ := os.ReadFile(manifestPath(other)); !bytes.Equal(before, after) {
		t.Fatalf("the working manifest changed:\n%s\nnow\n%s", before, after)
	}
	if _, err := os.Stat(manifestPath(in)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the default manifest should be absent: %v", err)
	}
}
