// SPDX-License-Identifier: GPL-3.0-or-later

package stream

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func mpdFixture(t *testing.T, name string) (*url.URL, []byte) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "dash", name))
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(base + name)
	return u, data
}

func loadMPD(t *testing.T, name string) *MPD {
	t.Helper()
	u, data := mpdFixture(t, name)
	m, err := ParseMPD(u, data)
	if err != nil {
		t.Fatalf("ParseMPD(%s): %v", name, err)
	}
	return m
}

// chooseBestFromFile parses a fixture and chooses its tracks.
func chooseBestFromFile(t *testing.T, name string) (Track, *Track) {
	t.Helper()
	main, audio, err := loadMPD(t, name).ChooseBest()
	if err != nil {
		t.Fatalf("Best(%s): %v", name, err)
	}
	return main, audio
}

// segments lists n template pieces: uri(number) for numbers first, first+1, …, every one dur
// seconds long except the last, which is last seconds.
func segments(uri func(n int) string, first, n int, dur, last float64) []Piece {
	var ps []Piece
	for i := range n {
		d := dur
		if i == n-1 {
			d = last
		}
		ps = append(ps, Piece{URI: uri(first + i), Length: -1, Duration: d, Sequence: int64(first + i)})
	}
	return ps
}

func ids(reps []Representation) []string {
	var s []string
	for _, r := range reps {
		s = append(s, r.ID)
	}
	return s
}

func samePieces(t *testing.T, what string, got, want []Piece) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s pieces:\n%s\nwant:\n%s", what, describePieces(got), describePieces(want))
	}
}

// The representations a player may use: the trick-play set (an EssentialProperty we don't know)
// and the subtitles are left out.
func TestMPDRepresentations(t *testing.T) {
	m := loadMPD(t, "template_number.mpd")
	if len(m.Periods) != 1 || m.Duration != 21.5 {
		t.Fatalf("periods = %d, duration = %v", len(m.Periods), m.Duration)
	}
	reps := m.Periods[0].Representations
	if got, want := ids(reps), []string{"v360", "v1080a", "v1080b", "v720", "a64", "a128", "a96"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("representations = %v, want %v", got, want)
	}
	v := reps[2]
	if v.Kind != "video" || v.Width != 1920 || v.Height != 1080 || v.Bandwidth != 5000000 || v.Codecs != "avc1.640028" || v.MimeType != "video/mp4" {
		t.Errorf("v1080b = %+v", v)
	}
	if a := reps[5]; a.Kind != "audio" || a.Bandwidth != 128000 || a.MimeType != "audio/mp4" {
		t.Errorf("a128 = %+v", a)
	}
}

// Contract 9: the most pixels, then the highest bandwidth, for video; the highest bandwidth for audio.
// SegmentTemplate with $Number$ (from startNumber, with a width), $RepresentationID$ and
// $Bandwidth$; the segment count comes from the duration, the last segment is shorter.
func TestTemplateWithNumber(t *testing.T) {
	main, audio := chooseBestFromFile(t, "template_number.mpd")
	if got := ids(main.Representations); !reflect.DeepEqual(got, []string{"v1080b"}) {
		t.Fatalf("video = %v, want v1080b (1080p beats 720p's higher bandwidth; 5 Mbit/s beats 4.5)", got)
	}
	if audio == nil || !reflect.DeepEqual(ids(audio.Representations), []string{"a128"}) {
		t.Fatalf("audio = %+v, want a128", audio)
	}
	m := base + "media/"
	want := append([]Piece{{URI: m + "video/v1080b/init.mp4", Length: -1, Init: true, Sequence: 5}},
		segments(func(n int) string { return fmt.Sprintf("%svideo/v1080b/seg-%04d.m4s", m, n) }, 5, 6, 4, 1.5)...)
	samePieces(t, "video", main.Pieces, want)
	want = append([]Piece{{URI: m + "audio/128000/init.mp4", Length: -1, Init: true, Sequence: 1}},
		segments(func(n int) string { return fmt.Sprintf("%saudio/128000/%d.m4s", m, n) }, 1, 11, 2, 1.5)...)
	samePieces(t, "audio", audio.Pieces, want)
	if main.Duration != 21.5 || audio.Duration != 21.5 {
		t.Errorf("durations = %v, %v; want 21.5", main.Duration, audio.Duration)
	}
}

