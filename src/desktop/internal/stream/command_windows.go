// SPDX-License-Identifier: GPL-3.0-or-later

package stream

import (
	"context"
	"os/exec"
	"syscall"
)

// createNoWindow keeps ffmpeg from opening a console window: the engine runs without a console,
// and a console program started from it would otherwise get a new, visible one.
const createNoWindow = 0x08000000

func command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	return cmd
}
