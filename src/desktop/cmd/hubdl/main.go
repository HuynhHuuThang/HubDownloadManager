// SPDX-License-Identifier: GPL-3.0-or-later

// Command hubdl is the HubDownload engine, its command-line client, and the
// Chrome native-messaging relay, all in one binary. See docs/spec/v1.md.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/cli"
	ver "github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/version"
)

// version is HubDownload's version, which hubdl, the engine and the app share (internal/version).
var version = ver.Version

type command struct {
	name    string
	args    string // argument summary shown in help
	summary string
	run     func(args []string, stdout, stderr io.Writer) int // nil = not implemented yet
}

// commands is the help order. Each later task replaces a nil run with the real one.
var commands = []command{
	{name: "serve", args: "[--port 0]", summary: "start the engine", run: runServe},
	{name: "add", args: "<list.json> [flags]", summary: "download a JSON list", run: withEngine(cli.Add)},
	{name: "add-url", args: "<url>... [flags]", summary: "download URLs given as arguments", run: withEngine(cli.AddURL)},
	{name: "validate", args: "<list.json>", summary: "check a list offline, print every problem", run: runValidate},
	{name: "status", args: "[batch-id]", summary: "show batches, or one batch's jobs", run: withEngine(cli.Status)},
	{name: "pause", args: "<id>", summary: "pause a job or batch", run: action("pause")},
	{name: "resume", args: "<id>", summary: "resume a job or batch", run: action("resume")},
	{name: "cancel", args: "<id>", summary: "cancel a job or batch", run: action("cancel")},
	{name: "retry", args: "<id>", summary: "retry failed jobs", run: action("retry")},
	{name: "report", args: "<batch-id> [--csv] [-o FILE]", summary: "write a batch report", run: withEngine(cli.Report)},
	{name: "limit", args: "[MiB/s | off]", summary: "show or set the speed limit for everything", run: withEngine(cli.Limit)},
	{name: "log", args: "[--json]", summary: "list the review log that log mode fills", run: withEngine(cli.Log)},
	// Shown in help only: `log` itself hands `log export` on (run matches the first word).
	{name: "log export", args: "[--with-credentials] [-o FILE]", summary: "write the review log (or the ids given) as a list", run: withEngine(cli.LogExport)},
	{name: "install", args: "[--extension-id <id>]", summary: "register the Chrome relay (HKCU; run from a normal terminal)", run: withInstallEnv(install)},
	{name: "uninstall", args: "", summary: "remove the Chrome relay registration", run: withInstallEnv(uninstall)},
	{name: "native-host", args: "", summary: "relay started by Chrome; not for people", run: runNativeHost},
	{name: "version", args: "", summary: "print the version", run: runVersion},
	{name: "help", args: "", summary: "show this help"},
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run dispatches one subcommand and returns the process exit code:
// 0 success, 1 the command failed, 2 the command line was wrong.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}
	if _, ok := chromeOrigin(args); ok {
		return runNativeHost(args, stdout, stderr)
	}
	name, rest := args[0], args[1:]
	switch name {
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	}
	for _, c := range commands {
		if c.name != name {
			continue
		}
		if c.run == nil {
			fmt.Fprintf(stderr, "hubdl %s: not implemented yet\n", name)
			return 1
		}
		return c.run(rest, stdout, stderr)
	}
	fmt.Fprintf(stderr, "hubdl: unknown command %q (run \"hubdl help\")\n", name)
	return 2
}

// withEngine adapts a cli command: it finds the data folder and how to start the engine.
func withEngine(cmd func(cli.Env, []string) int) func([]string, io.Writer, io.Writer) int {
	return func(args []string, stdout, stderr io.Writer) int {
		env, err := cli.DefaultEnv(stdout, stderr)
		if err != nil {
			fmt.Fprintf(stderr, "hubdl: %v\n", err)
			return 1
		}
		return cmd(env, args)
	}
}

func action(name string) func([]string, io.Writer, io.Writer) int {
	return withEngine(func(e cli.Env, args []string) int { return cli.RunAction(e, name, args) })
}

func runVersion(_ []string, stdout, _ io.Writer) int {
	fmt.Fprintf(stdout, "hubdl %s\n", ver.Get()) // with the commit it was built from
	return 0
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, "HubDownload %s\n\nUsage:\n  hubdl <command> [arguments]\n\nCommands:\n", version)
	for _, c := range commands {
		fmt.Fprintf(w, "  %-12s %-32s %s\n", c.name, c.args, c.summary)
	}
}
