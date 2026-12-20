// SPDX-License-Identifier: GPL-3.0-or-later

// Package filenames makes untrusted names safe to use as Windows file names. The list format
// uses it for fileName and folder, and the downloader for names a server sends.
package filenames

import (
	"path"
	"strings"
	"unicode/utf8"
)

// MaxBytes keeps one name well under Windows' 255-character limit, leaving room
// for the ".part" suffix and a " (2)" added when names collide.
const MaxBytes = 200

// reservedNames are device names Windows refuses as file names, even with an extension ("con.mp4").
var reservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// Sanitize makes one path component safe on Windows. It never fails: it replaces what
// Windows forbids and reports whether the result differs from the input. The result can be
// empty (for "..." for example), so callers must check.
func Sanitize(s string) (string, bool) {
	var b strings.Builder
	for _, r := range s { // invalid UTF-8 arrives here as U+FFFD
		if r < 0x20 || strings.ContainsRune(`<>:"/\|?*`, r) {
			r = '_'
		}
		b.WriteRune(r)
	}
	out := strings.TrimRight(b.String(), ". ") // Windows silently drops these, so two names could collide
	if stem, _, _ := strings.Cut(out, "."); reservedNames[strings.ToUpper(stem)] {
		out = "_" + out
	}
	if len(out) > MaxBytes {
		out = truncate(out)
	}
	return out, out != s
}

// truncate cuts a long name to MaxBytes, keeping a short extension and whole runes.
func truncate(s string) string {
	ext := path.Ext(s)
	if len(ext) > 16 {
		ext = ""
	}
	stem := s[:len(s)-len(ext)]
	limit := MaxBytes - len(ext)
	for limit > 0 && !utf8.RuneStart(stem[limit]) {
		limit-- // step back to the start of a rune
	}
	return strings.TrimRight(stem[:limit], ". ") + ext
}
