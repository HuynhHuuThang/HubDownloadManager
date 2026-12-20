// SPDX-License-Identifier: GPL-3.0-or-later

package stream

// DASH (ISO/IEC 23009-1), pure like hls.go. An MPD lists periods (one after another in time); a
// period lists adaptation sets (the same content in several qualities: video, audio, subtitles);
// each holds representations (one quality each). How a representation's segments are addressed
// comes in four styles, all turned into the same Pieces as HLS:
//
//   - SegmentTemplate with a duration: numbered segments, as many as the period needs;
//   - SegmentTemplate with a SegmentTimeline: each segment's start time and length are listed;
//   - SegmentList: each segment's URL or byte range is listed;
//   - SegmentBase, or nothing but a BaseURL: the representation is one file.

import (
	"cmp"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
)

// ErrNotDASH: the data isn't an MPD (a login page, say).
var ErrNotDASH = errors.New("not a DASH manifest")

// maxSegments stops a manifest (a broken one, or a hostile one) from listing billions of pieces:
// a 10-hour video in 1 s segments is 36 000.
const maxSegments = 1_000_000

// MPD is a DASH manifest: its periods, each with the representations a player may use.
type MPD struct {
	Duration float64 // mediaPresentationDuration, seconds; 0 when not given
	Periods  []Period
}

// Period is one stretch of the presentation.
type Period struct {
	Start    float64 // seconds from the presentation's start
	Duration float64 // seconds; -1 when the manifest doesn't say
	// The video and audio representations, in manifest order. Subtitles, and sets or
	// representations with an EssentialProperty (which a player must skip when it doesn't know it,
	// like trick-play tracks), are left out.
	Representations []Representation
}

// Representation is one quality of one track.
type Representation struct {
	ID            string
	Kind          string // "video" or "audio"
	MimeType      string
	Codecs        string
	Bandwidth     int64
	Width, Height int // 0 for audio

	src *source // where its pieces come from
}

// Track is what Best chooses: one representation per period, and their pieces in playing order.
type Track struct {
	Representations []Representation
	Pieces          []Piece
	Duration        float64 // seconds, the sum of the segments' durations
}

// source is what a representation needs to list its pieces: its own element, the elements it
// inherits from, its base URL and its period's timing.
type source struct {
	period   *xmlPeriod
	set      *xmlSet
	rep      *xmlRep
	base     *url.URL
	duration float64 // the period's, -1 when unknown
	n        int     // the period's position, from 1, for messages
}

// ParseMPD reads a manifest served from base. It fails with ErrDRM when anything in it is
// protected (ContentProtection), and with ErrLive for a live manifest (type="dynamic").
func ParseMPD(base *url.URL, data []byte) (*MPD, error) {
	var x xmlMPD
	if err := xml.Unmarshal(data, &x); err != nil {
		return nil, ErrNotDASH
	}
	for _, p := range x.Periods {
		for _, s := range p.Sets {
			if len(s.Protection) > 0 {
				return nil, ErrDRM
			}
			for _, r := range s.Reps {
				if len(r.Protection) > 0 {
					return nil, ErrDRM
				}
			}
		}
	}
	if x.Type == "dynamic" {
		return nil, ErrLive
	}
	if len(x.Periods) == 0 {
		return nil, errors.New("the manifest has no Period")
	}
	m := &MPD{}
	var err error
	if x.Duration != "" {
		if m.Duration, err = isoDuration(x.Duration); err != nil {
			return nil, fmt.Errorf("bad duration %q in mediaPresentationDuration: %w", x.Duration, err)
		}
	}
	mpdBase, err := baseURL(base, x.BaseURL)
	if err != nil {
		return nil, err
	}
	starts, durations, err := periodTimes(x.Periods, m.Duration)
	if err != nil {
		return nil, err
	}
	for i := range x.Periods {
		xp := &x.Periods[i]
		if xp.Href != "" {
			return nil, fmt.Errorf("period %d is remote (xlink:href): not supported", i+1)
		}
		p := Period{Start: starts[i], Duration: durations[i]}
		pBase, err := baseURL(mpdBase, xp.BaseURL)
		if err != nil {
			return nil, err
		}
		for j := range xp.Sets {
			xs := &xp.Sets[j]
			if len(xs.Essential) > 0 {
				continue
			}
			sBase, err := baseURL(pBase, xs.BaseURL)
			if err != nil {
				return nil, err
			}
			for k := range xs.Reps {
				xr := &xs.Reps[k]
				if len(xr.Essential) > 0 {
					continue
				}
				rBase, err := baseURL(sBase, xr.BaseURL)
				if err != nil {
					return nil, err
				}
				r := Representation{
					ID: xr.ID, MimeType: cmp.Or(xr.MimeType, xs.MimeType), Codecs: cmp.Or(xr.Codecs, xs.Codecs),
					Bandwidth: xr.Bandwidth, Width: cmp.Or(xr.Width, xs.Width), Height: cmp.Or(xr.Height, xs.Height),
					src: &source{period: xp, set: xs, rep: xr, base: rBase, duration: durations[i], n: i + 1},
				}
				r.Kind = kind(xs.ContentType, r.MimeType, r.Width)
				if r.Kind == "video" || r.Kind == "audio" {
					p.Representations = append(p.Representations, r)
				}
			}
		}
		m.Periods = append(m.Periods, p)
	}
	return m, nil
}

