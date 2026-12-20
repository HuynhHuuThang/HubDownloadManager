// SPDX-License-Identifier: GPL-3.0-or-later

package stream

import (
	"bytes"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const base = "https://media.example.com/show/ep1/"

// fixture reads testdata/hls/name and returns it with the URL it is served from.
func fixture(t *testing.T, name string) (*url.URL, []byte) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "hls", name))
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(base + name)
	return u, data
}

func master(t *testing.T, name string) *Master {
	t.Helper()
	u, data := fixture(t, name)
	m, err := ParseMaster(u, data)
	if err != nil {
		t.Fatalf("ParseMaster(%s): %v", name, err)
	}
	return m
}

func media(t *testing.T, name string) *Media {
	t.Helper()
	u, data := fixture(t, name)
	m, err := ParseMedia(u, data)
	if err != nil {
		t.Fatalf("ParseMedia(%s): %v", name, err)
	}
	return m
}

func TestIsMaster(t *testing.T) {
	for name, want := range map[string]bool{
		"master.m3u8": true, "master_no_resolution.m3u8": true, "master_empty.m3u8": true,
		"media_vod.m3u8": false, "media_byterange.m3u8": false, "not_a_playlist.m3u8": false,
	} {
		if _, data := fixture(t, name); IsMaster(data) != want {
			t.Errorf("IsMaster(%s) = %v, want %v", name, !want, want)
		}
	}
}

// The master playlist's variants, with every attribute the choice and the size estimate use. The
// I-frame playlist is not a variant: it holds only key frames.
func TestMasterVariants(t *testing.T) {
	m := master(t, "master.m3u8")
	if len(m.Variants) != 4 {
		t.Fatalf("%d variants, want 4 (the I-frame playlist is not one): %+v", len(m.Variants), m.Variants)
	}
	want := Variant{
		URI: base + "video/720p.m3u8", Bandwidth: 2500000, AverageBandwidth: 2200000, Width: 1280, Height: 720,
		Codecs: "avc1.64001f,mp4a.40.2", Audio: "aud",
	}
	if !reflect.DeepEqual(m.Variants[0], want) {
		t.Errorf("variant 0 = %+v\nwant        %+v", m.Variants[0], want)
	}
	if got := m.Variants[2].URI; got != "https://cdn.example.com/other/360p.m3u8" {
		t.Errorf("an absolute URI changed: %s", got)
	}
	if len(m.Renditions) != 3 {
		t.Fatalf("%d renditions, want 3: %+v", len(m.Renditions), m.Renditions)
	}
	fr := Rendition{Type: "AUDIO", GroupID: "aud", Name: "Français", Language: "fr", URI: base + "audio/fr/index.m3u8"}
	if !reflect.DeepEqual(m.Renditions[0], fr) {
		t.Errorf("rendition 0 = %+v\nwant          %+v", m.Renditions[0], fr)
	}
	if !m.Renditions[1].Default || m.Renditions[0].Default {
		t.Errorf("DEFAULT read wrong: %+v", m.Renditions)
	}
}

