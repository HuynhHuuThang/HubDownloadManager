// SPDX-License-Identifier: GPL-3.0-or-later

package stream

// Joining (spec v2 contract 9): when every piece of a stream job is in, ffmpeg turns them into one
// file, without re-encoding.
//
// Each track's pieces are first put together the way a browser's player does it: one after the
// other, byte for byte (an fMP4 init section and its fragments, or MPEG-TS segments, make a valid
// file that way). A new run starts at each init section or discontinuity; a track with several
// runs goes through ffmpeg's concat demuxer. Then one ffmpeg run copies the video and the audio
// into "<name>.mp4", or "<name>.mkv" when MP4 can't hold a codec. ffmpeg may read local files
// only (-protocol_whitelist): a "piece" that is really a playlist can't send it to the network.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
)

// JoinRequest is a stream job whose pieces are all in.
type JoinRequest struct {
	Parts    string      // the folder of piece files; deleted after a successful join
	Name     string      // the final file without its extension: Parts without ".parts"
	Tracks   []JoinTrack // the video (or only track) first, then the separate audio
	Duration float64     // seconds, as the playlist says
	Expect   *listformat.Expect
}

// JoinTrack is one track's piece files in runs: the files of a run join byte for byte.
type JoinTrack struct {
	Name string
	Runs [][]string
}

// JoinTracks returns the job's pieces as joining needs them: a new run at each init section and
// each discontinuity.
func (j *Job) JoinTracks() []JoinTrack {
	out := make([]JoinTrack, len(j.Plan.Tracks))
	for t, track := range j.Plan.Tracks {
		out[t].Name = track.Name
		for i, p := range track.Pieces {
			path := filepath.Join(j.Dir, PieceFile(track.Name, i, p))
			runs := out[t].Runs
			// An init section starts a run; a discontinuity does too, unless the init section just
			// before it already did.
			if len(runs) == 0 || p.Init || p.Discontinuity && !(i > 0 && track.Pieces[i-1].Init) {
				out[t].Runs = append(runs, []string{path})
				continue
			}
			runs[len(runs)-1] = append(runs[len(runs)-1], path)
		}
	}
	return out
}

// Joiner joins pieces with ffmpeg.
type Joiner struct {
	Tools func() (Tools, error) // FFmpeg.Find
}

// Check reports whether joining can work now: ErrNoFFmpeg when ffmpeg can't be found.
func (j *Joiner) Check() error {
	_, err := j.Tools()
	return err
}

// Join makes req's final file and returns its path and size. On success the .parts folder is
// deleted; on a failure it stays, so a retry joins again without downloading.
func (j *Joiner) Join(ctx context.Context, req JoinRequest) (string, int64, error) {
	tools, err := j.Tools()
	if err != nil {
		return "", 0, err
	}
	var temps []string
	defer func() {
		for _, f := range temps {
			os.Remove(f)
		}
	}()
	var inputs []string
	for _, t := range req.Tracks {
		var files []string
		for r, run := range t.Runs {
			if len(run) == 1 {
				files = append(files, run[0])
				continue
			}
			f := filepath.Join(req.Parts, fmt.Sprintf("join-%s-%d%s", t.Name, r, filepath.Ext(run[0])))
			temps = append(temps, f)
			if err := concatFiles(f, run); err != nil {
				return "", 0, err
			}
			files = append(files, f)
		}
		switch len(files) {
		case 0:
			return "", 0, fmt.Errorf("the %s track has no pieces", t.Name)
		case 1:
			inputs = append(inputs, "-protocol_whitelist", "file,concat", "-i", files[0])
		default:
			list := filepath.Join(req.Parts, "join-"+t.Name+".txt")
			temps = append(temps, list)
			var b strings.Builder
			b.WriteString("ffconcat version 1.0\n")
			for _, f := range files {
				fmt.Fprintf(&b, "file '%s'\n", filepath.Base(f)) // all in the .parts folder, beside the list
			}
			if err := os.WriteFile(list, []byte(b.String()), 0o644); err != nil {
				return "", 0, err
			}
			inputs = append(inputs, "-protocol_whitelist", "file,concat", "-f", "concat", "-safe", "0", "-i", list)
		}
	}
	maps := []string{"-map", "0:v?", "-map", "0:a?"}
	if len(req.Tracks) > 1 {
		maps = []string{"-map", "0:v?", "-map", "1:a?"} // the video's own sound, if any, gives way to the audio track
	}

	var final string
	var size int64
	for _, out := range []struct{ ext, format string }{{".mp4", "mp4"}, {".mkv", "matroska"}} {
		tmp := req.Name + ".joining" + out.ext
		temps = append(temps, tmp)
		args := append([]string{"-hide_banner", "-nostdin", "-loglevel", "error"}, inputs...)
		args = append(args, maps...)
		args = append(args, "-c", "copy")
		if out.format == "mp4" {
			args = append(args, "-movflags", "+faststart")
		}
		args = append(args, "-f", out.format, "-y", tmp)
		var stderr bytes.Buffer
		cmd := command(ctx, tools.FFmpeg, args...)
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			if ctx.Err() != nil {
				return "", 0, ctx.Err()
			}
			if out.format == "mp4" && unsupportedCodec(stderr.String()) {
				os.Remove(tmp)
				continue // MP4 can't hold a codec: Matroska can
			}
			return "", 0, fmt.Errorf("ffmpeg couldn't join the pieces: %s", lastLine(stderr.String(), err))
		}
		if size, err = check(ctx, tools, tmp, req.Expect); err != nil {
			return "", 0, err
		}
		if final, err = freeName(req.Name, out.ext); err != nil {
			return "", 0, err
		}
		if err := os.Rename(tmp, final); err != nil {
			return "", 0, err
		}
		break
	}
	if final == "" {
		return "", 0, errors.New("ffmpeg couldn't put the streams in MP4 or MKV")
	}
	if strings.HasSuffix(req.Parts, ".parts") {
		os.RemoveAll(req.Parts)
	}
	return final, size, nil
}