// ChooseBest chooses the highest quality in every period (contract 9): the video representation with the
// most pixels, then the highest bandwidth, and the audio one with the highest bandwidth. The first
// period decides the shape: with video, main is the video and audio the separate audio (nil when
// there is none); without, main is the best audio. Every later period must have the same tracks.
// A later period's first piece is marked as a discontinuity.
func (m *MPD) ChooseBest() (main Track, audio *Track, err error) {
	var a Track
	mainKind, withAudio := "", false
	for i, p := range m.Periods {
		v, au := bestOf(p.Representations, "video"), bestOf(p.Representations, "audio")
		if i == 0 {
			switch {
			case v != nil:
				mainKind, withAudio = "video", au != nil
			case au != nil:
				mainKind = "audio"
			default:
				return Track{}, nil, errors.New("the manifest has no video or audio to download")
			}
		}
		chosen := v
		if mainKind == "audio" {
			chosen = au
		}
		if chosen == nil {
			return Track{}, nil, fmt.Errorf("period %d has no %s", i+1, mainKind)
		}
		if err := main.add(*chosen, i > 0); err != nil {
			return Track{}, nil, err
		}
		if withAudio {
			if au == nil {
				return Track{}, nil, fmt.Errorf("period %d has no audio", i+1)
			}
			if err := a.add(*au, i > 0); err != nil {
				return Track{}, nil, err
			}
		}
	}
	if withAudio {
		audio = &a
	}
	return main, audio, nil
}

func (t *Track) add(r Representation, discontinuity bool) error {
	ps, err := r.src.pieces()
	if err != nil {
		return fmt.Errorf("period %d, representation %q: %w", r.src.n, r.ID, err)
	}
	if discontinuity && len(ps) > 0 {
		ps[0].Discontinuity = true
	}
	t.Representations = append(t.Representations, r)
	t.Pieces = append(t.Pieces, ps...)
	for _, p := range ps {
		t.Duration += p.Duration
	}
	return nil
}

// bestOf returns the best representation of a kind, or nil; on a tie, the first listed.
func bestOf(reps []Representation, k string) *Representation {
	var best *Representation
	for i := range reps {
		r := &reps[i]
		if r.Kind != k {
			continue
		}
		if best == nil {
			best = r
			continue
		}
		better := r.Bandwidth > best.Bandwidth
		if rp, bp := int64(r.Width)*int64(r.Height), int64(best.Width)*int64(best.Height); k == "video" && rp != bp {
			better = rp > bp // pixels first; bandwidth only between equal sizes
		}
		if better {
			best = r
		}
	}
	return best
}

