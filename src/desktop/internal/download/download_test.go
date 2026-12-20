// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

const size = 300 * 1024 // a few test-server pieces, small enough to stay fast

func newServer(t *testing.T) *testserver.Server {
	t.Helper()
	s := testserver.New()
	t.Cleanup(s.Close)
	return s
}

// fetch downloads req into a fresh folder and returns the result, the error and that folder.
func fetch(t *testing.T, req Request, opts Options) (Result, error, string) {
	t.Helper()
	req.Dir = t.TempDir()
	res, err := New(opts).Get(context.Background(), req)
	return res, err, req.Dir
}

// assertFile checks that path holds exactly want.
func assertFile(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s: got %d bytes, want %d; content differs", filepath.Base(path), len(got), len(want))
	}
}

// assertEmptyDir checks that a failed download left nothing behind: no final file, no .part.
func assertEmptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Errorf("left behind: %s", e.Name())
	}
}

func TestRangeServer(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(size)
	url := s.Handle("/videos/clip.mp4", &testserver.File{Content: content, ContentType: "video/mp4"})

	res, err, dir := fetch(t, Request{URL: url}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != filepath.Join(dir, "clip.mp4") || res.Size != size {
		t.Fatalf("result = %+v", res)
	}
	assertFile(t, res.Path, content)

	reqs := s.Requests("/videos/clip.mp4")
	if len(reqs) != 2 || reqs[0].Range != "bytes=0-0" || reqs[1].Range != "bytes=0-307199" {
		t.Fatalf("want a probe then one closed range, got %+v", reqs)
	}
}

func TestNoRangeServerReusesTheProbe(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(size)
	url := s.Handle("/clip.mp4", &testserver.File{Content: content, NoRange: true})

	res, err, _ := fetch(t, Request{URL: url}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, res.Path, content)
	if reqs := s.Requests("/clip.mp4"); len(reqs) != 1 {
		t.Fatalf("the 200 probe should be streamed, not asked for again; got %d requests", len(reqs))
	}
}

func TestEmptyFile(t *testing.T) {
	s := newServer(t)
	url := s.Handle("/empty.bin", &testserver.File{Content: []byte{}})

	res, err, _ := fetch(t, Request{URL: url}, Options{})
	if err != nil {
		t.Fatal(err) // the probe gets 416 for an empty file; that must not be an error
	}
	assertFile(t, res.Path, nil)

	// The second request has no Range header. That is the only kind Go would ask to gzip,
	// so it is where DisableCompression shows.
	reqs := s.Requests("/empty.bin")
	if len(reqs) != 2 || reqs[1].Range != "" || reqs[1].AcceptEncoding != "" {
		t.Fatalf("want a probe, then a plain GET without Accept-Encoding; got %+v", reqs)
	}
}

func TestProtectedFile(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(size)
	url := s.Handle("/members/video.mp4", &testserver.File{
		Content: content, RequireCookie: "session=letmein", RequireReferer: s.URL + "/members/",
	})
	cookie := http.Header{"Cookie": {"session=letmein"}}
	referer := http.Header{"Referer": {s.URL + "/members/page"}}
	both := http.Header{"Cookie": cookie["Cookie"], "Referer": referer["Referer"]}

	for _, tc := range []struct {
		name   string
		header http.Header
	}{
		{"no cookie", referer},
		{"no referer", cookie},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err, dir := fetch(t, Request{URL: url, Header: tc.header}, Options{})
			if err == nil || !strings.Contains(err.Error(), "403") {
				t.Fatalf("err = %v, want one that says 403", err)
			}
			assertEmptyDir(t, dir)
		})
	}

	t.Run("both", func(t *testing.T) {
		res, err, _ := fetch(t, Request{URL: url, Header: both}, Options{})
		if err != nil {
			t.Fatal(err)
		}
		assertFile(t, res.Path, content)
		for _, r := range s.Requests("/members/video.mp4") {
			if r.Status == http.StatusOK || r.Status == http.StatusPartialContent {
				if r.Cookie != "session=letmein" {
					t.Errorf("cookie sent = %q", r.Cookie)
				}
			}
		}
	})
}

func TestStatusErrors(t *testing.T) {
	s := newServer(t)
	_, err, dir := fetch(t, Request{URL: s.URL + "/missing.mp4"}, Options{})
	var se *StatusError
	if !errors.As(err, &se) || se.Code != 404 || !strings.Contains(err.Error(), "404") {
		t.Fatalf("err = %v, want a *StatusError for 404", err)
	}
	assertEmptyDir(t, dir)
}

