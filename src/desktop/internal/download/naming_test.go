// SPDX-License-Identifier: GPL-3.0-or-later

package download

import "testing"

func TestChooseName(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		fileName, disposition, url    string
		contentType, servedType, want string
	}{
		{"url path", "", "", "https://x.test/videos/clip.mp4?sig=a%2Fb", "", "", "clip.mp4"},
		{"url path is decoded", "", "", "https://x.test/v/B%C3%A0i%201.mp4", "", "", "Bài 1.mp4"},
		{"item fileName wins", "mine.mp4", `attachment; filename="server.mp4"`, "https://x.test/a.mp4", "", "", "mine.mp4"},
		{"filename* beats filename", "", `attachment; filename="a.mp4"; filename*=UTF-8''b%20c.mp4`, "https://x.test/x", "", "", "b c.mp4"},
		{"plain filename", "", `inline; filename="report.pdf"`, "https://x.test/x", "", "", "report.pdf"},
		{"server path is cut to its last part", "", `attachment; filename="../../Windows/evil.dll"`, "https://x.test/x", "", "", "evil.dll"},
		{"server name is sanitized", "", `attachment; filename="a:b?.mp4"`, "https://x.test/x", "", "", "a_b_.mp4"},
		{"broken disposition falls back to the url", "", `attachment; filename="unclosed`, "https://x.test/v/ok.mp4", "", "", "ok.mp4"},
		{"no name at all", "", "", "https://x.test/", "", "video/mp4", "media.mp4"},
		{"extension from served type", "", "", "https://x.test/watch", "", "video/webm; codecs=vp9", "watch.webm"},
		{"extension from browser type", "", "", "https://x.test/watch", "audio/mpeg", "", "watch.mp3"},
		{"unknown type adds nothing", "", "", "https://x.test/watch", "", "application/octet-stream", "watch"},
		{"existing extension kept", "", "", "https://x.test/a.bin", "", "video/mp4", "a.bin"},
		{"reserved device name", "", "", "https://x.test/con.mp4", "", "", "_con.mp4"},
		{"dots only", "", "", "https://x.test/...", "", "image/png", "media.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := chooseName(tc.fileName, tc.disposition, tc.url, tc.contentType, tc.servedType)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseContentRange(t *testing.T) {
	for _, tc := range []struct {
		in           string
		start, total int64
		ok           bool
	}{
		{"bytes 0-0/12345", 0, 12345, true},
		{"bytes 100-199/1000", 100, 1000, true},
		{"bytes 0-0/*", 0, -1, true},
		{"bytes */1000", 0, 0, false},
		{"items 0-0/10", 0, 0, false},
		{"", 0, 0, false},
	} {
		start, total, ok := parseContentRange(tc.in)
		if start != tc.start || total != tc.total || ok != tc.ok {
			t.Errorf("%q: got (%d, %d, %v), want (%d, %d, %v)", tc.in, start, total, ok, tc.start, tc.total, tc.ok)
		}
	}
}

// Stream jobs are named for people: playlists are nearly always called master.m3u8 or
// manifest.mpd, so those names give way to the page title or a telling folder.
func TestStreamStem(t *testing.T) {
	for _, c := range []struct {
		fileName, title, url, want string
	}{
		{"My talk.mp4", "Page", "https://cdn/x/master.m3u8", "My talk"},                                   // the user's name wins
		{"", "Page", "https://cdn/x/episode-4.m3u8", "episode-4"},                                         // a telling playlist name
		{"", "Episode 4: The Return | Site", "https://cdn/x/master.m3u8", "Episode 4_ The Return _ Site"}, // the title, made safe
		{"", "Episode 4.5", "https://cdn/v/manifest.mpd", "Episode 4.5"},                                  // a title keeps its dots
		{"", "", "https://cdn/videos/my-talk/hls/1080p/index.m3u8", "my-talk"},                            // the nearest telling folder
		{"", "", "https://cdn/hls/master.m3u8", "video"},                                                  // nothing tells
		{"", "", "https://cdn/streams/MASTER.M3U8?token=1", "video"},                                      // generic in any case
		{"", "   ", "https://cdn/x/2500k/chunklist.m3u8", "x"},
	} {
		if got := StreamStem(c.fileName, c.title, c.url); got != c.want {
			t.Errorf("StreamStem(%q, %q, %q) = %q, want %q", c.fileName, c.title, c.url, got, c.want)
		}
	}
}
