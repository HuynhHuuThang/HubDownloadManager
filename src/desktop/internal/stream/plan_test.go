// SPDX-License-Identifier: GPL-3.0-or-later

package stream

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// fakeFetch serves playlists from a map, by URL, and records what was asked for.
type fakeFetch struct {
	pages map[string]string
	asked []string
}

func (f *fakeFetch) get(_ context.Context, u string) ([]byte, string, error) {
	f.asked = append(f.asked, u)
	page, ok := f.pages[u]
	if !ok {
		return nil, "", fmt.Errorf("404 for %s", u)
	}
	return []byte(page), u, nil
}

const vod = "#EXTM3U\n#EXTINF:4,\na.ts\n#EXTINF:4,\nb.ts\n#EXTINF:2,\nc.ts\n#EXT-X-ENDLIST\n"

// An HLS master: the best variant's media playlist and its audio's are fetched, and become the two
// tracks.
func TestBuildHLSMaster(t *testing.T) {
	_, master := fixture(t, "master.m3u8")
	f := &fakeFetch{pages: map[string]string{
		base + "video/1080p-hi.m3u8": vod,
		base + "audio/en/index.m3u8": "#EXTM3U\n#EXTINF:5,\nx.aac\n#EXTINF:5,\ny.aac\n#EXT-X-ENDLIST\n",
	}}
	p, err := Build(context.Background(), f.get, base+"master.m3u8", master)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.asked) != 2 {
		t.Errorf("fetched %v, want the 1080p video and the English audio only", f.asked)
	}
	if p.Kind != "hls" || len(p.Tracks) != 2 || p.Tracks[0].Name != "video" || p.Tracks[1].Name != "audio" {
		t.Fatalf("plan = %+v", p)
	}
	if v := p.Tracks[0]; len(v.Pieces) != 3 || v.Pieces[0].URI != base+"video/a.ts" || v.Bandwidth != 5000000 || v.Duration != 10 {
		t.Errorf("video track = %+v", v)
	}
	if a := p.Tracks[1]; len(a.Pieces) != 2 || a.Pieces[1].URI != base+"audio/en/y.aac" {
		t.Errorf("audio track = %+v", a)
	}
	if p.Duration != 10 || p.PieceCount() != 5 || len(p.ID) != 16 {
		t.Errorf("duration %v, %d pieces, id %q", p.Duration, p.PieceCount(), p.ID)
	}
}

// A media playlist straight away is the one track; nothing more is fetched.
func TestBuildHLSMedia(t *testing.T) {
	f := &fakeFetch{}
	p, err := Build(context.Background(), f.get, base+"index.m3u8", []byte(vod))
	if err != nil || len(p.Tracks) != 1 || len(p.Tracks[0].Pieces) != 3 || len(f.asked) != 0 {
		t.Fatalf("plan = %+v, %v, fetched %v", p, err, f.asked)
	}
}

func TestBuildDASH(t *testing.T) {
	_, data := mpdFixture(t, "template_number.mpd")
	p, err := Build(context.Background(), (&fakeFetch{}).get, base+"template_number.mpd", data)
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != "dash" || len(p.Tracks) != 2 || p.Tracks[0].Name != "video" || p.Tracks[1].Name != "audio" ||
		p.Tracks[0].Bandwidth != 5000000 || p.Tracks[1].Bandwidth != 128000 || p.Duration != 21.5 {
		t.Fatalf("plan = %+v", p)
	}
	_, data = mpdFixture(t, "audio_only.mpd")
	if p, err := Build(context.Background(), (&fakeFetch{}).get, base+"a.mpd", data); err != nil || len(p.Tracks) != 1 || p.Tracks[0].Name != "audio" {
		t.Fatalf("audio only: %+v, %v", p, err)
	}
}

func TestBuildFailures(t *testing.T) {
	_, master := fixture(t, "master.m3u8")
	_, live := fixture(t, "media_live.m3u8")
	_, drm := mpdFixture(t, "drm_set.mpd")
	for name, c := range map[string]struct {
		data  string
		pages map[string]string
		want  error  // errors.Is
		text  string // or in the message
	}{
		"web page":           {data: "<!doctype html><title>Log in</title>", want: ErrNotStream},
		"live":               {data: string(live), want: ErrLive},
		"DRM":                {data: string(drm), want: ErrDRM},
		"variant missing":    {data: string(master), text: "the video playlist: 404"},
		"variant is live":    {data: string(master), pages: map[string]string{base + "video/1080p-hi.m3u8": string(live)}, want: ErrLive},
		"audio missing":      {data: string(master), pages: map[string]string{base + "video/1080p-hi.m3u8": vod}, text: "the audio playlist: 404"},
		"variant is a page":  {data: string(master), pages: map[string]string{base + "video/1080p-hi.m3u8": "<html>"}, want: ErrNotHLS},
		"MPD without tracks": {data: `<MPD xmlns="urn:mpeg:dash:schema:mpd:2011" mediaPresentationDuration="PT1S"><Period/></MPD>`, text: "no video or audio"},
	} {
		_, err := Build(context.Background(), (&fakeFetch{pages: c.pages}).get, base+"x", []byte(c.data))
		if err == nil || c.want != nil && !errors.Is(err, c.want) || c.text != "" && !strings.Contains(err.Error(), c.text) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The plan's ID stays when only the URLs' queries change (new signed tokens on every page load),
// and changes when the pieces do.
func TestPlanID(t *testing.T) {
	id := func(playlist string) string {
		p, err := Build(context.Background(), (&fakeFetch{}).get, base+"i.m3u8", []byte(playlist))
		if err != nil {
			t.Fatal(err)
		}
		return p.ID
	}
	a := id(vod)
	if b := id(strings.ReplaceAll(vod, ".ts", ".ts?token=new")); b != a {
		t.Errorf("new tokens changed the ID: %s, %s", a, b)
	}
	if b := id(strings.Replace(vod, "c.ts", "d.ts", 1)); b == a {
		t.Error("another piece kept the ID")
	}
	if b := id(strings.Replace(vod, "#EXTINF:2,\nc.ts\n", "", 1)); b == a {
		t.Error("one piece fewer kept the ID")
	}
}

func TestPieceFile(t *testing.T) {
	for _, c := range []struct {
		uri, want string
	}{
		{"https://x/seg-1.ts?sig=1", "video-00007.ts"},
		{"https://x/a/b/chunk.M4S", "video-00007.m4s"},
		{"https://x/init", "video-00007.bin"},
		{"https://x/v.mp4/", "video-00007.bin"},
		{"https://x/name.verylongext", "video-00007.bin"},
		{"https://x/name.t$s", "video-00007.bin"},
	} {
		if got := PieceFile("video", 7, Piece{URI: c.uri}); got != c.want {
			t.Errorf("PieceFile(%s) = %s, want %s", c.uri, got, c.want)
		}
	}
}
