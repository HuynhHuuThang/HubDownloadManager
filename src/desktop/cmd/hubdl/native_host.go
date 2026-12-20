// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/bridge"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// relayLog is the relay's log in the data folder. It gets a fresh start past relayLogMax; the
// previous one is kept as relay.log.old.
const (
	relayLog    = "relay.log"
	relayLogMax = 1 << 20
)

// chromeOrigin: Chrome starts a native host as `hubdl.exe chrome-extension://<id>/
// --parent-window=<n>`, with no subcommand, so that first argument means native-host.
func chromeOrigin(args []string) (string, bool) {
	if len(args) > 0 && strings.HasPrefix(args[0], "chrome-extension://") {
		return args[0], true
	}
	return "", false
}

// runNativeHost is `hubdl native-host`: the relay between the extension and the engine
// (internal/bridge). stdout is Chrome's message stream, so nothing else may ever write to it.
func runNativeHost(args []string, _, _ io.Writer) int {
	origin, _ := chromeOrigin(args)
	dir, err := store.DefaultDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "hubdl native-host: %v\n", err)
		return 1
	}
	logw := openRelayLog(dir)
	out := protectStdout(logw)
	log := slog.New(slog.NewTextHandler(logw, nil))
	exe, err := os.Executable()
	if err != nil {
		log.Error("can't find hubdl.exe", "error", err)
		return 1
	}
	relay := &bridge.Relay{
		Version: version,
		Origin:  origin,
		Log:     log,
		Connect: func(start bool) (bridge.Engine, error) {
			if !start {
				c, err := client.Connect(dir)
				if err != nil {
					return nil, err
				}
				return c, nil
			}
			// The app in the tray, which starts the engine; the bare engine without it (T39).
			c, started, err := client.Ensure(dir, relayStarter(exe, dir, client.StartApp, client.StartEngine), 15*time.Second)
			if err != nil {
				return nil, err
			}
			if started {
				log.Info("started the engine", "port", c.Info.Port)
			}
			return c, nil
		},
	}
	if err := relay.Run(context.Background(), os.Stdin, out); err != nil {
		return 1
	}
	return 0
}

// protectStdout returns the real standard output, which only the relay's message writer may use,
// and points os.Stdout (and os.Stderr) at log, so a stray fmt.Println anywhere in the program
// ends up in the log rather than corrupting Chrome's message stream.
func protectStdout(log *os.File) *os.File {
	out := os.Stdout
	os.Stdout, os.Stderr = log, log
	return out
}

// openRelayLog opens relay.log for appending: several relays (one per Chrome profile, or per
// connectNative) may write at once, and Windows appends each write whole. If the data folder
// can't be written, the log goes to stderr, which Chrome ignores.
func openRelayLog(dir string) *os.File {
	path := filepath.Join(dir, relayLog)
	if fi, err := os.Stat(path); err == nil && fi.Size() > relayLogMax {
		os.Rename(path, path+".old") // replaces the older one; a race with another relay is harmless
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return os.Stderr
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return os.Stderr
	}
	return f
}
