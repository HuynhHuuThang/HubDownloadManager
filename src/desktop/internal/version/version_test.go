// SPDX-License-Identifier: GPL-3.0-or-later

package version

import (
	"runtime/debug"
	"testing"
)

func TestFromSettings(t *testing.T) {
	const rev = "355b5d27aeacca2a7fab7ce1772bb7b40363ef17"
	vcs := func(modified string) []debug.BuildSetting {
		return []debug.BuildSetting{
			{Key: "-tags", Value: "production"},
			{Key: "vcs", Value: "git"},
			{Key: "vcs.revision", Value: rev},
			{Key: "vcs.time", Value: "2026-11-14T10:30:16Z"},
			{Key: "vcs.modified", Value: modified},
		}
	}

	b := fromSettings(vcs("false"))
	if b != (Build{Version: Version, Commit: rev, Time: "2026-11-14T10:30:16Z"}) {
		t.Fatalf("clean build = %+v", b)
	}
	if b.Short() != "355b5d2" || b.String() != Version+" (355b5d2)" {
		t.Errorf("clean build says %q (%q)", b.String(), b.Short())
	}

	b = fromSettings(vcs("true"))
	if !b.Modified || b.String() != Version+" (355b5d2, uncommitted changes)" {
		t.Errorf("modified build says %q", b.String())
	}

	// go test and go run don't stamp the commit: the version alone.
	if b := fromSettings(nil); b != (Build{Version: Version}) || b.String() != Version || b.Short() != "" {
		t.Errorf("no commit: %+v says %q", b, b.String())
	}
}

func TestGet(t *testing.T) {
	if b := Get(); b.Version != Version {
		t.Errorf("Get().Version = %q, want %q", b.Version, Version)
	}
}