// pieces lists a representation's pieces, by the addressing style it uses.
func (s *source) pieces() ([]Piece, error) {
	if t := mergeTemplates(s.period.Template, s.set.Template, s.rep.Template); t != nil {
		return s.templatePieces(t)
	}
	for _, l := range []*xmlSegmentList{s.rep.List, s.set.List, s.period.List} {
		if l != nil {
			return s.listPieces(l)
		}
	}
	// SegmentBase (indexRange points at the file's own index), or just a BaseURL: the whole file is
	// one piece. Its init section and index are inside it, so nothing else needs fetching.
	return []Piece{{URI: s.base.String(), Length: -1, Duration: max(s.duration, 0)}}, nil
}

func (s *source) templatePieces(t *xmlTemplate) ([]Piece, error) {
	if t.Media == "" {
		return nil, errors.New("SegmentTemplate without media")
	}
	timescale, start := deref(t.Timescale, 1), deref(t.StartNumber, 1)
	if timescale <= 0 {
		return nil, fmt.Errorf("SegmentTemplate timescale %d", timescale)
	}
	vars := templateVars{id: s.rep.ID, bandwidth: s.rep.Bandwidth}
	var ps []Piece
	if t.Initialization != "" {
		p, err := s.templatePiece(vars, t.Initialization)
		if err != nil {
			return nil, err
		}
		p.Init, p.Sequence = true, start
		ps = append(ps, p)
	}
	segment := func(number, time, d int64) error {
		if len(ps) > maxSegments {
			return errors.New("too many segments")
		}
		vars.number, vars.time = number, time
		p, err := s.templatePiece(vars, t.Media)
		if err != nil {
			return err
		}
		p.Duration, p.Sequence = float64(d)/float64(timescale), number
		ps = append(ps, p)
		return nil
	}
	switch {
	case t.Timeline != nil:
		end := int64(-1) // where the period ends, in the timescale; -1: unknown
		if s.duration >= 0 {
			end = deref(t.PresentationTimeOffset, 0) + int64(math.Round(s.duration*float64(timescale)))
		}
		number, time := start, int64(0)
		for i, x := range t.Timeline.S {
			if x.T != nil {
				time = *x.T
			}
			if x.D <= 0 {
				return nil, fmt.Errorf("a SegmentTimeline entry with duration %d", x.D)
			}
			repeats := x.R // r more after the first
			if repeats < 0 {
				// until the next entry's start, or the period's end
				limit := end
				if i+1 < len(t.Timeline.S) && t.Timeline.S[i+1].T != nil {
					limit = *t.Timeline.S[i+1].T
				}
				if limit < 0 {
					return nil, errors.New(`r="-1" in a period whose length the manifest doesn't give`)
				}
				repeats = (limit-time+x.D-1)/x.D - 1
			}
			for range repeats + 1 {
				if err := segment(number, time, x.D); err != nil {
					return nil, err
				}
				number, time = number+1, time+x.D
			}
		}
	case t.Duration != nil && *t.Duration > 0:
		if s.duration < 0 {
			return nil, fmt.Errorf("the manifest doesn't say how long period %d is, so its number of segments is unknown", s.n)
		}
		d := *t.Duration
		total := int64(math.Round(s.duration * float64(timescale))) // the period, in the timescale
		count := (total + d - 1) / d
		if count > maxSegments {
			return nil, errors.New("too many segments")
		}
		for i := range count {
			if err := segment(start+i, i*d, min(d, total-i*d)); err != nil {
				return nil, err
			}
		}
	default:
		return nil, errors.New("SegmentTemplate has neither duration nor SegmentTimeline")
	}
	return ps, nil
}

func (s *source) templatePiece(vars templateVars, template string) (Piece, error) {
	ref, err := vars.expand(template)
	if err != nil {
		return Piece{}, err
	}
	uri, err := resolve(s.base, ref)
	return Piece{URI: uri, Length: -1}, err
}

