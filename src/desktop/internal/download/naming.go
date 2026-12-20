// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/filenames"
)

// chooseName picks the file name, from the first source that gives a usable one:
//  1. the item's fileName (what the user typed in the review page, so it wins over the server);
//  2. the server's Content-Disposition (filename* first, which carries UTF-8);
//  3. the last part of the URL path;
//  4. "media".
//
// Every name is cut to its last path part and sanitized for Windows. A name without an
// extension gets one from the content type when the type is a known media type.
func chooseName(fileName, disposition, rawURL, contentType, servedType string) string {
	name := ""
	for _, candidate := range []string{fileName, dispositionName(disposition), urlName(rawURL)} {
		if name, _ = filenames.Sanitize(lastPart(candidate)); name != "" {
			break
		}
	}
	if name == "" {
		name = "media"
	}
	if pathExt(name) == "" {
		for _, t := range []string{servedType, contentType} {
			if ext := mediaExtensions[mediaType(t)]; ext != "" {
				return name + ext
			}
		}
	}
	return name
}

// genericStreamNames are what sites call every stream's playlist, its folders and its qualities:
// they say nothing about the video, so a stream named "master.mp4" is no help to anyone.
var genericStreamNames = map[string]bool{
	"master": true, "index": true, "manifest": true, "playlist": true, "chunklist": true, "prog_index": true,
	"main": true, "stream": true, "streams": true, "video": true, "videos": true, "media": true, "hls": true,
	"dash": true, "live": true, "vod": true, "audio": true, "output": true,
}

func generic(stem string) bool {
	s := strings.ToLower(stem)
	return genericStreamNames[s] || qualityName.MatchString(s)
}

// qualityName is a folder or file named after a quality: 720p, 1080p_60, 4k, 2500k.
var qualityName = regexp.MustCompile(`^\d+(p|k)(_?\d+)?$`)

// StreamStem names a stream job's file, without its extension (joining picks .mp4 or .mkv), from
// the first that says something, each sanitized like any file name:
//  1. the item's fileName (what the user typed);
//  2. the playlist's name in the URL, unless it is a generic one ("master.m3u8", "index.m3u8");
//  3. the page's title (the popup and log mode capture it);
//  4. the nearest folder in the URL that isn't generic ("/videos/my-talk/hls/master.m3u8");
//  5. "video".
func StreamStem(fileName, title, rawURL string) string {
	stem := func(s string) string {
		name, _ := filenames.Sanitize(lastPart(s))
		return strings.TrimSpace(strings.TrimSuffix(name, pathExt(name)))
	}
	if s := stem(fileName); s != "" {
		return s
	}
	var folders []string
	if u, err := url.Parse(rawURL); err == nil {
		folders = strings.Split(strings.Trim(u.Path, "/"), "/")
	}
	if len(folders) > 0 {
		if s := stem(folders[len(folders)-1]); s != "" && !generic(s) {
			return s
		}
		folders = folders[:len(folders)-1]
	}
	if s, _ := filenames.Sanitize(strings.TrimSpace(title)); s != "" {
		return s // a title has no extension to drop: "Episode 4.5" stays whole
	}
	for i := len(folders) - 1; i >= 0; i-- {
		if s, _ := filenames.Sanitize(folders[i]); s != "" && !generic(s) {
			return s
		}
	}
	return "video"
}

// dispositionName reads the file name from a Content-Disposition header. Go's parser already
// prefers filename* (RFC 5987: a charset, then percent-encoded UTF-8) over the plain filename.
func dispositionName(header string) string {
	if header == "" {
		return ""
	}
	_, params, err := mime.ParseMediaType(header)
	if err != nil {
		return ""
	}
	return params["filename"]
}

// urlName is the last part of the URL path, percent-decoded.
func urlName(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return u.Path // lastPart takes the end of it
}

// lastPart drops any folders a server or URL put in front of the name, using either separator.
func lastPart(s string) string {
	s = strings.ReplaceAll(s, `\`, "/")
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	return s
}

// pathExt is path.Ext, but a name that is only dots has no extension.
func pathExt(name string) string {
	if strings.Trim(name, ".") == "" {
		return ""
	}
	return path.Ext(name)
}

// mediaType returns "video/mp4" for "Video/MP4; codecs=avc1", or "" when it can't be parsed.
func mediaType(contentType string) string {
	t, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return ""
	}
	return t
}

// mediaExtensions is a fixed table rather than mime.ExtensionsByType: on Windows that reads the
// registry, so the answer would change from one machine to the next (and image/jpeg gives ".jfif").
var mediaExtensions = map[string]string{
	"video/mp4": ".mp4", "video/webm": ".webm", "video/x-matroska": ".mkv", "video/quicktime": ".mov",
	"video/x-msvideo": ".avi", "video/mp2t": ".ts", "video/x-flv": ".flv", "video/3gpp": ".3gp",
	"audio/mpeg": ".mp3", "audio/mp4": ".m4a", "audio/aac": ".aac", "audio/ogg": ".ogg", "audio/opus": ".opus",
	"audio/wav": ".wav", "audio/x-wav": ".wav", "audio/webm": ".weba", "audio/flac": ".flac",
	"image/jpeg": ".jpg", "image/png": ".png", "image/gif": ".gif", "image/webp": ".webp", "image/avif": ".avif",
	"application/pdf": ".pdf", "application/zip": ".zip",
}

// reserve finds the first free name among "a.mp4", "a (1).mp4", "a (2).mp4"… in dir and creates
// its .part file. O_EXCL makes the create fail if the file exists, so two downloads that want
// the same name at the same moment can't both get it, and an existing file is never overwritten.
func reserve(dir, name string) (final string, part *os.File, err error) {
	ext := pathExt(name)
	stem := strings.TrimSuffix(name, ext)
	for n := 0; n < 10000; n++ {
		candidate := name
		if n > 0 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, n, ext)
		}
		final = filepath.Join(dir, candidate)
		if _, err := os.Lstat(final); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", nil, err
		}
		part, err = os.OpenFile(final+".part", os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue // another download is writing this name right now
		}
		if err != nil {
			return "", nil, err
		}
		return final, part, nil
	}
	return "", nil, fmt.Errorf("no free name for %q in %s", name, dir)
}