// SegmentTimeline with $Time$: t and d in the timescale, r repeats, a missing t follows the previous
// segment, and r="-1" repeats to the end of the period.
func TestTemplateWithTimeline(t *testing.T) {
	main, audio := chooseBestFromFile(t, "timeline.mpd")
	if audio != nil {
		t.Errorf("audio = %+v, want none", audio)
	}
	want := []Piece{{URI: base + "hd/init.m4s", Length: -1, Init: true, Sequence: 1}}
	for i, c := range []struct {
		t   int
		dur float64
	}{{0, 2}, {180000, 2}, {360000, 2}, {540000, 1}, {900000, 0.5}, {945000, 0.5}} {
		want = append(want, Piece{URI: fmt.Sprintf("%shd/t%d.m4s", base, c.t), Length: -1, Duration: c.dur, Sequence: int64(i + 1)})
	}
	samePieces(t, "timeline", main.Pieces, want)
	if main.Duration != 8 {
		t.Errorf("duration = %v, want 8", main.Duration)
	}
}

// inline parses an MPD given as a string, served from base+"x.mpd".
func inline(t *testing.T, attrs, body string) *MPD {
	t.Helper()
	u, _ := url.Parse(base + "x.mpd")
	m, err := ParseMPD(u, []byte(`<?xml version="1.0"?><MPD xmlns="urn:mpeg:dash:schema:mpd:2011" type="static" `+attrs+`>`+body+`</MPD>`))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// r="-1" repeats until the next entry's t when there is one, not to the period's end.
func TestTimelineRepeatUntilTheNextEntry(t *testing.T) {
	m := inline(t, `mediaPresentationDuration="PT100S"`, `<Period><AdaptationSet mimeType="video/mp4"><Representation id="v" bandwidth="1" width="2" height="2">
		<SegmentTemplate timescale="1" media="$Time$"><SegmentTimeline><S t="0" d="2" r="-1"/><S t="6" d="4"/></SegmentTimeline></SegmentTemplate>
	</Representation></AdaptationSet></Period>`)
	main, _, err := m.ChooseBest()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range main.Pieces {
		got = append(got, strings.TrimPrefix(p.URI, base))
	}
	if want := []string{"0", "2", "4", "6"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("segments = %v, want %v", got, want)
	}
}

// Template attributes inherit level by level, and the innermost level that gives one wins: here
// the representation's media and timeline over the set's, with the set's timescale kept.
func TestTemplateInheritance(t *testing.T) {
	m := inline(t, `mediaPresentationDuration="PT10S"`, `<Period><AdaptationSet mimeType="video/mp4">
		<SegmentTemplate timescale="10" duration="50" media="set-$Number$" initialization="set-init">
			<SegmentTimeline><S t="0" d="100"/></SegmentTimeline></SegmentTemplate>
		<Representation id="v" bandwidth="1" width="2" height="2">
			<SegmentTemplate media="rep-$Time$"><SegmentTimeline><S t="0" d="30" r="1"/></SegmentTimeline></SegmentTemplate>
		</Representation></AdaptationSet></Period>`)
	main, _, err := m.ChooseBest()
	if err != nil {
		t.Fatal(err)
	}
	samePieces(t, "inherited", main.Pieces, []Piece{
		{URI: base + "set-init", Length: -1, Init: true, Sequence: 1},
		{URI: base + "rep-0", Length: -1, Duration: 3, Sequence: 1},
		{URI: base + "rep-30", Length: -1, Duration: 3, Sequence: 2},
	})
}

// A period's start follows the one before when not given; its length runs to the next period's
// start, or for the last one to the end of the presentation.
func TestPeriodTiming(t *testing.T) {
	p := `<Period %s><AdaptationSet mimeType="audio/mp4"><Representation id="a" bandwidth="1"/></AdaptationSet></Period>`
	m := inline(t, `mediaPresentationDuration="PT40S"`,
		fmt.Sprintf(p, `duration="PT10S"`)+fmt.Sprintf(p, ``)+fmt.Sprintf(p, `start="PT25S"`))
	var got [][2]float64
	for _, x := range m.Periods {
		got = append(got, [2]float64{x.Start, x.Duration})
	}
	if want := [][2]float64{{0, 10}, {10, 15}, {25, 15}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("periods (start, duration) = %v, want %v", got, want)
	}
}

// SegmentList: the init section and segments as byte ranges of the representation's file, and a
// segment in a file of its own.
func TestSegmentList(t *testing.T) {
	main, _ := chooseBestFromFile(t, "segment_list.mpd")
	file := base + "video.mp4"
	samePieces(t, "list", main.Pieces, []Piece{
		{URI: file, Offset: 0, Length: 800, Init: true, Sequence: 1},
		{URI: file, Offset: 800, Length: 50000, Duration: 10, Sequence: 1},
		{URI: file, Offset: 50800, Length: 50000, Duration: 10, Sequence: 2},
		{URI: base + "extra.m4s", Length: -1, Duration: 10, Sequence: 3},
	})
}

// SegmentBase, and a representation with only a BaseURL: one file each, downloaded whole (it holds
// its own init section and index).
func TestSegmentBaseIsOneFile(t *testing.T) {
	main, audio := chooseBestFromFile(t, "segment_base.mpd")
	samePieces(t, "video", main.Pieces, []Piece{{URI: "https://other.example.com/full-1080.mp4", Length: -1, Duration: 90}})
	if audio == nil {
		t.Fatal("no audio")
	}
	samePieces(t, "audio", audio.Pieces, []Piece{{URI: base + "audio.mp4", Length: -1, Duration: 90}})
}

// Every period chooses its own best; the second period's pieces start with a discontinuity, its
// BaseURL adds to the MPD's, and its length is what is left of the MPD's duration.
func TestMultiPeriod(t *testing.T) {
	main, audio := chooseBestFromFile(t, "multiperiod.mpd")
	if got := ids(main.Representations); !reflect.DeepEqual(got, []string{"i1080", "m1080"}) {
		t.Errorf("video per period = %v", got)
	}
	if audio == nil || !reflect.DeepEqual(ids(audio.Representations), []string{"ia", "ma"}) {
		t.Fatalf("audio per period = %+v", audio)
	}
	p2 := base + "part2/"
	want := []Piece{{URI: base + "intro/i1080-init.mp4", Length: -1, Init: true, Sequence: 1}}
	want = append(want, segments(func(n int) string { return fmt.Sprintf("%sintro/i1080-%d.m4s", base, n) }, 1, 2, 5, 5)...)
	want = append(want, Piece{URI: p2 + "m1080/init.mp4", Length: -1, Init: true, Sequence: 1, Discontinuity: true})
	want = append(want, segments(func(n int) string { return fmt.Sprintf("%sm1080/%d.m4s", p2, n) }, 1, 4, 10, 5)...)
	samePieces(t, "video", main.Pieces, want)
	if main.Duration != 45 || audio.Duration != 45 {
		t.Errorf("durations = %v, %v; want 45", main.Duration, audio.Duration)
	}
	if n := len(audio.Pieces); n != 8 || !audio.Pieces[3].Discontinuity || audio.Pieces[3].URI != p2+"aud/init.mp4" {
		t.Errorf("audio pieces:\n%s", describePieces(audio.Pieces))
	}
}

// With no video at all, the best audio is the one track.
func TestAudioOnly(t *testing.T) {
	main, audio := chooseBestFromFile(t, "audio_only.mpd")
	if audio != nil || !reflect.DeepEqual(ids(main.Representations), []string{"hi"}) {
		t.Fatalf("main = %v, audio = %+v; want hi alone", ids(main.Representations), audio)
	}
	if len(main.Pieces) != 3 || main.Pieces[1].URI != base+"hi/1.m4s" {
		t.Errorf("pieces:\n%s", describePieces(main.Pieces))
	}
}

// Contract 9's refusals, exactly: the user reads these words.
func TestDASHLiveAndDRMAreRefused(t *testing.T) {
	for file, want := range map[string]error{
		"dynamic.mpd":            ErrLive,
		"drm_set.mpd":            ErrDRM,
		"drm_representation.mpd": ErrDRM, // one protected audio representation is enough
	} {
		u, data := mpdFixture(t, file)
		if _, err := ParseMPD(u, data); err != want {
			t.Errorf("%s: %v, want %v", file, err, want)
		}
	}
}

func TestBrokenManifests(t *testing.T) {
	u, _ := url.Parse(base + "x.mpd")
	buildMPD := func(attrs, body string) string {
		return `<?xml version="1.0"?><MPD xmlns="urn:mpeg:dash:schema:mpd:2011" type="static" ` + attrs + `>` + body + `</MPD>`
	}
	video := func(template string) string {
		return `<Period><AdaptationSet mimeType="video/mp4">` + template + `<Representation id="v" bandwidth="1" width="2" height="2"/></AdaptationSet></Period>`
	}
	audio := `<AdaptationSet mimeType="audio/mp4"><SegmentTemplate timescale="1" duration="5" media="a$Number$"/><Representation id="a" bandwidth="1"/></AdaptationSet>`
	for name, c := range map[string]struct {
		data string
		want string // in the error, from ParseMPD or else from Best
	}{
		"web page":          {"<!doctype html><p>log in</p>", "not a DASH manifest"},
		"other XML":         {`<?xml version="1.0"?><rss/>`, "not a DASH manifest"},
		"no period":         {buildMPD(`mediaPresentationDuration="PT5S"`, ""), "no Period"},
		"remote period":     {buildMPD(`mediaPresentationDuration="PT5S"`, `<Period xmlns:xlink="http://www.w3.org/1999/xlink" xlink:href="https://ads.example.com/p.xml"/>`), "remote"},
		"nothing to play":   {buildMPD(`mediaPresentationDuration="PT5S"`, `<Period><AdaptationSet contentType="text"><Representation id="s" bandwidth="1"/></AdaptationSet></Period>`), "no video or audio"},
		"months":            {buildMPD(`mediaPresentationDuration="P1M"`, video(`<SegmentTemplate duration="1" media="$Number$"/>`)), "duration"},
		"unknown length":    {buildMPD(``, video(`<SegmentTemplate duration="1" media="$Number$"/>`)), "how long"},
		"no duration":       {buildMPD(`mediaPresentationDuration="PT5S"`, video(`<SegmentTemplate media="$Number$"/>`)), "neither duration nor SegmentTimeline"},
		"unknown variable":  {buildMPD(`mediaPresentationDuration="PT5S"`, video(`<SegmentTemplate duration="1" media="$Frame$"/>`)), "$Frame$"},
		"too many segments": {buildMPD(`mediaPresentationDuration="PT300H"`, video(`<SegmentTemplate timescale="1000" duration="1" media="$Number$"/>`)), "too many segments"},
		"bad range":         {buildMPD(`mediaPresentationDuration="PT5S"`, video(`<SegmentList duration="5"><SegmentURL media="a" mediaRange="9-3"/></SegmentList>`)), "range"},
		"audio stops": {buildMPD(`mediaPresentationDuration="PT10S"`,
			`<Period duration="PT5S"><AdaptationSet mimeType="video/mp4"><SegmentTemplate timescale="1" duration="5" media="v$Number$"/><Representation id="v" bandwidth="1" width="2" height="2"/></AdaptationSet>`+audio+`</Period>`+
				video(`<SegmentTemplate timescale="1" duration="5" media="w$Number$"/>`)), "period 2 has no audio"},
	} {
		m, err := ParseMPD(u, []byte(c.data))
		if err == nil {
			_, _, err = m.ChooseBest()
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an error with %q", name, err, c.want)
		}
	}
}

func TestTemplateVariables(t *testing.T) {
	v := templateVars{id: "v1", bandwidth: 500000, number: 42, time: 9000}
	got, err := v.expand("$RepresentationID$/$Number%05d$-$Time$-$Bandwidth$-$$.m4s")
	if err != nil || got != "v1/00042-9000-500000-$.m4s" {
		t.Fatalf("expand = %q, %v", got, err)
	}
	for _, bad := range []string{"$Frame$", "$Number", "$Number%5d$", "$Number%05x$", "$RepresentationID%03d$"} {
		if s, err := v.expand(bad); err == nil {
			t.Errorf("expand(%q) = %q, want an error", bad, s)
		}
	}
}

func TestISODuration(t *testing.T) {
	for s, want := range map[string]float64{
		"PT0H0M21.5S": 21.5, "PT1M30S": 90, "P1DT1H": 90000, "PT0.5S": 0.5, "PT10S": 10, "P0DT0S": 0,
	} {
		if got, err := isoDuration(s); err != nil || got != want {
			t.Errorf("isoDuration(%q) = %v, %v; want %v", s, got, err, want)
		}
	}
	for _, bad := range []string{"", "P1M", "P1Y", "1S", "PT", "P", "PTS", "PT1.5.5S", "PT-1S", "PT1X"} {
		if got, err := isoDuration(bad); err == nil {
			t.Errorf("isoDuration(%q) = %v, want an error", bad, got)
		}
	}
}
