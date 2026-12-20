// SPDX-License-Identifier: GPL-3.0-or-later

package stream

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ErrNotStream: what the URL sent is neither an HLS playlist nor a DASH manifest (a login page, an
// error page).
var ErrNotStream = errors.New("not an HLS playlist or a DASH manifest (a login or error page?)")

// Plan is what a stream job downloads: the main track (the video, or the only track) and, when
// the stream keeps it apart, the audio.
type Plan struct {
	Kind     string // "hls" or "dash"
	Tracks   []PlanTrack
	Duration float64 // seconds, the longest track's
	// ID names the choice and its pieces. Building the plan again after a restart gives the same ID
	// while the stream is the same; another ID means the pieces already on disk belong to
	// something else and must not be mixed in.
	ID string
}

// PlanTrack is one track's pieces, in playing order.
type PlanTrack struct {
	Name      string // "video" or "audio": the start of its piece files' names
	Pieces    []Piece
	Duration  float64
	Bandwidth int64 // bits per second as the playlist says, for the size estimate; 0 when unknown
}

// Fetcher reads a playlist or a manifest: its bytes and its URL after redirects.
type Fetcher func(ctx context.Context, rawURL string) (data []byte, finalURL string, err error)

// Build reads a playlist or manifest (data, served from rawURL after redirects) and chooses what
// to download (contract 9). For an HLS master playlist, it fetches the chosen variant's media
// playlist and its audio's.
func Build(ctx context.Context, fetch Fetcher, rawURL string, data []byte) (*Plan, error) {
	base, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("bad URL: %w", err)
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
	var p *Plan
	switch {
	case bytes.HasPrefix(trimmed, []byte("#EXTM3U")):
		p, err = buildHLS(ctx, fetch, base, data)
	case bytes.Contains(trimmed[:min(len(trimmed), 4096)], []byte("<MPD")):
		p, err = buildDASH(base, data)
	default:
		return nil, ErrNotStream
	}
	if err != nil {
		return nil, err
	}
	for _, t := range p.Tracks {
		p.Duration = max(p.Duration, t.Duration)
	}
	p.ID = planID(p)
	return p, nil
}

func buildHLS(ctx context.Context, fetch Fetcher, base *url.URL, data []byte) (*Plan, error) {
	p := &Plan{Kind: "hls"}
	if !IsMaster(data) {
		m, err := ParseMedia(base, data)
		if err != nil {
			return nil, err
		}
		p.Tracks = []PlanTrack{{Name: "video", Pieces: m.Pieces, Duration: m.Duration}}
		return p, nil
	}
	master, err := ParseMaster(base, data)
	if err != nil {
		return nil, err
	}
	v, a, err := master.ChooseBest()
	if err != nil {
		return nil, err
	}
	media := func(name, uri string, bandwidth int64) error {
		data, final, err := fetch(ctx, uri)
		if err != nil {
			return fmt.Errorf("the %s playlist: %w", name, err)
		}
		u, err := url.Parse(final)
		if err != nil {
			return err
		}
		m, err := ParseMedia(u, data)
		if err != nil {
			return fmt.Errorf("the %s playlist: %w", name, err)
		}
		p.Tracks = append(p.Tracks, PlanTrack{Name: name, Pieces: m.Pieces, Duration: m.Duration, Bandwidth: bandwidth})
		return nil
	}
	if err := media("video", v.URI, v.Bandwidth); err != nil {
		return nil, err
	}
	if a != nil {
		if err := media("audio", a.URI, 0); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func buildDASH(base *url.URL, data []byte) (*Plan, error) {
	m, err := ParseMPD(base, data)
	if err != nil {
		return nil, err
	}
	main, audio, err := m.ChooseBest()
	if err != nil {
		return nil, err
	}
	p := &Plan{Kind: "dash"}
	track := func(t Track) PlanTrack {
		name := t.Representations[0].Kind // "video", or "audio" for an audio-only stream
		return PlanTrack{Name: name, Pieces: t.Pieces, Duration: t.Duration, Bandwidth: t.Representations[0].Bandwidth}
	}
	p.Tracks = append(p.Tracks, track(main))
	if audio != nil {
		p.Tracks = append(p.Tracks, track(*audio))
	}
	return p, nil
}

// planID hashes what makes pieces interchangeable: each track's name and its pieces' paths and
// byte ranges. Queries are left out: signed URLs get new tokens every time the page loads, for
// the same pieces.
func planID(p *Plan) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\n", p.Kind)
	for _, t := range p.Tracks {
		fmt.Fprintf(h, "track %s %d\n", t.Name, len(t.Pieces))
		for _, piece := range t.Pieces {
			uri := piece.URI
			if u, err := url.Parse(uri); err == nil {
				uri = u.Host + u.Path
			}
			fmt.Fprintf(h, "%s %d %d %t\n", uri, piece.Offset, piece.Length, piece.Init)
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// PieceCount is how many pieces the plan has.
func (p *Plan) PieceCount() int {
	n := 0
	for _, t := range p.Tracks {
		n += len(t.Pieces)
	}
	return n
}

// PieceFile is the name of a piece's file in the .parts folder: the track, its position, and its
// URL's extension (ffmpeg looks at it), like "video-00042.ts".
func PieceFile(track string, i int, p Piece) string {
	ext := ".bin"
	if u, err := url.Parse(p.URI); err == nil {
		if e := strings.ToLower(pathExt(u.Path)); len(e) >= 2 && len(e) <= 5 && isAlphanumeric(e[1:]) {
			ext = e
		}
	}
	return fmt.Sprintf("%s-%05d%s", track, i, ext)
}

func pathExt(p string) string {
	if i := strings.LastIndexAny(p, "./"); i >= 0 && p[i] == '.' {
		return p[i:]
	}
	return ""
}

func isAlphanumeric(s string) bool {
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}