func (s *source) listPieces(l *xmlSegmentList) ([]Piece, error) {
	timescale, start := deref(l.Timescale, 1), deref(l.StartNumber, 1)
	if timescale <= 0 {
		return nil, fmt.Errorf("SegmentList timescale %d", timescale)
	}
	dur := float64(deref(l.Duration, 0)) / float64(timescale)
	if len(l.URLs) > maxSegments {
		return nil, errors.New("too many segments")
	}
	piece := func(ref, byteRange string) (Piece, error) {
		p := Piece{URI: s.base.String(), Length: -1}
		if ref != "" {
			var err error
			if p.URI, err = resolve(s.base, ref); err != nil {
				return Piece{}, err
			}
		}
		if byteRange != "" {
			var err error
			if p.Offset, p.Length, err = dashRange(byteRange); err != nil {
				return Piece{}, err
			}
		}
		return p, nil
	}
	var ps []Piece
	if l.Init != nil {
		p, err := piece(l.Init.SourceURL, l.Init.Range)
		if err != nil {
			return nil, err
		}
		p.Init, p.Sequence = true, start
		ps = append(ps, p)
	}
	for i, u := range l.URLs {
		p, err := piece(u.Media, u.MediaRange)
		if err != nil {
			return nil, err
		}
		p.Duration, p.Sequence = dur, start+int64(i)
		ps = append(ps, p)
	}
	return ps, nil
}

// dashRange reads "first-last" (both included) as an offset and a length.
func dashRange(s string) (offset, length int64, err error) {
	a, b, ok := strings.Cut(s, "-")
	first, err1 := strconv.ParseInt(a, 10, 64)
	last, err2 := strconv.ParseInt(b, 10, 64)
	if !ok || err1 != nil || err2 != nil || first < 0 || last < first {
		return 0, 0, fmt.Errorf("bad byte range %q", s)
	}
	return first, last - first + 1, nil
}

// templateVars are the values a SegmentTemplate's $Identifier$s stand for.
type templateVars struct {
	id                      string
	bandwidth, number, time int64
}

// expand fills in a template: $RepresentationID$, $Number$, $Time$ and $Bandwidth$, the numbers
// optionally with a width ($Number%05d$), and $$ for a dollar sign.
func (v templateVars) expand(s string) (string, error) {
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '$')
		if i < 0 {
			b.WriteString(s)
			return b.String(), nil
		}
		b.WriteString(s[:i])
		name, rest, ok := strings.Cut(s[i+1:], "$")
		if !ok {
			return "", fmt.Errorf("template %q has a $ that isn't closed", s)
		}
		s = rest
		if name == "" {
			b.WriteByte('$')
			continue
		}
		ident, format, hasFormat := strings.Cut(name, "%")
		var n int64
		switch ident {
		case "RepresentationID":
			if hasFormat {
				return "", fmt.Errorf("$%s$: a width only goes with a number", name)
			}
			b.WriteString(v.id)
			continue
		case "Number":
			n = v.number
		case "Time":
			n = v.time
		case "Bandwidth":
			n = v.bandwidth
		default:
			return "", fmt.Errorf("unknown template variable $%s$", name)
		}
		width := 0
		if hasFormat {
			w, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(format, "0"), "d"))
			if !strings.HasPrefix(format, "0") || !strings.HasSuffix(format, "d") || err != nil || w < 1 {
				return "", fmt.Errorf("$%s$: the only format is %%0<width>d", name)
			}
			width = w
		}
		fmt.Fprintf(&b, "%0*d", width, n)
	}
}

