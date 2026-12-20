// SPDX-License-Identifier: GPL-3.0-or-later

package listformat

import (
	"errors"
	"strings"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/filenames"
)

// cleanFileName checks an untrusted fileName. Empty is allowed: the downloader picks a name.
func cleanFileName(s string) (string, bool, error) {
	if s == "" {
		return "", false, nil
	}
	if strings.ContainsAny(s, `/\`) {
		return "", false, errors.New(`must be a file name, not a path (put subfolders in "folder")`)
	}
	if s == "." || s == ".." {
		return "", false, errors.New(`must not be "." or ".."`)
	}
	out, changed := filenames.Sanitize(s)
	if out == "" {
		return "", false, errors.New("is empty after removing characters Windows does not allow")
	}
	return out, changed, nil
}

// cleanFolder checks an untrusted relative folder and returns it with "/" separators.
// The result can only point inside the download folder.
func cleanFolder(s string) (string, bool, error) {
	if s == "" {
		return "", false, nil
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, `\`) {
		return "", false, errors.New("must be relative, not an absolute path")
	}
	if len(s) >= 2 && s[1] == ':' && isASCIILetter(s[0]) {
		return "", false, errors.New("must not start with a drive letter")
	}
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == '\\' })
	var out []string
	changed := false
	for _, p := range parts {
		switch p {
		case ".":
			continue
		case "..":
			return "", false, errors.New(`must not contain ".."`)
		}
		clean, c := filenames.Sanitize(p)
		if clean == "" {
			return "", false, errors.New("has a part that is empty after removing characters Windows does not allow")
		}
		changed = changed || c
		out = append(out, clean)
	}
	return strings.Join(out, "/"), changed, nil
}

func isASCIILetter(c byte) bool { return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }
