// SPDX-License-Identifier: GPL-3.0-or-later

// Package stream understands streamed videos (spec v2 contract 9): an HLS playlist or a DASH
// manifest becomes a list of pieces to download, which ffmpeg later joins into one file.
//
// This file is HLS (RFC 8216). It is pure: it reads playlists and never fetches anything. A master
// playlist lists the qualities (variants) and the separate audio tracks (renditions); Best picks
// one of each. A media playlist lists one track's segments; ParseMedia turns them into pieces.
package stream

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// The refusals of contract 9, word for word: they reach the user as the job's error.
var (
	ErrNotHLS = errors.New("not an HLS playlist")
	ErrLive   = errors.New("live stream: v2 downloads finished videos only")
	ErrDRM    = errors.New("DRM-protected stream: not downloadable")
)

// Master is a master playlist: the qualities on offer and the renditions they may use.
type Master struct {
	Variants   []Variant
	Renditions []Rendition // EXT-X-MEDIA: audio, subtitles, …
}

// Variant is one quality (#EXT-X-STREAM-INF): a media playlist and what it holds.
type Variant struct {
	URI              string // absolute
	Bandwidth        int64  // peak bits per second
	AverageBandwidth int64  // 0 when not given
	Width, Height    int    // 0 when not given (audio-only, or an old playlist)
	Codecs           string
	Audio            string // the GROUP-ID of its audio renditions; "" for none
}

// Rendition is an alternative track (#EXT-X-MEDIA).
type Rendition struct {
	Type     string // AUDIO, VIDEO, SUBTITLES or CLOSED-CAPTIONS
	GroupID  string
	Name     string
	Language string
	Default  bool
	URI      string // absolute; "" when the track is inside the variant itself
}

// Media is a media playlist: one track, as pieces in playing order.
type Media struct {
	Pieces   []Piece
	Duration float64 // seconds, the sum of the segments' durations
}

// Piece is one thing to download: a segment, or an init section (#EXT-X-MAP) that the segments
// after it need.
type Piece struct {
	URI           string // absolute
	Offset        int64  // the byte range: Length bytes from Offset
	Length        int64  // -1: the whole resource
	Duration      float64
	Init          bool  // an init section, not a segment
	Sequence      int64 // the media sequence number: AES-128's IV when the key gives none
	Discontinuity bool  // timestamps or encoding change here (#EXT-X-DISCONTINUITY)
	Key           *Key  // nil: not encrypted
}

// Key is an AES-128 key (#EXT-X-KEY). Only AES-128 with the plain key format gets this far: anything
// else is DRM, refused while parsing.
type Key struct {
	Method string // always "AES-128"
	URI    string // absolute; fetched like the browser's player would, kept in memory only
	IV     []byte // 16 bytes, or nil: the piece's Sequence is the IV
}

// IsMaster reports whether data is a master playlist (it has the tags only master playlists have).
func IsMaster(data []byte) bool {
	ls, err := lines(data)
	return err == nil && isMaster(ls)
}

func isMaster(ls []string) bool {
	for _, l := range ls {
		for _, tag := range []string{"#EXT-X-STREAM-INF:", "#EXT-X-I-FRAME-STREAM-INF:", "#EXT-X-MEDIA:", "#EXT-X-SESSION-KEY:"} {
			if strings.HasPrefix(l, tag) {
				return true
			}
		}
	}
	return false
}

// ParseMaster reads a master playlist served from base. It fails with ErrDRM when a session key
// says the stream is DRM-protected.
func ParseMaster(base *url.URL, data []byte) (*Master, error) {
	ls, err := lines(data)
	if err != nil {
		return nil, err
	}
	if !isMaster(ls) {
		return nil, errors.New("this is a media playlist, not a master playlist")
	}
	m := &Master{}
	for i := 0; i < len(ls); i++ {
		l := ls[i]
		tag, value, _ := strings.Cut(l, ":")
		switch tag {
		case "#EXT-X-STREAM-INF":
			v, err := variant(value)
			if err != nil {
				return nil, lineError(i, err)
			}
			// the URI is the next line that isn't a tag or a comment
			j := i + 1
			for j < len(ls) && (ls[j] == "" || strings.HasPrefix(ls[j], "#")) {
				j++
			}
			if j == len(ls) {
				return nil, lineError(i, errors.New("#EXT-X-STREAM-INF has no URI after it"))
			}
			if v.URI, err = resolve(base, ls[j]); err != nil {
				return nil, lineError(j, err)
			}
			m.Variants = append(m.Variants, v)
			i = j
		case "#EXT-X-MEDIA":
			r, err := rendition(base, value)
			if err != nil {
				return nil, lineError(i, err)
			}
			m.Renditions = append(m.Renditions, r)
		case "#EXT-X-SESSION-KEY":
			a, err := attributes(value)
			if err != nil {
				return nil, lineError(i, err)
			}
			if _, err := key(base, a); err != nil {
				return nil, keyError(i, err)
			}
		}
	}
	return m, nil
}

