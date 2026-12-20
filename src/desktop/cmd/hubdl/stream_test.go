// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// realStream makes a 12-second HLS stream with the real ffmpeg (a test pattern and a tone, video
// and audio apart, 2-second pieces) and serves it under /show; piece says how pieces are served.
// It returns the master playlist's URL, the pieces' paths and their total size.
func realStream(t *testing.T, srv *testserver.Server, piece testserver.File) (string, []string, int) {
	t.Helper()
	return serveStream(t, srv, makeStream(t), "/show", piece, nil)
}

// makeStream makes the stream's files with the real ffmpeg, in a folder of their own.
func makeStream(t *testing.T) string {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg isn't installed: the stream tests through the binary are skipped; `winget install ffmpeg` to run them")
	}
	src := t.TempDir()
	for _, track := range []struct {
		name, input string
		codec       []string
	}{
		{"video", "testsrc2=size=320x240:rate=25", []string{"-an", "-c:v", "mpeg2video", "-g", "25", "-q:v", "5"}},
		{"audio", "sine=frequency=440:sample_rate=48000", []string{"-vn", "-c:a", "aac", "-b:a", "64k"}},
	} {
		args := append([]string{"-hide_banner", "-loglevel", "error", "-nostdin", "-y", "-f", "lavfi", "-i", track.input, "-t", "12"}, track.codec...)
		args = append(args, "-f", "hls", "-hls_time", "2", "-hls_playlist_type", "vod",
			"-hls_segment_filename", track.name+"-%d.ts", track.name+".m3u8")
		cmd := exec.Command(ffmpeg, args...)
		cmd.Dir = src
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v\n%s", err, out)
		}
	}
	return src
}

// serveStream serves the stream in src under dir. With a key, every piece is AES-128 encrypted
// (the IV is its sequence number, as ffmpeg's playlists start at 0) and the playlists say so.
func serveStream(t *testing.T, srv *testserver.Server, src, dir string, piece testserver.File, key []byte) (string, []string, int) {
	t.Helper()
	entries, _ := os.ReadDir(src)
	var pieces []string
	total := 0
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		path := dir + "/" + e.Name()
		switch {
		case strings.HasSuffix(e.Name(), ".ts"):
			if key != nil {
				seq, _ := strconv.Atoi(strings.TrimSuffix(e.Name()[strings.LastIndex(e.Name(), "-")+1:], ".ts"))
				data = encryptAES(key, seq, data)
			}
			f := piece
			f.Content, f.ContentType = data, "video/mp2t"
			srv.Handle(path, &f)
			pieces = append(pieces, path)
			total += len(data)
		case strings.HasSuffix(e.Name(), ".m3u8"):
			if key != nil {
				const at = "#EXT-X-MEDIA-SEQUENCE:0\n"
				if !strings.Contains(string(data), at) {
					t.Fatalf("%s has no %q to put the key after", e.Name(), at)
				}
				data = []byte(strings.Replace(string(data), at, at+`#EXT-X-KEY:METHOD=AES-128,URI="key.bin"`+"\n", 1))
			}
			srv.Handle(path, &testserver.File{Content: data, ContentType: "application/vnd.apple.mpegurl"})
		}
	}
	if key != nil {
		srv.Handle(dir+"/key.bin", &testserver.File{Content: key})
	}
	master := "#EXTM3U\n" + `#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="a",NAME="Main",DEFAULT=YES,URI="audio.m3u8"` + "\n" +
		`#EXT-X-STREAM-INF:BANDWIDTH=1500000,RESOLUTION=320x240,AUDIO="a"` + "\nvideo.m3u8\n"
	return srv.Handle(dir+"/master.m3u8", &testserver.File{Content: []byte(master), ContentType: "application/vnd.apple.mpegurl"}), pieces, total
}

// encryptAES is an HLS packager's AES-128: CBC, PKCS#7 padding, the sequence number as the IV.
func encryptAES(key []byte, seq int, data []byte) []byte {
	iv := make([]byte, aes.BlockSize)
	binary.BigEndian.PutUint64(iv[8:], uint64(seq))
	pad := aes.BlockSize - len(data)%aes.BlockSize
	padded := append(bytes.Clone(data), bytes.Repeat([]byte{byte(pad)}, pad)...)
	block, _ := aes.NewCipher(key)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)
	return out
}

// probeFile asks ffprobe for a file's duration and stream types.
func probeFile(t *testing.T, path string) (float64, string) {
	t.Helper()
	run := func(entries string) string {
		out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", entries, "-of", "default=noprint_wrappers=1:nokey=1", path).Output()
		if err != nil {
			t.Fatalf("ffprobe %s: %v", path, err)
		}
		return strings.TrimSpace(string(out))
	}
	d, err := strconv.ParseFloat(run("format=duration"), 64)
	if err != nil {
		t.Fatal(err)
	}
	return d, strings.Join(strings.Fields(run("stream=codec_type")), ",")
}