// Contract 9: the most pixels win, then the highest BANDWIDTH; the audio is the default rendition of
// the variant's AUDIO group.
func TestBestChoosesTheHighestQuality(t *testing.T) {
	for _, c := range []struct {
		file, video, audio string // audio "": none to fetch (no group, or muxed into the video)
	}{
		// 1080p twice: the 5 Mbit/s one beats the 4.5 Mbit/s one; 720p's higher AVERAGE-BANDWIDTH is not looked at
		{"master.m3u8", base + "video/1080p-hi.m3u8", base + "audio/en/index.m3u8"},
		// no RESOLUTION anywhere: the highest BANDWIDTH; root-relative URI with a query kept
		{"master_no_resolution.m3u8", "https://media.example.com/abs/high.m3u8?token=abc", ""},
		// the default rendition has no URI: its audio is inside the video, nothing more to fetch
		{"master_muxed_audio.m3u8", base + "720.m3u8", ""},
		// the chosen variant's group has no DEFAULT=YES: its first rendition, not another group's default
		{"master_audio_no_default.m3u8", base + "720.m3u8", base + "hi/stereo.m3u8"},
		// AES-128 at the session level is not DRM
		{"master_session_key_aes128.m3u8", base + "720.m3u8", ""},
	} {
		v, a, err := master(t, c.file).ChooseBest()
		if err != nil {
			t.Errorf("%s: Best: %v", c.file, err)
			continue
		}
		audio := ""
		if a != nil {
			audio = a.URI
			if audio == "" {
				t.Errorf("%s: Best returned a rendition without a URI; its audio is in the video, so want nil", c.file)
			}
		}
		if v.URI != c.video || audio != c.audio {
			t.Errorf("%s: Best = %s + audio %q\nwant           %s + audio %q", c.file, v.URI, audio, c.video, c.audio)
		}
	}
}

func TestBestWithNoVariants(t *testing.T) {
	if _, _, err := master(t, "master_empty.m3u8").ChooseBest(); err == nil || !strings.Contains(err.Error(), "no variant") {
		t.Fatalf("Best on a master with no variants: %v", err)
	}
}

// Segments become pieces in order, with absolute URIs (relative, ../, absolute, with a query), their
// durations, their media sequence numbers (AES-128's default IV) and the discontinuity mark.
func TestMediaPieces(t *testing.T) {
	m := media(t, "media_vod.m3u8")
	want := []Piece{
		{URI: base + "seg-5.ts", Length: -1, Duration: 9.009, Sequence: 5},
		{URI: base + "seg-6.ts?sig=xyz", Length: -1, Duration: 9.009, Sequence: 6},
		{URI: "https://ads.example.com/break.ts", Length: -1, Duration: 3.003, Sequence: 7, Discontinuity: true},
		{URI: "https://media.example.com/show/shared/seg-8.ts", Length: -1, Duration: 10, Sequence: 8},
	}
	if !reflect.DeepEqual(m.Pieces, want) {
		t.Fatalf("pieces:\n%s\nwant:\n%s", describePieces(m.Pieces), describePieces(want))
	}
	if math.Abs(m.Duration-31.021) > 1e-9 {
		t.Errorf("duration = %v, want 31.021", m.Duration)
	}
}

// Byte ranges: n@o, and n alone continuing after the previous range of the same file. The init
// section comes first, as a piece of its own.
func TestByteRangesAndInitSection(t *testing.T) {
	m := media(t, "media_byterange.m3u8")
	file, other := base+"main.mp4", base+"other.mp4"
	want := []Piece{
		{URI: file, Offset: 0, Length: 720, Init: true},
		{URI: file, Offset: 720, Length: 100000, Duration: 4},
		{URI: file, Offset: 100720, Length: 120000, Duration: 4, Sequence: 1},
		{URI: file, Offset: 220720, Length: 50000, Duration: 2.5, Sequence: 2},
		{URI: other, Offset: 0, Length: 7000, Duration: 4, Sequence: 3},
	}
	if !reflect.DeepEqual(m.Pieces, want) {
		t.Fatalf("pieces:\n%s\nwant:\n%s", describePieces(m.Pieces), describePieces(want))
	}
	if m.Duration != 14.5 {
		t.Errorf("duration = %v, want 14.5 (init sections have none)", m.Duration)
	}
}

// A new EXT-X-MAP adds an init piece before the segments it applies to; repeating the same one adds
// nothing.
func TestInitSectionChanges(t *testing.T) {
	var got []string
	for _, p := range media(t, "media_fmp4_maps.m3u8").Pieces {
		s := strings.TrimPrefix(p.URI, base)
		if p.Init {
			s = "init:" + s
		}
		if p.Discontinuity {
			s += "|"
		}
		got = append(got, s)
	}
	want := []string{"init:init-a.mp4", "a1.m4s", "a2.m4s", "init:init-b.mp4", "b1.m4s|", "b2.m4s"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("pieces = %v\nwant     %v", got, want)
	}
}

