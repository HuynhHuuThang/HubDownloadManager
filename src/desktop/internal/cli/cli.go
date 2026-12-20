// SPDX-License-Identifier: GPL-3.0-or-later

// Package cli is the hubdl client commands (spec contract 7): add, add-url, status, the job and
// batch actions, and report. They are a thin layer over the engine's API, and start the engine
// when it isn't running.
package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// Env is what a command needs from the outside world. Tests fill it in by hand.
type Env struct {
	Dir    string       // the data folder: api.json, engine.log
	Start  func() error // starts the engine in the background
	Wait   time.Duration
	Poll   time.Duration // how often --wait looks at the batch
	Stdout io.Writer
	Stderr io.Writer
}

// DefaultEnv starts the engine as this same program, `hubdl serve`.
func DefaultEnv(stdout, stderr io.Writer) (Env, error) {
	dir, err := store.DefaultDir()
	if err != nil {
		return Env{}, err
	}
	exe, err := os.Executable()
	if err != nil {
		return Env{}, err
	}
	return Env{
		Dir: dir, Start: func() error { return client.StartEngine(exe, dir) },
		Wait: 15 * time.Second, Poll: 500 * time.Millisecond, Stdout: stdout, Stderr: stderr,
	}, nil
}

// connect finds the engine or starts it. On failure it says what to do and returns nil.
func (e Env) connect(cmd string) *client.Client {
	c, started, err := client.Ensure(e.Dir, e.Start, e.Wait)
	if err != nil {
		fmt.Fprintf(e.Stderr, "hubdl %s: can't reach the engine: %v\n", cmd, err)
		fmt.Fprintf(e.Stderr, "  Run `hubdl serve` in another window to see why. An engine that hubdl starts logs to %s\n",
			filepath.Join(e.Dir, client.LogFile))
		return nil
	}
	if started {
		fmt.Fprintf(e.Stderr, "hubdl: started the engine in the background (port %d)\n", c.Info.Port)
	}
	return c
}

// fail prints an error from the engine and returns exit code 1.
func (e Env) fail(cmd string, err error) int {
	fmt.Fprintf(e.Stderr, "hubdl %s: %v\n", cmd, err)
	return 1
}

// usage prints a usage line and returns exit code 2.
func (e Env) usage(line string) int {
	fmt.Fprintln(e.Stderr, "usage: hubdl "+line)
	return 2
}

// parseArgs parses flags anywhere among the arguments, so `hubdl add list.json --wait` works:
// the flag package alone stops at the first argument that isn't a flag.
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos, args = append(pos, fs.Arg(0)), fs.Args()[1:]
	}
}

func newFlags(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

// isNotFound: the engine says the id doesn't exist.
func isNotFound(err error) bool {
	var ae *client.APIError
	return errors.As(err, &ae) && ae.Status == 404
}
