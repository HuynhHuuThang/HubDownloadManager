// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package stream

import (
	"context"
	"os/exec"
)

func command(ctx context.Context, name string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, name, args...)
}
