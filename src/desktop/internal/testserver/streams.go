// SPDX-License-Identifier: GPL-3.0-or-later

package testserver

import (
	"fmt"
	"strings"
)

// Stream is a generated HLS or DASH stream: a video track and, maybe, a separate audio track, each
// in pieces of 2 seconds.
type Stream struct {
	URL          string   // what to download: the master playlist or the manifest
	Video, Audio [][]byte // each piece's bytes
	Pieces       []string // every piece's path on the server, for counting what was sent
	Playlists    []string // every playlist's or manifest's path
}

// Bytes is the total size of the stream's pieces.
func (st *Stream) Bytes() int {
	n := 0
	for _, p := range append(st.Video, st.Audio...) {
		n += len(p)
	}
	return n
}

// Split cuts content into n pieces of nearly the same size.
func Split(content []byte, n int) [][]byte {
	var out [][]byte
	for i := range n {
		out = append(out, content[len(content)*i/n:len(content)*(i+1)/n])
	}
	return out
}

// HLS serves a stream under dir: dir/master.m3u8 with one variant (and an audio rendition when
// audio isn't nil), the media playlists dir/video.m3u8 and dir/audio.m3u8, and the pieces
// dir/v<i>.ts and dir/a<i>.aac. Each piece is served as piece says (its Content is replaced);
// the playlists get piece's cookie and Referer requirements only.
func (s *Server) HLS(dir string, video, audio [][]byte, piece File) *Stream {
	st := &Stream{Video: video, Audio: audio}
	media := func(name, prefix, ext string, pieces [][]byte) {
		var b strings.Builder
		b.WriteString("#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:2\n#EXT-X-PLAYLIST-TYPE:VOD\n")
		for i, p := range pieces {
			path := fmt.Sprintf("%s/%s%d%s", dir, prefix, i, ext)
			s.handlePiece(path, p, piece)
			st.Pieces = append(st.Pieces, path)
			fmt.Fprintf(&b, "#EXTINF:2.000,\n%s%d%s\n", prefix, i, ext)
		}
		b.WriteString("#EXT-X-ENDLIST\n")
		s.handlePlaylist(st, dir+"/"+name, b.String(), "application/vnd.apple.mpegurl", piece)
	}
	media("video.m3u8", "v", ".ts", video)
	master := "#EXTM3U\n"
	if audio != nil {
		media("audio.m3u8", "a", ".aac", audio)
		master += `#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="aud",NAME="Main",DEFAULT=YES,URI="audio.m3u8"` + "\n" +
			`#EXT-X-STREAM-INF:BANDWIDTH=800000,RESOLUTION=1280x720,AUDIO="aud"` + "\nvideo.m3u8\n"
	} else {
		master += "#EXT-X-STREAM-INF:BANDWIDTH=800000,RESOLUTION=1280x720\nvideo.m3u8\n"
	}
	st.URL = s.handlePlaylist(st, dir+"/master.m3u8", master, "application/vnd.apple.mpegurl", piece)
	return st
}

// DASH serves the same as HLS as a DASH manifest, dir/manifest.mpd, with numbered segments
// dir/v<n>.m4s and dir/a<n>.m4s from 1 (no init sections).
func (s *Server) DASH(dir string, video, audio [][]byte, piece File) *Stream {
	st := &Stream{Video: video, Audio: audio}
	set := func(mime, prefix string, pieces [][]byte, rep string) string {
		for i, p := range pieces {
			path := fmt.Sprintf("%s/%s%d.m4s", dir, prefix, i+1)
			s.handlePiece(path, p, piece)
			st.Pieces = append(st.Pieces, path)
		}
		return fmt.Sprintf(`<AdaptationSet mimeType="%s"><SegmentTemplate timescale="1" duration="2" media="%s$Number$.m4s"/>%s</AdaptationSet>`,
			mime, prefix, rep)
	}
	body := set("video/mp4", "v", video, `<Representation id="v" bandwidth="800000" width="1280" height="720"/>`)
	if audio != nil {
		body += set("audio/mp4", "a", audio, `<Representation id="a" bandwidth="128000"/>`)
	}
	mpd := fmt.Sprintf(`<?xml version="1.0"?><MPD xmlns="urn:mpeg:dash:schema:mpd:2011" type="static" mediaPresentationDuration="PT%dS"><Period>%s</Period></MPD>`,
		2*len(video), body)
	st.URL = s.handlePlaylist(st, dir+"/manifest.mpd", mpd, "application/dash+xml", piece)
	return st
}

func (s *Server) handlePiece(path string, content []byte, like File) {
	f := like
	f.Content = content
	s.Handle(path, &f)
}

func (s *Server) handlePlaylist(st *Stream, path, body, contentType string, like File) string {
	st.Playlists = append(st.Playlists, path)
	return s.Handle(path, &File{Content: []byte(body), ContentType: contentType,
		RequireCookie: like.RequireCookie, RequireReferer: like.RequireReferer})
}