// ChooseBest chooses the highest quality (contract 9): the variant with the most pixels, then the highest
// BANDWIDTH; on a tie, the first listed. Its audio is the default rendition of its AUDIO group (the
// group's first when none is marked default); nil when it has no group, or when that rendition is
// inside the video already (no URI).
func (m *Master) ChooseBest() (Variant, *Rendition, error) {
	if len(m.Variants) == 0 {
		return Variant{}, nil, errors.New("the master playlist has no variant to download")
	}
	best := m.Variants[0]
	for _, v := range m.Variants[1:] {
		bp, vp := int64(best.Width)*int64(best.Height), int64(v.Width)*int64(v.Height)
		if vp > bp || vp == bp && v.Bandwidth > best.Bandwidth {
			best = v
		}
	}
	if best.Audio == "" {
		return best, nil, nil
	}
	var audio *Rendition
	for _, r := range m.Renditions {
		if r.Type != "AUDIO" || r.GroupID != best.Audio {
			continue
		}
		if audio == nil || r.Default && !audio.Default {
			audio = &r
		}
	}
	if audio == nil || audio.URI == "" {
		return best, nil, nil
	}
	return best, audio, nil
}

// ParseMedia reads a media playlist served from base. It fails with ErrLive when the playlist may
// still grow (no #EXT-X-ENDLIST), and with ErrDRM at the first key that needs a DRM system.
func ParseMedia(base *url.URL, data []byte) (*Media, error) {
	ls, err := lines(data)
	if err != nil {
		return nil, err
	}
	if isMaster(ls) {
		return nil, errors.New("this is a master playlist, not a media playlist")
	}
	var (
		m        = &Media{}
		seq      int64       // the next segment's media sequence number
		duration = -1.0      // from #EXTINF, for the next segment; -1: none yet
		rangeLen = int64(-1) // from #EXT-X-BYTERANGE, for the next segment; -1: none
		rangeOff = int64(-1) // its offset; -1: right after the previous range of the same URI
		disc     bool
		k        *Key
		section  *Piece               // the init section in force
		added    *Piece               // the init section last added as a piece
		ends     = map[string]int64{} // where each URI's last byte range ended
		ended    bool
	)
	for i, l := range ls {
		tag, value, _ := strings.Cut(l, ":")
		switch {
		case l == "":
		case tag == "#EXTINF":
			d, _, _ := strings.Cut(value, ",")
			f, err := strconv.ParseFloat(strings.TrimSpace(d), 64)
			if err != nil || f < 0 {
				return nil, lineError(i, fmt.Errorf("bad #EXTINF duration %q", d))
			}
			duration = f
		case tag == "#EXT-X-BYTERANGE":
			if rangeLen, rangeOff, err = byteRange(value); err != nil {
				return nil, lineError(i, err)
			}
		case l == "#EXT-X-DISCONTINUITY":
			disc = true
		case tag == "#EXT-X-MEDIA-SEQUENCE":
			if seq, err = strconv.ParseInt(value, 10, 64); err != nil {
				return nil, lineError(i, fmt.Errorf("bad #EXT-X-MEDIA-SEQUENCE %q", value))
			}
		case tag == "#EXT-X-KEY":
			a, err := attributes(value)
			if err != nil {
				return nil, lineError(i, err)
			}
			if k, err = key(base, a); err != nil {
				return nil, keyError(i, err)
			}
		case tag == "#EXT-X-MAP":
			p, err := initSection(base, value)
			if err != nil {
				return nil, lineError(i, err)
			}
			section = &p
		case l == "#EXT-X-ENDLIST":
			ended = true
		case strings.HasPrefix(l, "#"): // other tags and comments
		default: // a segment's URI
			if duration < 0 {
				return nil, lineError(i, fmt.Errorf("segment %q has no #EXTINF before it", l))
			}
			uri, err := resolve(base, l)
			if err != nil {
				return nil, lineError(i, err)
			}
			if section != nil && (added == nil || !sameRange(*section, *added)) {
				p := *section
				p.Sequence, p.Key = seq, k
				m.Pieces = append(m.Pieces, p)
				added = section
			}
			p := Piece{URI: uri, Length: -1, Duration: duration, Sequence: seq, Discontinuity: disc, Key: k}
			if rangeLen >= 0 {
				p.Length, p.Offset = rangeLen, rangeOff
				if rangeOff < 0 {
					end, ok := ends[uri]
					if !ok {
						return nil, lineError(i, fmt.Errorf("the byte range for %q has no start, and no earlier range to follow", l))
					}
					p.Offset = end
				}
				ends[uri] = p.Offset + p.Length
			}
			m.Pieces = append(m.Pieces, p)
			m.Duration += duration
			seq++
			duration, rangeLen, rangeOff, disc = -1, -1, -1, false
		}
	}
	if !ended {
		return nil, ErrLive
	}
	if len(m.Pieces) == 0 {
		return nil, errors.New("the playlist has no segments")
	}
	return m, nil
}