// unsupportedCodec: ffmpeg's words when a container can't hold a codec.
func unsupportedCodec(stderr string) bool {
	s := strings.ToLower(stderr)
	return strings.Contains(s, "could not find tag for codec") || strings.Contains(s, "not currently supported in container")
}

// check verifies the joined file against the list's expect, and returns its size.
func check(ctx context.Context, tools Tools, path string, expect *listformat.Expect) (int64, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	size := fi.Size()
	if expect == nil {
		return size, nil
	}
	if expect.Size > 0 && size != expect.Size {
		return 0, fmt.Errorf("size is %d bytes, but the list expects %d", size, expect.Size)
	}
	if expect.SHA256 != "" {
		sum, err := fileSHA256(path)
		if err != nil {
			return 0, err
		}
		if !strings.EqualFold(sum, expect.SHA256) {
			return 0, fmt.Errorf("SHA-256 is %s, but the list expects %s", sum, strings.ToLower(expect.SHA256))
		}
	}
	if expect.Duration > 0 {
		d, err := Duration(ctx, tools, path)
		if err != nil {
			return 0, err
		}
		if math.Abs(d-expect.Duration) > 1 {
			return 0, fmt.Errorf("duration is %.1f s, but the list expects %.1f s", d, expect.Duration)
		}
	}
	return size, nil
}

// Duration asks ffprobe how long a media file plays, in seconds.
func Duration(ctx context.Context, tools Tools, path string) (float64, error) {
	if tools.FFprobe == "" {
		return 0, errors.New("checking the duration needs ffprobe, which comes with ffmpeg")
	}
	var stderr bytes.Buffer
	cmd := command(ctx, tools.FFprobe, "-v", "error", "-protocol_whitelist", "file", "-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1", path)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("ffprobe: %s", lastLine(stderr.String(), err))
	}
	d, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		return 0, fmt.Errorf("ffprobe gave no duration: %q", strings.TrimSpace(string(out)))
	}
	return d, nil
}

// concatFiles writes files one after the other into path.
func concatFiles(path string, files []string) error {
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	for _, f := range files {
		in, err := os.Open(f)
		if err != nil {
			out.Close()
			return err
		}
		_, err = io.Copy(out, in)
		in.Close()
		if err != nil {
			out.Close()
			return err
		}
	}
	return out.Close()
}

// freeName is base+ext, or "base (1)"+ext and so on when that is taken.
func freeName(base, ext string) (string, error) {
	for n := 0; n < 10000; n++ {
		name := base + ext
		if n > 0 {
			name = fmt.Sprintf("%s (%d)%s", base, n, ext)
		}
		if _, err := os.Lstat(name); errors.Is(err, os.ErrNotExist) {
			return name, nil
		}
	}
	return "", fmt.Errorf("no free name for %s%s", base, ext)
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// lastLine is the last thing ffmpeg said, which names the problem; err when it said nothing.
func lastLine(stderr string, err error) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		return last
	}
	return err.Error()
}
