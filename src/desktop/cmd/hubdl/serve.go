// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/api"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// serveContext ends when the engine should stop: Ctrl+C. Tests replace it.
var serveContext = func() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt)
}

// runServe is `hubdl serve [--port 0]`. If an engine already runs for the data folder, it exits
// quietly with 0: whoever started it wanted an engine, and there is one.
func runServe(args []string, _, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	port := fs.Int("port", 0, "TCP port on 127.0.0.1; 0 picks a free one")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 || *port < 0 || *port > 65535 {
		fmt.Fprintln(stderr, "usage: hubdl serve [--port 0..65535]")
		return 2
	}
	dir, err := store.DefaultDir()
	if err != nil {
		fmt.Fprintf(stderr, "hubdl serve: %v\n", err)
		return 1
	}
	ctx, stop := serveContext()
	defer stop()
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "hubdl serve: %v\n", err)
		return 1
	}
	err = api.Run(ctx, api.RunConfig{Dir: dir, Port: *port, Version: version, Scheduler: scheduler.Options{}, Log: stderr,
		StartApp: appStarter(exe, client.StartApp)})
	if errors.Is(err, api.ErrAlreadyRunning) {
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "hubdl serve: %v\n", err)
		return 1
	}
	return 0
}
