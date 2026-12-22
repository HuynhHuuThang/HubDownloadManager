// SPDX-License-Identifier: GPL-3.0-or-later

package bridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// HostName is the name the extension connects to (chrome.runtime.connectNative). It isn't the
// POC's com.hubdownload.host, so both can be installed while the extension moves over (T17), and
// removing this one never touches the POC's.
const HostName = "com.hubdownload.relay"

// MediaSnifferID is the Media Sniffer extension's id. Its manifest.json carries a fixed `key`, so
// every copy of the extension has this id (a test checks the two agree).
const MediaSnifferID = "ijfonjjlkcfegdmelbfncgbhnoicokkl"

// Manifest is Chrome's native messaging host manifest. Chrome starts Path, as
// `Path chrome-extension://<id>/ --parent-window=<n>`, for the extensions in AllowedOrigins only.
type Manifest struct {
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Path           string   `json:"path"`
	Type           string   `json:"type"`
	AllowedOrigins []string `json:"allowed_origins"`
}

// Registry is where Chrome looks a host up by name: on Windows a key in HKCU whose default value
// is the manifest's path. Tests use a fake, so they never write the real registry.
type Registry interface {
	Set(name, manifestPath string) error
	Get(name string) (manifestPath string, ok bool, err error) // a missing key is "", false, nil
	Delete(name string) (existed bool, err error)
	Where(name string) string // the key, for messages
}

// Installer registers this hubdl.exe as the relay for Chrome.
type Installer struct {
	Dir      string // where the manifest goes: the data folder
	Exe      string // the hubdl.exe Chrome will start
	Registry Registry
}

// Chrome extension ids are 32 letters from a to p.
var extensionID = regexp.MustCompile(`^[a-p]{32}$`)

// Install writes the manifest, then the registry key pointing at it, replacing an earlier install.
// It returns the manifest's path.
func (in Installer) Install(ids []string) (string, error) {
	if len(ids) == 0 {
		return "", errors.New("give the extension id (32 letters, shown in chrome://extensions)")
	}
	if err := checkExe(in.Exe); err != nil {
		return "", err
	}
	for _, id := range ids {
		if !extensionID.MatchString(id) {
			return "", fmt.Errorf("%q isn't an extension id: want the 32 letters (a to p) shown in chrome://extensions", id)
		}
	}
	path := in.manifestPath()
	if err := in.write(path, in.makeManifest(ids), true); err != nil {
		return "", err
	}
	return path, nil
}

// Ensure makes the registration right for Chrome: a manifest naming this hubdl.exe and allowing
// MediaSnifferID, and the registry key pointing at it. It writes only what differs, and reports
// whether it wrote anything. The ids already allowed stay, in the manifest here and in the one the
// registry key points at when that is another file; anything in it that isn't
// a valid id is dropped, and a manifest that can't be read is replaced.
func (in Installer) Ensure() (changed bool, err error) {
	if err := checkExe(in.Exe); err != nil {
		return false, err
	}
	path := in.manifestPath()
	got, ok, err := in.Registry.Get(HostName)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", in.Registry.Where(HostName), err)
	}
	ids := readAllowedIDs(path)
	if ok && got != path {
		// Chrome uses another manifest (hubdl install under HUBDL_DIR): its ids stay too.
		for _, id := range readAllowedIDs(got) {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	if !slices.Contains(ids, MediaSnifferID) {
		ids = append(ids, MediaSnifferID)
	}
	want := in.makeManifest(ids)
	have, _ := os.ReadFile(path)
	writeManifest, writeKey := !bytes.Equal(have, want), !ok || got != path
	switch {
	case writeManifest:
		if err := in.write(path, want, writeKey); err != nil {
			return false, err
		}
	case writeKey:
		if err := in.Registry.Set(HostName, path); err != nil {
			return false, fmt.Errorf("write %s: %w", in.Registry.Where(HostName), err)
		}
	default:
		return false, nil
	}
	return true, nil
}

func (in Installer) manifestPath() string { return filepath.Join(in.Dir, HostName+".json") }

// makeManifest is the manifest's bytes for these (valid) ids.
func (in Installer) makeManifest(ids []string) []byte {
	origins := make([]string, len(ids))
	for i, id := range ids {
		origins[i] = "chrome-extension://" + id + "/"
	}
	m := Manifest{Name: HostName, Description: "HubDownload relay (hubdl native-host)", Path: in.Exe,
		Type: "stdio", AllowedOrigins: origins}
	data, _ := json.MarshalIndent(m, "", "  ")
	return append(data, '\n')
}

// readAllowedIDs are the valid, distinct ids the manifest at path allows, in order: none when it is
// missing or isn't JSON.
func readAllowedIDs(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var m Manifest
	if json.Unmarshal(data, &m) != nil {
		return nil
	}
	var ids []string
	for _, o := range m.AllowedOrigins {
		id := strings.TrimSuffix(strings.TrimPrefix(o, "chrome-extension://"), "/")
		if extensionID.MatchString(id) && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// write puts the manifest in place and, when withKey, the registry key after it. If the key can't be
// written, the manifest goes back to what it was (or is removed when there was none), so a
// registration that worked before keeps working.
func (in Installer) write(path string, data []byte, withKey bool) error {
	before, readErr := os.ReadFile(path)
	if err := writeFile(path, data); err != nil {
		return fmt.Errorf("write the manifest: %w", err)
	}
	if !withKey {
		return nil
	}
	if err := in.Registry.Set(HostName, path); err != nil {
		var restoreErr error
		if readErr == nil {
			restoreErr = writeFile(path, before)
		} else if rmErr := os.Remove(path); !errors.Is(rmErr, os.ErrNotExist) {
			restoreErr = rmErr
		}
		return errors.Join(fmt.Errorf("write %s: %w", in.Registry.Where(HostName), err), restoreErr)
	}
	return nil
}

// Uninstall removes the registry key and the manifest, and returns what it removed.
func (in Installer) Uninstall() ([]string, error) {
	var removed []string
	existed, err := in.Registry.Delete(HostName)
	if err != nil {
		return nil, fmt.Errorf("remove %s: %w", in.Registry.Where(HostName), err)
	}
	if existed {
		removed = append(removed, in.Registry.Where(HostName))
	}
	path := in.manifestPath()
	switch err := os.Remove(path); {
	case err == nil:
		removed = append(removed, path)
	case !errors.Is(err, os.ErrNotExist):
		return removed, err
	}
	return removed, nil
}

// checkExe: Chrome needs an absolute path to a file that stays. A `go run` or `go test` binary
// lives in a temporary go-build folder that Go deletes.
func checkExe(exe string) error {
	if !filepath.IsAbs(exe) {
		return fmt.Errorf("hubdl's own path %q isn't absolute", exe)
	}
	if strings.Contains(strings.ToLower(filepath.ToSlash(exe)), "/go-build") {
		return fmt.Errorf("%s is a temporary `go run` build: build hubdl.exe with `go build -o ../bin/hubdl.exe ./cmd/hubdl` and run install from that one", exe)
	}
	fi, err := os.Stat(exe)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s isn't a program file", exe)
	}
	return nil
}

// writeFile writes through a temp file and a rename, so Chrome never reads half a manifest.
func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}
