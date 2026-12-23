// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/bridge"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// installEnv is what install and uninstall touch. Tests give a fake registry.
type installEnv struct {
	dir, exe       string
	reg            bridge.Registry
	stdout, stderr io.Writer
}

func defaultInstallEnv(stdout, stderr io.Writer) (installEnv, error) {
	dir, err := store.DefaultDir()
	if err != nil {
		return installEnv{}, err
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe) // Chrome needs the real file
	}
	if err != nil {
		return installEnv{}, err
	}
	return installEnv{dir: dir, exe: exe, reg: bridge.ChromeRegistry(), stdout: stdout, stderr: stderr}, nil
}

func withInstallEnv(cmd func(installEnv, []string) int) func([]string, io.Writer, io.Writer) int {
	return func(args []string, stdout, stderr io.Writer) int {
		env, err := defaultInstallEnv(stdout, stderr)
		if err != nil {
			fmt.Fprintf(stderr, "hubdl: %v\n", err)
			return 1
		}
		return cmd(env, args)
	}
}

// idList is --extension-id: repeated, or comma-separated (an unpacked copy and a store copy
// have different ids).
type idList []string

func (l *idList) String() string { return strings.Join(*l, ",") }

func (l *idList) Set(s string) error {
	for id := range strings.SplitSeq(s, ",") {
		if id = strings.TrimSpace(id); id != "" {
			*l = append(*l, id)
		}
	}
	return nil
}

const msixNote = `Run this from a normal terminal, such as PowerShell from the Start menu. Some apps (Claude
desktop is one) give the programs they start a private copy of the registry, which Chrome never
reads: then install seems to work, but the extension can't find the relay.`

// install is `hubdl install [--extension-id <id>]`. Without the flag it allows the Media Sniffer's
// fixed id; a flag that gives no id (an unset variable in a script) is a usage error, not a default.
func install(e installEnv, args []string) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	var ids idList
	fs.Var(&ids, "extension-id", "the extension's id from chrome://extensions (`ID`; repeat for more than one)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	given := false
	fs.Visit(func(*flag.Flag) { given = true })
	if !given {
		ids = idList{bridge.MediaSnifferID}
	}
	if fs.NArg() > 0 || len(ids) == 0 {
		fmt.Fprintln(e.stderr, "usage: hubdl install [--extension-id <id>]")
		return 2
	}
	in := bridge.Installer{Dir: e.dir, Exe: e.exe, Registry: e.reg}
	path, err := in.Install(ids)
	if err != nil {
		fmt.Fprintf(e.stderr, "hubdl install: %v\n", err)
		return 1
	}
	fmt.Fprintf(e.stdout, "Registered the HubDownload relay (%s) for Chrome:\n", bridge.HostName)
	fmt.Fprintf(e.stdout, "  program:  %s\n  manifest: %s\n  registry: %s\n", e.exe, path, e.reg.Where(bridge.HostName))
	for _, id := range ids {
		fmt.Fprintf(e.stdout, "  allowed:  chrome-extension://%s/\n", id)
	}
	fmt.Fprintln(e.stdout, "Chrome starts it the next time the extension connects. Run install again if you move hubdl.exe.")
	fmt.Fprintln(e.stdout)
	fmt.Fprintln(e.stdout, msixNote)
	return 0
}

// uninstall is `hubdl uninstall`: it removes what install wrote, and nothing else (the POC's
// com.hubdownload.host stays).
func uninstall(e installEnv, args []string) int {
	if len(args) > 0 {
		fmt.Fprintln(e.stderr, "usage: hubdl uninstall")
		return 2
	}
	removed, err := bridge.Installer{Dir: e.dir, Exe: e.exe, Registry: e.reg}.Uninstall()
	for _, r := range removed {
		fmt.Fprintf(e.stdout, "Removed %s\n", r)
	}
	if err != nil {
		fmt.Fprintf(e.stderr, "hubdl uninstall: %v\n", err)
		return 1
	}
	if len(removed) == 0 {
		fmt.Fprintln(e.stdout, "Nothing to remove: the relay isn't registered.")
	} else {
		fmt.Fprintln(e.stdout, "Opening the HubDownload app registers it again, and so does Windows starting it at sign-in while Start with Windows is on.")
	}
	return 0
}
