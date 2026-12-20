// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeList(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "list.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestValidateGoodList(t *testing.T) {
	path := writeList(t, `{"items":[{"url":"https://a.test/1"},{"url":"https://a.test/2","fileName":"a?.mp4"}]}`)
	code, out, _ := runCLI("validate", path)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; output:\n%s", code, out)
	}
	if !strings.Contains(out, "warning items[1].fileName") || !strings.Contains(out, "OK: 2 items, 0 errors, 1 warning") {
		t.Fatalf("output:\n%s", out)
	}
}

func TestValidateBrokenListPrintsEveryError(t *testing.T) {
	path := writeList(t, `{"items":[{"url":"blob:x"},{"url":"https://a.test/ok"},{"url":"https://a.test/v","folder":"../up"}]}`)
	code, out, _ := runCLI("validate", path)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	for _, want := range []string{"error   items[0].url", "error   items[2].folder", "FAILED: 2 errors, 0 warnings"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestValidateUsageAndMissingFile(t *testing.T) {
	if code, _, errOut := runCLI("validate"); code != 2 || !strings.Contains(errOut, "usage: hubdl validate") {
		t.Errorf("no args: code=%d stderr=%q", code, errOut)
	}
	if code, _, errOut := runCLI("validate", filepath.Join(t.TempDir(), "nope.json")); code != 1 || errOut == "" {
		t.Errorf("missing file: code=%d stderr=%q", code, errOut)
	}
}
