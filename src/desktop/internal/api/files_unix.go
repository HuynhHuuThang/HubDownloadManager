// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package api

import "errors"

func openWithWindows(string) error  { return errors.New("opening a file works on Windows only") }
func moveToRecycleBin(string) error { return errors.New("the Recycle Bin is on Windows only") }
