// SPDX-License-Identifier: GPL-3.0-or-later

package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// HostName is the name the extension connects to (chrome.runtime.connectNative). It isn't the
// POC's com.hubdownload.host, so both can be installed while the extension moves over (T17), and
// removing this one never touches the POC's.
const HostName = "com.hubdownload.relay"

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
	origins := make([]string, len(ids))
	for i, id := range ids {
		if !extensionID.MatchString(id) {
			return "", fmt.Errorf("%q isn't an extension id: want the 32 letters (a to p) shown in chrome://extensions", id)
		}
		origins[i] = "chrome-extension://" + id + "/"
	}
	if err := checkExe(in.Exe); err != nil {
		return "", err
	}
	m := Manifest{Name: HostName, Description: "HubDownload relay (hubdl native-host)", Path: in.Exe,
		Type: "stdio", AllowedOrigins: origins}
	data, _ := json.MarshalIndent(m, "", "  ")
	path := filepath.Join(in.Dir, HostName+".json")
	if err := writeFile(path, append(data, '\n')); err != nil {
		return "", fmt.Errorf("write the manifest: %w", err)
	}
	if err := in.Registry.Set(HostName, path); err != nil {
		os.Remove(path) // not half-installed
		return "", fmt.Errorf("write %s: %w", in.Registry.Where(HostName), err)
	}
	return path, nil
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
	path := filepath.Join(in.Dir, HostName+".json")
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