// An init section's byte range without @offset starts at 0: it has nothing to do with the segments'
// ranges.
func TestInitSectionRangeWithoutOffset(t *testing.T) {
	u, _ := url.Parse(base + "x.m3u8")
	m, err := ParseMedia(u, []byte("#EXTM3U\n#EXT-X-MAP:URI=\"v.mp4\",BYTERANGE=\"600\"\n#EXTINF:4,\n#EXT-X-BYTERANGE:900@600\nv.mp4\n#EXT-X-ENDLIST\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Piece{
		{URI: base + "v.mp4", Offset: 0, Length: 600, Init: true},
		{URI: base + "v.mp4", Offset: 600, Length: 900, Duration: 4},
	}
	if !reflect.DeepEqual(m.Pieces, want) {
		t.Fatalf("pieces:\n%s\nwant:\n%s", describePieces(m.Pieces), describePieces(want))
	}
}

// AES-128 is allowed: each piece carries the key in force, with its IV when the playlist gives one
// (else the sequence number is the IV); METHOD=NONE ends encryption.
func TestAES128Keys(t *testing.T) {
	ps := media(t, "media_aes128.m3u8").Pieces
	if len(ps) != 5 {
		t.Fatalf("%d pieces, want 5", len(ps))
	}
	iv := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	k1 := &Key{Method: "AES-128", URI: "https://keys.example.com/k1", IV: iv}
	k2 := &Key{Method: "AES-128", URI: base + "key2.bin"}
	for i, want := range []*Key{nil, k1, k2, k2, nil} {
		if !reflect.DeepEqual(ps[i].Key, want) {
			t.Errorf("piece %d (%s) key = %+v, want %+v", i, ps[i].URI, ps[i].Key, want)
		}
	}
	if ps[1].Sequence != 101 {
		t.Errorf("sequence = %d, want 101", ps[1].Sequence)
	}
}

// Contract 9's refusals, with the spec's own words.
func TestLiveAndDRMAreRefused(t *testing.T) {
	for file, want := range map[string]error{
		"media_live.m3u8":                   ErrLive, // no EXT-X-ENDLIST
		"media_event.m3u8":                  ErrLive, // an EVENT playlist still growing
		"media_sample_aes.m3u8":             ErrDRM,
		"media_sample_aes_ctr.m3u8":         ErrDRM,
		"media_aes128_other_keyformat.m3u8": ErrDRM, // AES-128, but the key comes from a DRM system
		"media_late_drm.m3u8":               ErrDRM, // a free preview first doesn't make it downloadable
	} {
		u, data := fixture(t, file)
		_, err := ParseMedia(u, data)
		if err != want { // exactly, not wrapped: the user reads the spec's words, with nothing before them
			t.Errorf("%s: %v, want %v", file, err, want)
		}
	}
	u, data := fixture(t, "master_session_key_fairplay.m3u8")
	if _, err := ParseMaster(u, data); err != ErrDRM {
		t.Errorf("master with a FairPlay session key: %v, want %v", err, ErrDRM)
	}
	if ErrLive.Error() != "live stream: v2 downloads finished videos only" ||
		ErrDRM.Error() != "DRM-protected stream: not downloadable" {
		t.Errorf("the messages differ from the spec: %q, %q", ErrLive, ErrDRM)
	}
}

func TestBrokenPlaylists(t *testing.T) {
	u, _ := url.Parse(base + "x.m3u8")
	for name, c := range map[string]struct {
		data   string
		master bool
		want   string // in the error
	}{
		"web page":                {"<!doctype html><p>log in</p>", false, "not an HLS playlist"},
		"web page as master":      {"<!doctype html>", true, "not an HLS playlist"},
		"empty":                   {"", false, "not an HLS playlist"},
		"master read as media":    {"#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\na.m3u8\n", false, "master playlist"},
		"media read as master":    {"#EXTM3U\n#EXTINF:1,\na.ts\n#EXT-X-ENDLIST\n", true, "media playlist"},
		"range with no start":     {readFixture(t, "media_byterange_no_start.m3u8"), false, "byte range"},
		"bad duration":            {"#EXTM3U\n#EXTINF:abc,\na.ts\n#EXT-X-ENDLIST\n", false, "EXTINF"},
		"segment without EXTINF":  {"#EXTM3U\na.ts\n#EXT-X-ENDLIST\n", false, "EXTINF"},
		"second without EXTINF":   {"#EXTM3U\n#EXTINF:1,\na.ts\nb.ts\n#EXT-X-ENDLIST\n", false, `"b.ts" has no #EXTINF`},
		"variant without URI":     {"#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\n", true, "URI"},
		"bad IV":                  {"#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"k\",IV=0x12\n#EXTINF:1,\na.ts\n#EXT-X-ENDLIST\n", false, "IV"},
		"AES-128 without key URI": {"#EXTM3U\n#EXT-X-KEY:METHOD=AES-128\n#EXTINF:1,\na.ts\n#EXT-X-ENDLIST\n", false, "URI"},
		"unknown method":          {"#EXTM3U\n#EXT-X-KEY:METHOD=ROT13,URI=\"k\"\n#EXTINF:1,\na.ts\n#EXT-X-ENDLIST\n", false, "ROT13"},
		"no pieces":               {"#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXT-X-ENDLIST\n", false, "no segments"},
	} {
		var err error
		if c.master {
			_, err = ParseMaster(u, []byte(c.data))
		} else {
			_, err = ParseMedia(u, []byte(c.data))
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an error with %q", name, err, c.want)
		}
	}
}

// Windows line ends and a UTF-8 BOM (both seen from real servers) change nothing.
func TestCRLFAndBOM(t *testing.T) {
	u, data := fixture(t, "media_vod.m3u8")
	lf := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	bom := []byte{0xEF, 0xBB, 0xBF}
	crlf := append(bom, bytes.ReplaceAll(lf, []byte("\n"), []byte("\r\n"))...)
	a, err := ParseMedia(u, lf)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParseMedia(u, crlf)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("CRLF and BOM changed the result:\n%s\n%s", describePieces(a.Pieces), describePieces(b.Pieces))
	}
	if !IsMaster(append([]byte{0xEF, 0xBB, 0xBF}, readFixture(t, "master.m3u8")...)) {
		t.Error("IsMaster with a BOM = false")
	}
}

