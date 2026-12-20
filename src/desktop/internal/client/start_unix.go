// SPDX-License-Identifier: GPL-3.0-or-later

//go:build unix

package client

import (
	"os/exec"
	"syscall"
)

// Windows is the only target for v1; this keeps the package building elsewhere. A new session
// detaches the engine from the terminal.
func detach(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return nil
}

func detachWindowed(cmd *exec.Cmd) error { return detach(cmd) }
