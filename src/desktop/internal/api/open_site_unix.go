// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package api

import "errors"

// openInChrome: "Open site in Chrome" finds Chrome through the Windows registry, which only Windows has.
func openInChrome(string) error {
	return errors.New("Open site in Chrome works on Windows only")
}