// Spec v2 criteria 1 and 4, through the real binary: a stream with separate audio is killed
// mid-download, the next start fetches only what is missing (at most 1.1× the pieces' bytes),
// and the job ends as one MP4 with video and audio, as long as the stream, the pieces gone.
func TestCriterion4KillTheEngineMidStream(t *testing.T) {
	h := newHome(t)
	srv := testserver.New()
	defer srv.Close()
	// 20 KB/s per piece, 4 at a time: the audio pieces finish first, the video pieces take a while.
	url, pieces, total := realStream(t, srv, testserver.File{BytesPerSecond: 20_000})
	folder := t.TempDir()
	code, out, errOut := h.hubdl("add-url", url, "--connections", "4", "--folder", folder, "--category-folders", "off")
	if code != 0 {
		t.Fatalf("add-url: %d %s", code, errOut)
	}
	id := batchID(t, out)
	engine, err := client.Connect(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for !piecesSaved(h.dir) {
		if time.Now().After(deadline) {
			t.Fatal("no checkpoint with pieces was ever saved")
		}
		time.Sleep(5 * time.Millisecond)
	}
	p, _ := os.FindProcess(engine.Info.PID)
	if err := p.Kill(); err != nil {
		t.Fatal(err)
	}
	p.Wait()

	h.waitStatus(id, "1/1 done") // the first status starts a new engine, which resumes and joins
	final := filepath.Join(folder, "show.mp4")
	d, streams := probeFile(t, final)
	if math.Abs(d-12) > 1 || streams != "video,audio" {
		t.Fatalf("%s plays %.2f s with %s; want about 12 s, video and audio", final, d, streams)
	}
	if _, err := os.Stat(filepath.Join(folder, "show.parts")); !os.IsNotExist(err) {
		t.Errorf("the .parts folder is still there: %v", err)
	}
	sent := 0
	for _, path := range pieces {
		for _, r := range srv.Requests(path) {
			sent += r.Sent
		}
	}
	if sent > total*11/10 {
		t.Fatalf("the server sent %.3fx the pieces' bytes, more than 1.1x", float64(sent)/float64(total))
	}
	t.Logf("killed mid-stream; the server sent %.3fx the pieces' bytes; %s plays %.2f s (%s)",
		float64(sent)/float64(total), filepath.Base(final), d, streams)
}

// Spec v2 criterion 5, through the binary: with ffmpeg nowhere to be found, a stream job fails at
// once with the install message, and the batch's file job finishes.
func TestCriterion5NoFFmpeg(t *testing.T) {
	h := newHome(t)
	t.Setenv("PATH", t.TempDir()) // the CLI, and the engine it starts, find no ffmpeg
	srv := testserver.New()
	defer srv.Close()
	st := srv.HLS("/s", testserver.Split(testserver.Bytes(3000), 3), nil, testserver.File{})
	content := testserver.Bytes(100_000)
	file := srv.Handle("/clip.mp4", &testserver.File{Content: content})
	folder := t.TempDir()
	code, out, errOut := h.hubdl("add-url", st.URL, file, "--folder", folder, "--category-folders", "off", "--wait")
	if code != 1 {
		t.Fatalf("add-url --wait: %d, want 1 (one job failed)\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(out+errOut, "stream jobs need ffmpeg: install it with `winget install ffmpeg`, or set its path in Settings") {
		t.Errorf("the install message is missing:\n%s\n%s", out, errOut)
	}
	if got, err := os.ReadFile(filepath.Join(folder, "clip.mp4")); err != nil || len(got) != len(content) {
		t.Errorf("the file job: %v", err)
	}
	if n := len(srv.Requests("/s/master.m3u8")); n != 0 {
		t.Errorf("the stream job fetched its playlist %d times before failing", n)
	}
}

// piecesSaved: the job record on disk shows finished pieces, so a timed checkpoint was saved.
func piecesSaved(dir string) bool {
	files, _ := filepath.Glob(filepath.Join(dir, "jobs", "*.json"))
	for _, f := range files {
		data, err := os.ReadFile(f)
		var j store.JobRecord
		if err == nil && json.Unmarshal(data, &j) == nil && j.Pieces != nil && j.Pieces.Done > 0 && j.Pieces.Done < j.Pieces.Total {
			return true
		}
	}
	return false
}

// T31's acceptance, through the binary: the same stream, AES-128 encrypted, joins into the same
// MP4 as the clear one, byte for byte; the key is fetched once and is nowhere on disk afterwards.
func TestEncryptedStreamJoinsLikeTheClearOne(t *testing.T) {
	h := newHome(t)
	srv := testserver.New()
	defer srv.Close()
	src := makeStream(t)
	key := []byte("demo-aes-128-key")
	clearURL, _, _ := serveStream(t, srv, src, "/clear", testserver.File{}, nil)
	aesURL, _, _ := serveStream(t, srv, src, "/aes", testserver.File{}, key)
	clearDir, aesDir := t.TempDir(), t.TempDir()
	for _, run := range []struct{ url, folder string }{{clearURL, clearDir}, {aesURL, aesDir}} {
		if code, out, errOut := h.hubdl("add-url", run.url, "--folder", run.folder, "--category-folders", "off", "--wait"); code != 0 {
			t.Fatalf("add-url %s: %d\n%s\n%s", run.url, code, out, errOut)
		}
	}
	clear, err := os.ReadFile(filepath.Join(clearDir, "clear.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := os.ReadFile(filepath.Join(aesDir, "aes.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(clear, encrypted) {
		t.Fatalf("the encrypted stream joined into %d bytes, the clear one into %d; they differ", len(encrypted), len(clear))
	}
	if d, streams := probeFile(t, filepath.Join(aesDir, "aes.mp4")); math.Abs(d-12) > 1 || streams != "video,audio" {
		t.Fatalf("%.2f s, %s", d, streams)
	}
	if n := len(srv.Requests("/aes/key.bin")); n != 1 { // the video's and the audio's pieces share it
		t.Errorf("the key was fetched %d times; want once for the whole job", n)
	}
	for _, dir := range []string{h.dir, aesDir} {
		filepath.Walk(dir, func(path string, fi os.FileInfo, err error) error {
			if err != nil || fi.IsDir() {
				return nil
			}
			data, _ := os.ReadFile(path)
			for _, v := range []string{string(key), hex.EncodeToString(key)} {
				if bytes.Contains(data, []byte(v)) {
					t.Errorf("%s holds the key", path)
				}
			}
			return nil
		})
	}
	t.Logf("clear and encrypted streams joined into the same %d-byte MP4", len(clear))
}
