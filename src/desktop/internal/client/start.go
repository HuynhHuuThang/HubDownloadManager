// SPDX-License-Identifier: GPL-3.0-or-later

package client

import (
	"os"
	"os/exec"
	"path/filepath"
)

// LogFile, in the data folder, gets the stderr of an engine that a client started. An engine
// logs its start, its port and errors, never request contents.
const LogFile = "engine.log"

// StartEngine starts `exe serve` detached, so it outlives this process and the console it ran in
// (docs/design/engine_lifetime.md). stdin and stdout are NUL, stderr goes to LogFile. Its working
// folder is the data folder: on Windows a process's working folder can't be deleted or renamed,
// and the engine runs for a long time. The environment is inherited, HUBDL_DIR included.
func StartEngine(exe, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(dir, LogFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer log.Close() // the child has its own handle
	cmd, err := engineCommand(exe, dir, log)
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release() // never waited for
}

// engineCommand is the command StartEngine runs: detached, stdin and stdout on NUL (nil),
// stderr into the log, in the data folder.
func engineCommand(exe, dir string, log *os.File) (*exec.Cmd, error) {
	cmd := exec.Command(exe, "serve")
	cmd.Dir, cmd.Stderr = dir, log
	return cmd, detach(cmd)
}

// AppFile is the desktop app's program. It lives next to hubdl.exe, in the same folder.
const AppFile = "hubdownload.exe"

// AppNextTo is the desktop app beside the program at exe, and whether it is there.
func AppNextTo(exe string) (string, bool) {
	app := filepath.Join(filepath.Dir(exe), AppFile)
	fi, err := os.Stat(app)
	return app, err == nil && fi.Mode().IsRegular()
}

// StartApp starts the desktop app at exe with args ("--tray", "--page=review"), detached like the
// engine so it outlives whoever started it (the engine, or Chrome's relay). When an app is already
// running, the new one hands its arguments to it and exits (Wails' single instance).
func StartApp(exe string, args ...string) error {
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	if err := detachWindowed(cmd); err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release() // never waited for
}
