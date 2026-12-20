// SPDX-License-Identifier: GPL-3.0-or-later

package stream

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// --- with a fake ffmpeg: the failure paths and what ffmpeg is asked ---

// fake returns tools that run this test binary as ffmpeg and ffprobe in the given mode, and the
// file where it logs its arguments.
func fake(t *testing.T, mode string) (Tools, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "ffmpeg.log")
	t.Setenv("HUBDL_FAKE_FFMPEG", mode)
	t.Setenv("HUBDL_FAKE_LOG", log)
	return Tools{FFmpeg: exe, FFprobe: exe, Version: "fake-1.0"}, log
}

// partsWith makes "<dir>/clip.parts" with the named piece files (their content is their name) and
// returns the folder.
func partsWith(t *testing.T, names ...string) string {
	t.Helper()
	parts := filepath.Join(t.TempDir(), "clip.parts")
	if err := os.Mkdir(parts, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(parts, n), []byte(n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return parts
}

func pathsIn(parts string, names ...string) []string {
	var out []string
	for _, n := range names {
		out = append(out, filepath.Join(parts, n))
	}
	return out
}

func joinWith(tools Tools, req JoinRequest) (string, int64, error) {
	j := &Joiner{Tools: func() (Tools, error) { return tools, nil }}
	return j.Join(context.Background(), req)
}

func readLog(t *testing.T, log string) string {
	t.Helper()
	data, _ := os.ReadFile(log)
	return string(data)
}

// Video and audio: runs of several pieces are put together byte for byte first, each input may
// read local files only, video comes from the first and audio from the second, copied, into an
// MP4 with faststart. Then the .parts folder goes.
func TestJoinAsksFFmpegTheRightThing(t *testing.T) {
	tools, log := fake(t, "ok")
	parts := partsWith(t, "video-00000.ts", "video-00001.ts", "audio-00000.aac")
	name := strings.TrimSuffix(parts, ".parts")
	path, size, err := joinWith(tools, JoinRequest{Parts: parts, Name: name, Tracks: []JoinTrack{
		{Name: "video", Runs: [][]string{pathsIn(parts, "video-00000.ts", "video-00001.ts")}},
		{Name: "audio", Runs: [][]string{pathsIn(parts, "audio-00000.aac")}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if path != name+".mp4" || size != int64(len("joined as mp4")) {
		t.Fatalf("path %s, size %d", path, size)
	}
	args := readLog(t, log)
	for _, want := range []string{
		"-protocol_whitelist file,concat -i " + filepath.Join(parts, "join-video-0.ts"),
		"-protocol_whitelist file,concat -i " + filepath.Join(parts, "audio-00000.aac"),
		"-map 0:v? -map 1:a? -c copy -movflags +faststart -f mp4 -y " + name + ".joining.mp4",
		"-nostdin",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("ffmpeg's arguments lack %q:\n%s", want, args)
		}
	}
	if strings.Count(args, "-protocol_whitelist") != strings.Count(args, " -i ") {
		t.Errorf("an input without -protocol_whitelist:\n%s", args)
	}
	if _, err := os.Stat(parts); !os.IsNotExist(err) {
		t.Errorf("the .parts folder is still there: %v", err)
	}
	if _, err := os.Stat(name + ".joining.mp4"); !os.IsNotExist(err) {
		t.Errorf("the temporary file is still there: %v", err)
	}
}

// Several runs (a discontinuity, a new init section) go through the concat demuxer, from a list
// beside the pieces; the run files and the list are deleted afterwards.
func TestJoinRunsThroughConcat(t *testing.T) {
	tools, log := fake(t, "fail") // a failure, so the .parts folder stays to be looked at
	parts := partsWith(t, "video-00000.mp4", "video-00001.m4s", "video-00002.mp4", "video-00003.m4s")
	_, _, err := joinWith(tools, JoinRequest{Parts: parts, Name: strings.TrimSuffix(parts, ".parts"), Tracks: []JoinTrack{
		{Name: "video", Runs: [][]string{pathsIn(parts, "video-00000.mp4", "video-00001.m4s"), pathsIn(parts, "video-00002.mp4", "video-00003.m4s")}},
	}})
	if err == nil {
		t.Fatal("the fake was told to fail")
	}
	args := readLog(t, log)
	if !strings.Contains(args, "-protocol_whitelist file,concat -f concat -safe 0 -i "+filepath.Join(parts, "join-video.txt")) ||
		!strings.Contains(args, "file 'join-video-0.mp4'\nfile 'join-video-1.mp4'\n") || !strings.Contains(args, "-map 0:v? -map 0:a?") {
		t.Errorf("ffmpeg's arguments and list:\n%s", args)
	}
	entries, _ := os.ReadDir(parts)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if want := []string{"video-00000.mp4", "video-00001.m4s", "video-00002.mp4", "video-00003.m4s"}; !slices.Equal(names, want) {
		t.Errorf("after a failed join the .parts folder holds %v, want just the pieces", names)
	}
}

// A failed join says what ffmpeg said last, keeps the pieces and leaves no output. Pieces that
// aren't media aren't tried again as MKV: only a codec MP4 can't hold is.
func TestJoinFailureKeepsThePieces(t *testing.T) {
	tools, log := fake(t, "fail")
	parts := partsWith(t, "video-00000.ts")
	name := strings.TrimSuffix(parts, ".parts")
	_, _, err := joinWith(tools, JoinRequest{Parts: parts, Name: name, Tracks: []JoinTrack{{Name: "video", Runs: [][]string{pathsIn(parts, "video-00000.ts")}}}})
	if err == nil || err.Error() != "ffmpeg couldn't join the pieces: video-00000.ts: Invalid data found when processing input" {
		t.Fatalf("err = %v", err)
	}
	for _, f := range []string{name + ".mp4", name + ".mkv", name + ".joining.mp4", name + ".joining.mkv"} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Errorf("%s is there after a failed join", filepath.Base(f))
		}
	}
	if _, err := os.Stat(filepath.Join(parts, "video-00000.ts")); err != nil {
		t.Errorf("the piece is gone: %v", err)
	}
	if runs := strings.Count(readLog(t, log), "\n"); runs != 1 {
		t.Errorf("ffmpeg ran %d times; once is enough when the pieces themselves are bad", runs)
	}
}

// When MP4 can't hold a codec, the same streams go into Matroska.
func TestJoinFallsBackToMKV(t *testing.T) {
	tools, log := fake(t, "no-mp4")
	parts := partsWith(t, "video-00000.webm")
	name := strings.TrimSuffix(parts, ".parts")
	path, _, err := joinWith(tools, JoinRequest{Parts: parts, Name: name, Tracks: []JoinTrack{{Name: "video", Runs: [][]string{pathsIn(parts, "video-00000.webm")}}}})
	if err != nil || path != name+".mkv" {
		t.Fatalf("path %s, err %v", path, err)
	}
	if b, _ := os.ReadFile(path); string(b) != "joined as matroska" {
		t.Errorf("content %q", b)
	}
	if _, err := os.Stat(name + ".joining.mp4"); !os.IsNotExist(err) {
		t.Error("the failed MP4 attempt left its file")
	}
	if args := readLog(t, log); strings.Count(args, "\n") != 2 || strings.Contains(strings.Split(args, "\n")[1], "faststart") {
		t.Errorf("want two runs of ffmpeg, the second without MP4 options:\n%s", args)
	}
}

// The final name never overwrites a file that appeared meanwhile.
func TestJoinPicksAFreeName(t *testing.T) {
	tools, _ := fake(t, "ok")
	parts := partsWith(t, "video-00000.ts")
	name := strings.TrimSuffix(parts, ".parts")
	os.WriteFile(name+".mp4", []byte("someone else's"), 0o644)
	path, _, err := joinWith(tools, JoinRequest{Parts: parts, Name: name, Tracks: []JoinTrack{{Name: "video", Runs: [][]string{pathsIn(parts, "video-00000.ts")}}}})
	if err != nil || path != name+" (1).mp4" {
		t.Fatalf("path %s, err %v", path, err)
	}
	if b, _ := os.ReadFile(name + ".mp4"); string(b) != "someone else's" {
		t.Error("an existing file was overwritten")
	}
}

// expect applies to the joined file: size, SHA-256, and duration within 1 s (ffprobe's answer).
func TestJoinChecksExpect(t *testing.T) {
	sum := sha256.Sum256([]byte("joined as mp4"))
	for name, c := range map[string]struct {
		expect   listformat.Expect
		duration string // what ffprobe says
		want     string // in the error; "" for success
	}{
		"all good":         {listformat.Expect{Size: 13, SHA256: hex.EncodeToString(sum[:]), Duration: 6.4}, "6.0", ""},
		"wrong size":       {listformat.Expect{Size: 14}, "", "size is 13 bytes, but the list expects 14"},
		"wrong hash":       {listformat.Expect{SHA256: strings.Repeat("0", 64)}, "", "SHA-256 is"},
		"too short":        {listformat.Expect{Duration: 60}, "58.5", "duration is 58.5 s, but the list expects 60.0 s"},
		"within a second":  {listformat.Expect{Duration: 60}, "59.1", ""},
		"bad ffprobe line": {listformat.Expect{Duration: 60}, "N/A", "ffprobe gave no duration"},
	} {
		t.Run(name, func(t *testing.T) {
			tools, _ := fake(t, "ok")
			t.Setenv("HUBDL_FAKE_DURATION", c.duration)
			parts := partsWith(t, "video-00000.ts")
			n := strings.TrimSuffix(parts, ".parts")
			_, _, err := joinWith(tools, JoinRequest{Parts: parts, Name: n, Expect: &c.expect,
				Tracks: []JoinTrack{{Name: "video", Runs: [][]string{pathsIn(parts, "video-00000.ts")}}}})
			if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if c.want != "" {
				if _, err := os.Stat(n + ".mp4"); !os.IsNotExist(err) {
					t.Error("a file that failed its check was kept")
				}
				if _, err := os.Stat(parts); err != nil {
					t.Error("the pieces went with a failed check")
				}
			}
		})
	}
	// No ffprobe: a duration can't be checked, and the job says why.
	tools, _ := fake(t, "ok")
	tools.FFprobe = ""
	parts := partsWith(t, "video-00000.ts")
	_, _, err := joinWith(tools, JoinRequest{Parts: parts, Name: strings.TrimSuffix(parts, ".parts"), Expect: &listformat.Expect{Duration: 6},
		Tracks: []JoinTrack{{Name: "video", Runs: [][]string{pathsIn(parts, "video-00000.ts")}}}})
	if err == nil || !strings.Contains(err.Error(), "needs ffprobe") {
		t.Fatalf("without ffprobe: %v", err)
	}
}

// Pausing or stopping the engine stops ffmpeg.
func TestJoinStops(t *testing.T) {
	tools, _ := fake(t, "slow")
	parts := partsWith(t, "video-00000.ts")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	j := &Joiner{Tools: func() (Tools, error) { return tools, nil }}
	_, _, err := j.Join(ctx, JoinRequest{Parts: parts, Name: strings.TrimSuffix(parts, ".parts"),
		Tracks: []JoinTrack{{Name: "video", Runs: [][]string{pathsIn(parts, "video-00000.ts")}}}})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 10*time.Second {
		t.Fatalf("err = %v after %v", err, time.Since(start))
	}
}

// Without ffmpeg, Check and Join say so in the spec's words.
func TestJoinWithoutFFmpeg(t *testing.T) {
	j := &Joiner{Tools: func() (Tools, error) { return Tools{}, ErrNoFFmpeg }}
	if err := j.Check(); !errors.Is(err, ErrNoFFmpeg) {
		t.Fatalf("Check = %v", err)
	}
	if ErrNoFFmpeg.Error() != "stream jobs need ffmpeg: install it with `winget install ffmpeg`, or set its path in Settings" {
		t.Errorf("the message differs from the spec: %q", ErrNoFFmpeg)
	}
}

// Runs start at each init section and each discontinuity, but an init section with a
// discontinuity on the segment after it is one run.
func TestJoinTracks(t *testing.T) {
	p := &Plan{Tracks: []PlanTrack{
		{Name: "video", Pieces: []Piece{
			{URI: "https://x/i1.mp4", Init: true}, {URI: "https://x/a.m4s"}, {URI: "https://x/b.m4s"},
			{URI: "https://x/i2.mp4", Init: true, Discontinuity: true}, {URI: "https://x/c.m4s", Discontinuity: true},
			{URI: "https://x/ad.m4s", Discontinuity: true}, {URI: "https://x/d.m4s"},
		}},
		{Name: "audio", Pieces: []Piece{{URI: "https://x/a1.aac"}, {URI: "https://x/a2.aac"}}},
	}}
	j := &Job{Plan: p, Dir: "P"}
	var got []string
	for _, t := range j.JoinTracks() {
		var runs []string
		for _, r := range t.Runs {
			var names []string
			for _, f := range r {
				names = append(names, strings.TrimSuffix(filepath.Base(f), filepath.Ext(f)))
			}
			runs = append(runs, strings.Join(names, "+"))
		}
		got = append(got, t.Name+": "+strings.Join(runs, " | "))
	}
	want := []string{
		"video: video-00000+video-00001+video-00002 | video-00003+video-00004 | video-00005+video-00006",
		"audio: audio-00000+audio-00001",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("runs:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// --- with the real ffmpeg (skipped when it isn't installed) ---

func realTools(t *testing.T) Tools {
	t.Helper()
	tools, err := (&FFmpeg{}).Find()
	if err != nil {
		t.Skipf("ffmpeg isn't installed (%v): the real joins are skipped; `winget install ffmpeg` to run them", err)
	}
	if tools.FFprobe == "" {
		t.Skip("ffprobe isn't installed beside ffmpeg: the real joins are skipped")
	}
	return tools
}

// ffmpegRun runs the real ffmpeg in dir to make test media (an fMP4 init section lands in its
// working folder).
func ffmpegRun(t *testing.T, tools Tools, dir string, args ...string) {
	t.Helper()
	cmd := command(context.Background(), tools.FFmpeg, append([]string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg %v: %v\n%s", args, err, out)
	}
}

// hlsPieces makes a 6-second HLS stream of 2-second pieces with ffmpeg (video from a test pattern,
// audio a tone), video and audio apart as a master playlist would have them, and returns the
// .parts folder and each track's piece names in playing order.
func hlsPieces(t *testing.T, tools Tools, fmp4 bool) (parts string, video, audio []string) {
	t.Helper()
	parts = filepath.Join(t.TempDir(), "clip.parts")
	os.Mkdir(parts, 0o755)
	src := t.TempDir()
	segment := func(name string, input []string, codec []string) []string {
		args := append(slices.Clone(input), codec...)
		args = append(args, "-f", "hls", "-hls_time", "2", "-hls_playlist_type", "vod")
		if fmp4 {
			args = append(args, "-hls_segment_type", "fmp4", "-hls_fmp4_init_filename", name+"-init.mp4")
		}
		ext := ".ts"
		if fmp4 {
			ext = ".m4s"
		}
		args = append(args, "-hls_segment_filename", filepath.Join(src, name+"-%d"+ext), filepath.Join(src, name+".m3u8"))
		ffmpegRun(t, tools, src, args...)
		// The playlist's order, init section first, renamed like the engine names pieces.
		f, err := os.Open(filepath.Join(src, name+".m3u8"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		var files []string
		if fmp4 {
			files = append(files, name+"-init.mp4")
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if l := strings.TrimSpace(sc.Text()); l != "" && !strings.HasPrefix(l, "#") {
				files = append(files, l)
			}
		}
		var out []string
		for i, file := range files {
			piece := fmt.Sprintf("%s-%05d%s", name, i, filepath.Ext(file))
			data, err := os.ReadFile(filepath.Join(src, file))
			if err != nil {
				t.Fatal(err)
			}
			os.WriteFile(filepath.Join(parts, piece), data, 0o644)
			out = append(out, piece)
		}
		return out
	}
	video = segment("video", []string{"-f", "lavfi", "-i", "testsrc2=size=320x240:rate=25", "-t", "6"},
		[]string{"-an", "-c:v", "mpeg2video", "-g", "25", "-q:v", "5"})
	audio = segment("audio", []string{"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", "6"},
		[]string{"-vn", "-c:a", "aac", "-b:a", "64k"})
	return parts, video, audio
}

// probe returns the duration and the stream types of a media file, as ffprobe sees them.
func probe(t *testing.T, tools Tools, path string) (float64, string) {
	t.Helper()
	d, err := Duration(context.Background(), tools, path)
	if err != nil {
		t.Fatal(err)
	}
	out, err := command(context.Background(), tools.FFprobe, "-v", "error", "-show_entries", "stream=codec_type",
		"-of", "default=noprint_wrappers=1:nokey=1", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	return d, strings.Join(strings.Fields(string(out)), ",")
}

// Spec v2 contract 9 with the real ffmpeg: MPEG-TS pieces (video and audio apart) and fMP4 pieces
// (an init section and fragments) each join into one MP4 with video and audio, as long as the
// stream, and the pieces go.
func TestRealJoin(t *testing.T) {
	tools := realTools(t)
	for _, fmp4 := range []bool{false, true} {
		t.Run(map[bool]string{false: "mpegts", true: "fmp4"}[fmp4], func(t *testing.T) {
			parts, video, audio := hlsPieces(t, tools, fmp4)
			name := strings.TrimSuffix(parts, ".parts")
			path, size, err := (&Joiner{Tools: func() (Tools, error) { return tools, nil }}).Join(context.Background(), JoinRequest{
				Parts: parts, Name: name, Duration: 6, Expect: &listformat.Expect{Duration: 6},
				Tracks: []JoinTrack{{Name: "video", Runs: [][]string{pathsIn(parts, video...)}}, {Name: "audio", Runs: [][]string{pathsIn(parts, audio...)}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if path != name+".mp4" || size <= 0 {
				t.Fatalf("path %s, size %d", path, size)
			}
			d, streams := probe(t, tools, path)
			if math.Abs(d-6) > 1 || streams != "video,audio" {
				t.Fatalf("the joined file plays %.2f s with streams %s; want about 6 s, video and audio", d, streams)
			}
			if _, err := os.Stat(parts); !os.IsNotExist(err) {
				t.Errorf("the .parts folder is still there: %v", err)
			}
			t.Logf("%s: %d bytes, %.2f s, %s", filepath.Base(path), size, d, streams)
		})
	}
}

// A discontinuity splits a track into runs, which the real ffmpeg joins through its concat demuxer.
func TestRealJoinOfRuns(t *testing.T) {
	tools := realTools(t)
	parts, video, _ := hlsPieces(t, tools, false)
	name := strings.TrimSuffix(parts, ".parts")
	path, _, err := (&Joiner{Tools: func() (Tools, error) { return tools, nil }}).Join(context.Background(), JoinRequest{
		Parts: parts, Name: name,
		Tracks: []JoinTrack{{Name: "video", Runs: [][]string{pathsIn(parts, video[:1]...), pathsIn(parts, video[1:]...)}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if d, streams := probe(t, tools, path); math.Abs(d-6) > 1 || streams != "video" {
		t.Fatalf("%.2f s, streams %s", d, streams)
	}
}

// A "piece" that is really a playlist pointing at a server must not make ffmpeg fetch anything:
// every input may read local files only.
func TestRealJoinNeverGoesToTheNetwork(t *testing.T) {
	tools := realTools(t)
	srv := testserver.New()
	defer srv.Close()
	srv.Handle("/x.ts", &testserver.File{Content: testserver.Bytes(1000)})
	parts := filepath.Join(t.TempDir(), "evil.parts")
	os.Mkdir(parts, 0o755)
	playlist := "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXTINF:2,\n" + srv.URL + "/x.ts\n#EXT-X-ENDLIST\n"
	for _, n := range []string{"video-00000.m3u8", "video-00001.ts"} {
		os.WriteFile(filepath.Join(parts, n), []byte(playlist), 0o644)
	}
	j := &Joiner{Tools: func() (Tools, error) { return tools, nil }}
	for _, runs := range [][][]string{
		{pathsIn(parts, "video-00000.m3u8")},                                   // one file, given straight to ffmpeg
		{pathsIn(parts, "video-00001.ts", "video-00001.ts")},                   // a run, put together first
		{pathsIn(parts, "video-00000.m3u8"), pathsIn(parts, "video-00001.ts")}, // the concat demuxer
	} {
		if _, _, err := j.Join(context.Background(), JoinRequest{Parts: parts, Name: strings.TrimSuffix(parts, ".parts"),
			Tracks: []JoinTrack{{Name: "video", Runs: runs}}}); err == nil {
			t.Errorf("joining a playlist as pieces worked: %v", runs)
		}
	}
	if n := len(srv.Requests("/x.ts")); n != 0 {
		t.Fatalf("ffmpeg made %d requests to the network", n)
	}
}