// key reads an EXT-X-KEY or EXT-X-SESSION-KEY: nil for METHOD=NONE, ErrDRM for anything a DRM
// system must decrypt, an AES-128 key otherwise.
func key(base *url.URL, a map[string]string) (*Key, error) {
	switch method := a["METHOD"]; method {
	case "NONE":
		return nil, nil
	case "SAMPLE-AES", "SAMPLE-AES-CTR":
		return nil, ErrDRM
	case "AES-128":
	default:
		return nil, fmt.Errorf("unsupported encryption METHOD=%s", method)
	}
	if f, ok := a["KEYFORMAT"]; ok && f != "identity" {
		return nil, ErrDRM // the key comes from a DRM system, not as plain bytes
	}
	if a["URI"] == "" {
		return nil, errors.New("an AES-128 key without a URI")
	}
	uri, err := resolve(base, a["URI"])
	if err != nil {
		return nil, err
	}
	k := &Key{Method: "AES-128", URI: uri}
	if iv, ok := a["IV"]; ok {
		h, found := strings.CutPrefix(strings.ToLower(iv), "0x")
		b, err := hex.DecodeString(h)
		if !found || err != nil || len(b) != 16 {
			return nil, fmt.Errorf("bad IV %q: want 0x and 32 hex digits", iv)
		}
		k.IV = b
	}
	return k, nil
}

func variant(value string) (Variant, error) {
	a, err := attributes(value)
	if err != nil {
		return Variant{}, err
	}
	v := Variant{Codecs: a["CODECS"], Audio: a["AUDIO"]}
	if v.Bandwidth, err = strconv.ParseInt(a["BANDWIDTH"], 10, 64); err != nil {
		return Variant{}, fmt.Errorf("bad BANDWIDTH %q", a["BANDWIDTH"])
	}
	if s, ok := a["AVERAGE-BANDWIDTH"]; ok {
		if v.AverageBandwidth, err = strconv.ParseInt(s, 10, 64); err != nil {
			return Variant{}, fmt.Errorf("bad AVERAGE-BANDWIDTH %q", s)
		}
	}
	if s, ok := a["RESOLUTION"]; ok {
		w, h, _ := strings.Cut(strings.ToLower(s), "x")
		var errW, errH error
		v.Width, errW = strconv.Atoi(w)
		v.Height, errH = strconv.Atoi(h)
		if errW != nil || errH != nil || v.Width < 0 || v.Height < 0 {
			return Variant{}, fmt.Errorf("bad RESOLUTION %q", s)
		}
	}
	return v, nil
}