// Attribute lists: quoted values may hold commas and '=', and names are case-sensitive.
func TestAttributes(t *testing.T) {
	got, err := attributes(`BANDWIDTH=1,CODECS="a,b=c",URI="x?y=1&z=2",RESOLUTION=1x2,EMPTY=""`)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"BANDWIDTH": "1", "CODECS": "a,b=c", "URI": "x?y=1&z=2", "RESOLUTION": "1x2", "EMPTY": ""}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("attributes = %v, want %v", got, want)
	}
	for _, bad := range []string{`URI="unclosed`, `NOVALUE`, `A=1,,B=2`} {
		if _, err := attributes(bad); err == nil {
			t.Errorf("attributes(%q) accepted it", bad)
		}
	}
}

func readFixture(t *testing.T, name string) string {
	_, data := fixture(t, name)
	return string(data)
}

func describePieces(ps []Piece) string {
	var b strings.Builder
	for _, p := range ps {
		key := "-"
		if p.Key != nil {
			key = fmt.Sprintf("%s %s iv=%x", p.Key.Method, p.Key.URI, p.Key.IV)
		}
		fmt.Fprintf(&b, "  %s @%d+%d %vs init=%v seq=%d disc=%v key=%s\n",
			strings.TrimPrefix(p.URI, base), p.Offset, p.Length, p.Duration, p.Init, p.Sequence, p.Discontinuity, key)
	}
	return b.String()
}
