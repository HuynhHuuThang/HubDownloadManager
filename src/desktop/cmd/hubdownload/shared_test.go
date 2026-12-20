// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The window's pages reuse the extension's lib/ modules (spec v2 contract 12): they are the same
// files, tested once by the extension's node tests. go:embed can't reach outside this folder, so
// frontend/lib/ holds copies, and this test fails when one differs from the extension's.
// After changing src/extensions/media_sniffer/lib, copy them again:
//
//	go test ./cmd/hubdownload -run TestSharedLib -sync-lib
var syncLib = flag.Bool("sync-lib", false, "copy src/extensions/media_sniffer/lib's shared modules into frontend/lib")

const extensionLib = "../../../extensions/media_sniffer/lib"

// imports finds a module's relative imports (`from './x.js'`).
var imports = regexp.MustCompile(`(?m)^\s*import\s[^;]*?from\s+['"]\./([A-Za-z0-9_-]+\.js)['"]`)

func normalized(data []byte) []byte { return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")) }

func TestSharedLib(t *testing.T) {
	shared, err := filepath.Glob("frontend/lib/*.js")
	if err != nil || len(shared) == 0 {
		t.Fatalf("no frontend/lib/*.js: %v", err)
	}
	names := map[string]bool{}
	for _, p := range shared {
		names[filepath.Base(p)] = true
	}
	var missing []string
	for name := range names {
		want, err := os.ReadFile(filepath.Join(extensionLib, name))
		if err != nil {
			t.Errorf("frontend/lib/%s isn't one of the extension's modules: %v", name, err)
			continue
		}
		if *syncLib {
			if err := os.WriteFile(filepath.Join("frontend/lib", name), want, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		got, err := os.ReadFile(filepath.Join("frontend/lib", name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(normalized(got), normalized(want)) {
			t.Errorf("frontend/lib/%s differs from src/extensions/media_sniffer/lib/%s; copy it again with -sync-lib", name, name)
		}
		// Every module a shared one imports must be shared too, or the page fails to load.
		for _, m := range imports.FindAllStringSubmatch(string(want), -1) {
			if !names[m[1]] {
				missing = append(missing, name+" imports "+m[1])
			}
		}
	}
	// The pages' own imports of lib/.
	pages, _ := filepath.Glob("frontend/*.js")
	libImport := regexp.MustCompile(`from\s+['"]\./lib/([A-Za-z0-9_-]+\.js)['"]`)
	for _, p := range pages {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range libImport.FindAllStringSubmatch(string(data), -1) {
			if !names[m[1]] {
				missing = append(missing, filepath.Base(p)+" imports lib/"+m[1])
			}
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("not in frontend/lib (copy them from src/extensions/media_sniffer/lib):\n  %s", strings.Join(missing, "\n  "))
	}
}