func rendition(base *url.URL, value string) (Rendition, error) {
	a, err := attributes(value)
	if err != nil {
		return Rendition{}, err
	}
	r := Rendition{Type: a["TYPE"], GroupID: a["GROUP-ID"], Name: a["NAME"], Language: a["LANGUAGE"], Default: a["DEFAULT"] == "YES"}
	if a["URI"] != "" {
		if r.URI, err = resolve(base, a["URI"]); err != nil {
			return Rendition{}, err
		}
	}
	return r, nil
}

// initSection reads EXT-X-MAP: a URI and, maybe, a byte range (n@o; o defaults to 0, since an init
// section's range has nothing to do with the segments' ranges).
func initSection(base *url.URL, value string) (Piece, error) {
	a, err := attributes(value)
	if err != nil {
		return Piece{}, err
	}
	if a["URI"] == "" {
		return Piece{}, errors.New("#EXT-X-MAP without a URI")
	}
	p := Piece{Init: true, Length: -1}
	if p.URI, err = resolve(base, a["URI"]); err != nil {
		return Piece{}, err
	}
	if s, ok := a["BYTERANGE"]; ok {
		if p.Length, p.Offset, err = byteRange(s); err != nil {
			return Piece{}, err
		}
		p.Offset = max(p.Offset, 0)
	}
	return p, nil
}

// byteRange reads "n[@o]": n bytes from offset o; o is -1 when not given.
func byteRange(s string) (n, o int64, err error) {
	ns, offset, hasO := strings.Cut(s, "@")
	if n, err = strconv.ParseInt(ns, 10, 64); err != nil || n < 0 {
		return 0, 0, fmt.Errorf("bad byte range %q", s)
	}
	o = -1
	if hasO {
		if o, err = strconv.ParseInt(offset, 10, 64); err != nil || o < 0 {
			return 0, 0, fmt.Errorf("bad byte range %q", s)
		}
	}
	return n, o, nil
}

func sameRange(a, b Piece) bool {
	return a.URI == b.URI && a.Offset == b.Offset && a.Length == b.Length
}

// attributes reads an attribute list: NAME=VALUE pairs separated by commas, where a VALUE is either
// a "quoted string" (which may hold commas) or runs to the next comma.
func attributes(s string) (map[string]string, error) {
	a := map[string]string{}
	for s != "" {
		name, rest, ok := strings.Cut(s, "=")
		if !ok || name == "" || strings.Contains(name, ",") {
			return nil, fmt.Errorf("bad attribute list at %q", s)
		}
		var value string
		if quoted, isQuoted := strings.CutPrefix(rest, `"`); isQuoted {
			end := strings.IndexByte(quoted, '"')
			if end < 0 {
				return nil, fmt.Errorf("attribute %s: unclosed quote", name)
			}
			value, rest = quoted[:end], quoted[end+1:]
		} else if comma := strings.IndexByte(rest, ','); comma >= 0 {
			value, rest = rest[:comma], rest[comma:]
		} else {
			value, rest = rest, ""
		}
		a[name] = value
		if rest == "" {
			break
		}
		if rest[0] != ',' {
			return nil, fmt.Errorf("attribute %s: unexpected %q after its value", name, rest)
		}
		if s = rest[1:]; s == "" || s[0] == ',' {
			return nil, fmt.Errorf("bad attribute list: empty attribute after %s", name)
		}
	}
	return a, nil
}

// lines splits a playlist into trimmed lines, after checking it is one (#EXTM3U first). A UTF-8 BOM
// and Windows line ends are allowed.
func lines(data []byte) ([]string, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}) // the UTF-8 BOM
	ls := strings.Split(string(data), "\n")
	for i := range ls {
		ls[i] = strings.TrimSpace(ls[i])
	}
	for _, l := range ls {
		if l == "" {
			continue
		}
		if l != "#EXTM3U" {
			return nil, ErrNotHLS
		}
		return ls, nil
	}
	return nil, ErrNotHLS
}

func resolve(base *url.URL, ref string) (string, error) {
	u, err := base.Parse(ref)
	if err != nil {
		return "", fmt.Errorf("bad URI %q", ref)
	}
	return u.String(), nil
}

func lineError(i int, err error) error {
	return fmt.Errorf("line %d: %w", i+1, err)
}

// keyError keeps ErrDRM's message as the spec words it; other key problems get their line.
func keyError(i int, err error) error {
	if errors.Is(err, ErrDRM) {
		return err
	}
	return lineError(i, err)
}
