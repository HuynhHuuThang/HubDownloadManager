// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"strings"
	"testing"

	ver "github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/version"
)

// runCLI calls run with fresh buffers and returns the exit code and both outputs.
func runCLI(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestVersion(t *testing.T) {
	code, out, _ := runCLI("version")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if want := "hubdl " + ver.Get().String() + "\n"; out != want || !strings.HasPrefix(out, "hubdl "+ver.Version) {
		t.Fatalf("stdout = %q, want %q", out, want)
	}
}

func TestHelpListsEveryCommand(t *testing.T) {
	for _, arg := range []string{"help", "-h", "--help"} {
		code, out, _ := runCLI(arg)
		if code != 0 {
			t.Fatalf("%s: exit code = %d, want 0", arg, code)
		}
		for _, c := range commands {
			if !strings.Contains(out, "\n  "+c.name+" ") {
				t.Errorf("%s: help does not list %q", arg, c.name)
			}
		}
	}
}

func TestNoArgsPrintsUsageAndFails(t *testing.T) {
	code, out, errOut := runCLI()
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if out != "" || !strings.Contains(errOut, "Usage:") {
		t.Fatalf("want usage on stderr only; stdout=%q stderr=%q", out, errOut)
	}
}

func TestUnknownCommand(t *testing.T) {
	code, _, errOut := runCLI("dance")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(errOut, `unknown command "dance"`) {
		t.Fatalf("stderr = %q", errOut)
	}
}

// Since T15 every command is implemented ("help" is handled by run itself).
func TestNoStubsLeft(t *testing.T) {
	for _, c := range commands {
		if c.run == nil && c.name != "help" {
			t.Errorf("%s has no implementation", c.name)
		}
	}
}