// isoDuration reads an ISO 8601 duration as DASH uses it: PnDTnHnMnS, any part optional, seconds
// with a fraction. Years and months have no fixed length, so they are refused.
func isoDuration(s string) (float64, error) {
	rest, ok := strings.CutPrefix(s, "P")
	if !ok || rest == "" {
		return 0, fmt.Errorf("%q is not an ISO 8601 duration", s)
	}
	date, clock, hasT := strings.Cut(rest, "T")
	if hasT && clock == "" {
		return 0, fmt.Errorf("%q: nothing after T", s)
	}
	total := 0.0
	read := func(part string, units map[byte]float64) error {
		for part != "" {
			i := strings.IndexFunc(part, func(r rune) bool { return r >= 'A' && r <= 'Z' })
			if i <= 0 {
				return fmt.Errorf("%q is not an ISO 8601 duration", s)
			}
			mult, ok := units[part[i]]
			if !ok {
				return fmt.Errorf("%q: unit %c isn't supported (years and months have no fixed length)", s, part[i])
			}
			f, err := strconv.ParseFloat(part[:i], 64)
			if err != nil || f < 0 {
				return fmt.Errorf("%q: bad number %q", s, part[:i])
			}
			total += f * mult
			part = part[i+1:]
		}
		return nil
	}
	if err := read(date, map[byte]float64{'D': 86400}); err != nil {
		return 0, err
	}
	if err := read(clock, map[byte]float64{'H': 3600, 'M': 60, 'S': 1}); err != nil {
		return 0, err
	}
	return total, nil
}

// periodTimes works out each period's start and length, in seconds (-1: unknown). A period without
// a start follows the one before; one without a duration lasts until the next one starts or, if it
// is the last, until the presentation ends.
func periodTimes(ps []xmlPeriod, total float64) (starts, durations []float64, err error) {
	starts, durations = make([]float64, len(ps)), make([]float64, len(ps))
	read := func(i int, s, what string) (float64, bool, error) {
		if s == "" {
			return 0, false, nil
		}
		f, err := isoDuration(s)
		if err != nil {
			return 0, false, fmt.Errorf("period %d: bad %s: %w", i+1, what, err)
		}
		return f, true, nil
	}
	for i := range ps {
		start, ok, err := read(i, ps[i].Start, "start")
		if err != nil {
			return nil, nil, err
		}
		if !ok && i > 0 {
			if durations[i-1] < 0 {
				return nil, nil, fmt.Errorf("period %d: its start is unknown", i+1)
			}
			start = starts[i-1] + durations[i-1]
		}
		starts[i] = start
		d, ok, err := read(i, ps[i].Duration, "duration")
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			d = -1
		}
		durations[i] = d
	}
	for i := range ps {
		if durations[i] >= 0 {
			continue
		}
		if i+1 < len(ps) && ps[i+1].Start != "" {
			durations[i] = starts[i+1] - starts[i]
		} else if i == len(ps)-1 && total > 0 {
			durations[i] = total - starts[i]
		}
	}
	return starts, durations, nil
}

// kind says what a representation holds, from its set's contentType or its MIME type; a
// representation with a width and nothing else to go on is video.
func kind(contentType, mimeType string, width int) string {
	if contentType != "" {
		return contentType
	}
	if k, _, ok := strings.Cut(mimeType, "/"); ok {
		return k
	}
	if width > 0 {
		return "video"
	}
	return ""
}

// baseURL resolves the first BaseURL of an element against its parent's; none keeps the parent's.
func baseURL(parent *url.URL, bases []string) (*url.URL, error) {
	if len(bases) == 0 || strings.TrimSpace(bases[0]) == "" {
		return parent, nil
	}
	u, err := parent.Parse(strings.TrimSpace(bases[0]))
	if err != nil {
		return nil, fmt.Errorf("bad BaseURL %q", bases[0])
	}
	return u, nil
}

// mergeTemplates combines SegmentTemplates from the outermost level to the innermost: each
// attribute the inner one gives wins. nil when no level has one.
func mergeTemplates(levels ...*xmlTemplate) *xmlTemplate {
	var m *xmlTemplate
	for _, t := range levels {
		if t == nil {
			continue
		}
		if m == nil {
			m = &xmlTemplate{}
		}
		m.Media = cmp.Or(t.Media, m.Media)
		m.Initialization = cmp.Or(t.Initialization, m.Initialization)
		for _, f := range []struct{ dst, src **int64 }{
			{&m.StartNumber, &t.StartNumber}, {&m.Timescale, &t.Timescale}, {&m.Duration, &t.Duration},
			{&m.PresentationTimeOffset, &t.PresentationTimeOffset},
		} {
			if *f.src != nil {
				*f.dst = *f.src
			}
		}
		if t.Timeline != nil {
			m.Timeline = t.Timeline
		}
	}
	return m
}

