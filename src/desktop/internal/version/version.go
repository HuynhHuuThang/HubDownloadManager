// SPDX-License-Identifier: GPL-3.0-or-later

// Package version is HubDownload's version, shared by hubdl, the engine and the app, and the git
// commit a program was built from. Go writes the commit into every program built inside the git
// checkout (go build's -buildvcs, on by default), so no build step has to pass it.
package version

import "runtime/debug"

// Version is HubDownload's version. Between releases it ends in -dev; a release's tag (v2.0.0) is
// the same number. A release build may set it:
//
//	go build -ldflags "-X github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/version.Version=2.0.0" ./cmd/hubdl
var Version = "2.1.0"

// Build is what a program says about itself.
type Build struct {
	Version  string `json:"version"`
	Commit   string `json:"commit,omitempty"`   // the git commit, in full; "" when built outside git (go test, go run)
	Time     string `json:"time,omitempty"`     // that commit's time, RFC 3339
	Modified bool   `json:"modified,omitempty"` // built with changes that weren't committed yet
}

// Get is this program's build.
func Get() Build {
	info, _ := debug.ReadBuildInfo()
	var settings []debug.BuildSetting
	if info != nil {
		settings = info.Settings
	}
	return fromSettings(settings)
}

func fromSettings(settings []debug.BuildSetting) Build {
	b := Build{Version: Version}
	for _, s := range settings {
		switch s.Key {
		case "vcs.revision":
			b.Commit = s.Value
		case "vcs.time":
			b.Time = s.Value
		case "vcs.modified":
			b.Modified = s.Value == "true"
		}
	}
	return b
}

// Short is the commit as git shows it in short: its first 7 digits.
func (b Build) Short() string {
	if len(b.Commit) > 7 {
		return b.Commit[:7]
	}
	return b.Commit
}

// String is "2.0.0-dev (355b5d2)", "2.0.0-dev (355b5d2, uncommitted changes)", or "2.0.0-dev".
func (b Build) String() string {
	switch {
	case b.Commit == "":
		return b.Version
	case b.Modified:
		return b.Version + " (" + b.Short() + ", uncommitted changes)"
	default:
		return b.Version + " (" + b.Short() + ")"
	}
}