func TestVerify(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(size)
	url := s.Handle("/clip.mp4", &testserver.File{Content: content})
	sum := sha256.Sum256(content)
	good := hex.EncodeToString(sum[:])
	bad := strings.Repeat("0", 64)

	for _, tc := range []struct {
		name    string
		size    int64
		sha     string
		wantErr string
	}{
		{"size and hash match", size, good, ""},
		{"hash only", 0, good, ""},
		{"wrong size", size + 1, "", "size"},
		{"wrong hash", 0, bad, "SHA-256"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err, dir := fetch(t, Request{URL: url, ExpectSize: tc.size, ExpectSHA256: tc.sha}, Options{})
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				assertFile(t, res.Path, content)
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want one about %s", err, tc.wantErr)
			}
			assertEmptyDir(t, dir)
		})
	}
}

func TestManagedHeadersAreNotReplayed(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(size)
	url := s.Handle("/clip.mp4", &testserver.File{Content: content})
	header := http.Header{"Range": {"bytes=100-"}, "Accept-Encoding": {"gzip"}, "Referer": {"https://example.com/"}}

	res, err, _ := fetch(t, Request{URL: url, Header: header}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, res.Path, content)
	reqs := s.Requests("/clip.mp4")
	if reqs[0].Range != "bytes=0-0" {
		t.Errorf("probe Range = %q: the list's Range header leaked through", reqs[0].Range)
	}
	for _, r := range reqs {
		if r.AcceptEncoding != "" {
			t.Errorf("Accept-Encoding = %q: compressed replies would break byte offsets", r.AcceptEncoding)
		}
		if r.Referer != "https://example.com/" {
			t.Errorf("Referer = %q, want the replayed one", r.Referer)
		}
	}
}

func TestIdleTimeout(t *testing.T) {
	s := newServer(t)
	url := s.Handle("/stuck.mp4", &testserver.File{Content: testserver.Bytes(size), StallAfter: 1000})

	start := time.Now()
	_, err, dir := fetch(t, Request{URL: url}, Options{IdleTimeout: 200 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "no data for") {
		t.Fatalf("err = %v, want an idle timeout", err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("gave up after %v; the idle timeout did not fire", took)
	}
	assertEmptyDir(t, dir)
}

func TestCanceled(t *testing.T) {
	s := newServer(t)
	url := s.Handle("/slow.mp4", &testserver.File{Content: testserver.Bytes(size), BytesPerSecond: 64 * 1024})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	dir := t.TempDir()
	_, err := New(Options{}).Get(ctx, Request{URL: url, Dir: dir})
	if err == nil || !strings.Contains(err.Error(), "context deadline exceeded") {
		t.Fatalf("err = %v, want the context's error", err)
	}
	assertEmptyDir(t, dir)
}

// Get refuses playlists before sending anything: the scheduler downloads them as stream jobs.
func TestStreamingPlaylistsAreRefused(t *testing.T) {
	s := newServer(t)
	url := s.Handle("/live/index.m3u8", &testserver.File{Content: []byte("#EXTM3U\n")})

	for _, req := range []Request{
		{URL: url},
		{URL: s.URL + "/manifest", ContentType: "application/dash+xml"},
	} {
		_, err, dir := fetch(t, req, Options{})
		if !errors.Is(err, ErrStream) {
			t.Fatalf("%s: err = %v", req.URL, err)
		}
		assertEmptyDir(t, dir)
	}
	if n := len(s.Requests("/live/index.m3u8")); n != 0 {
		t.Fatalf("made %d requests for a playlist; it should be refused before any", n)
	}
}

func TestServerNamesTheFile(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(1024)
	url := s.Handle("/download", &testserver.File{
		Content:            content,
		ContentType:        "video/mp4",
		ContentDisposition: `attachment; filename="plain.mp4"; filename*=UTF-8''B%C3%A0i%20h%E1%BB%8Dc%201.mp4`,
	})

	res, err, dir := fetch(t, Request{URL: url}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "Bài học 1.mp4"); res.Path != want {
		t.Fatalf("path = %q, want %q", res.Path, want)
	}

	// The item's own fileName (what the user typed in the review page) wins over the server.
	res, err, dir = fetch(t, Request{URL: url, FileName: "my name.mp4"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "my name.mp4"); res.Path != want {
		t.Fatalf("path = %q, want %q", res.Path, want)
	}
}

func TestNameClashGetsANumber(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(1024)
	url := s.Handle("/clip.mp4", &testserver.File{Content: content})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "clip.mp4"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "clip (1).mp4.part"), nil, 0o644); err != nil {
		t.Fatal(err) // another download is writing "clip (1).mp4" right now
	}

	res, err := New(Options{}).Get(context.Background(), Request{URL: url, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "clip (2).mp4"); res.Path != want {
		t.Fatalf("path = %q, want %q", res.Path, want)
	}
	assertFile(t, res.Path, content)
	assertFile(t, filepath.Join(dir, "clip.mp4"), []byte("mine")) // never overwritten
}
