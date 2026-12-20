// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package api

import "errors"

// showInExplorer: Show in folder opens File Explorer, which only Windows has.
func showInExplorer(string) error {
	return errors.New("Show in folder works on Windows only")
}
