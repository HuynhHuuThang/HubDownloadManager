// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"errors"
	"os/exec"
	"strings"
	"syscall"
)

// showInExplorer opens a File Explorer window on path's folder with the file selected. Explorer reads its own
// command line, so it is written by hand: /select,"<path>". A Windows path can't hold a quote, so one here
// means something is wrong. Explorer is started and left alone (it answers 1 even when it worked).
func showInExplorer(path string) error {
	if strings.ContainsAny(path, "\"\r\n\x00") {
		return errors.New("the path has characters a Windows path can't have")
	}
	cmd := exec.Command("explorer.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer.exe /select,"` + path + `"`}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() // reap it; its answer means nothing
	return nil
}