// deref returns *p, or def when the attribute was absent.
func deref(p *int64, def int64) int64 {
	if p == nil {
		return def
	}
	return *p
}

// The XML, as far as HubDownload reads it. Element and attribute names match whatever namespace
// they are in, as encoding/xml does when the tag names none.
type (
	xmlMPD struct {
		XMLName  xml.Name    `xml:"MPD"`
		Type     string      `xml:"type,attr"`
		Duration string      `xml:"mediaPresentationDuration,attr"`
		BaseURL  []string    `xml:"BaseURL"`
		Periods  []xmlPeriod `xml:"Period"`
	}
	xmlPeriod struct {
		Start    string          `xml:"start,attr"`
		Duration string          `xml:"duration,attr"`
		Href     string          `xml:"http://www.w3.org/1999/xlink href,attr"`
		BaseURL  []string        `xml:"BaseURL"`
		Template *xmlTemplate    `xml:"SegmentTemplate"`
		List     *xmlSegmentList `xml:"SegmentList"`
		Sets     []xmlSet        `xml:"AdaptationSet"`
	}
	xmlSet struct {
		ContentType string          `xml:"contentType,attr"`
		MimeType    string          `xml:"mimeType,attr"`
		Codecs      string          `xml:"codecs,attr"`
		Width       int             `xml:"width,attr"`
		Height      int             `xml:"height,attr"`
		BaseURL     []string        `xml:"BaseURL"`
		Template    *xmlTemplate    `xml:"SegmentTemplate"`
		List        *xmlSegmentList `xml:"SegmentList"`
		Protection  []struct{}      `xml:"ContentProtection"`
		Essential   []struct{}      `xml:"EssentialProperty"`
		Reps        []xmlRep        `xml:"Representation"`
	}
	xmlRep struct {
		ID         string          `xml:"id,attr"`
		MimeType   string          `xml:"mimeType,attr"`
		Codecs     string          `xml:"codecs,attr"`
		Bandwidth  int64           `xml:"bandwidth,attr"`
		Width      int             `xml:"width,attr"`
		Height     int             `xml:"height,attr"`
		BaseURL    []string        `xml:"BaseURL"`
		Template   *xmlTemplate    `xml:"SegmentTemplate"`
		List       *xmlSegmentList `xml:"SegmentList"`
		Protection []struct{}      `xml:"ContentProtection"`
		Essential  []struct{}      `xml:"EssentialProperty"`
	}
	xmlTemplate struct {
		Media                  string       `xml:"media,attr"`
		Initialization         string       `xml:"initialization,attr"`
		StartNumber            *int64       `xml:"startNumber,attr"`
		Timescale              *int64       `xml:"timescale,attr"`
		Duration               *int64       `xml:"duration,attr"`
		PresentationTimeOffset *int64       `xml:"presentationTimeOffset,attr"`
		Timeline               *xmlTimeline `xml:"SegmentTimeline"`
	}
	xmlTimeline struct {
		S []xmlS `xml:"S"`
	}
	xmlS struct {
		T *int64 `xml:"t,attr"`
		D int64  `xml:"d,attr"`
		R int64  `xml:"r,attr"`
	}
	xmlSegmentList struct {
		Timescale   *int64  `xml:"timescale,attr"`
		Duration    *int64  `xml:"duration,attr"`
		StartNumber *int64  `xml:"startNumber,attr"`
		Init        *xmlURL `xml:"Initialization"`
		URLs        []struct {
			Media      string `xml:"media,attr"`
			MediaRange string `xml:"mediaRange,attr"`
		} `xml:"SegmentURL"`
	}
	xmlURL struct {
		SourceURL string `xml:"sourceURL,attr"`
		Range     string `xml:"range,attr"`
	}
)
