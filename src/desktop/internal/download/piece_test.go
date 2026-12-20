// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

var quickRetries = Options{RetryDelay: time.Millisecond}

// getPiece downloads req into a fresh folder (when req.Path is empty) and returns the piece's path,
// the requests sent, the bytes OnBytes heard of in total, and the error.
func getPiece(t *testing.T, req PieceRequest) (path string, requests int, heard int64, err error) {
	t.Helper()
	if req.Path == "" {
		req.Path = filepath.Join(t.TempDir(), "video-00000.ts")
	}
	var n atomic.Int64
	req.OnBytes = func(b int64) { n.Add(b) }
	requests, err = New(quickRetries).Piece(context.Background(), req)
	return req.Path, requests, n.Load(), err
}

func sent(reqs []testserver.Request) int {
	total := 0
	for _, r := range reqs {
		total += r.Sent
	}
	return total
}

func TestWholePiece(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(size)
	url := s.Handle("/v/seg-1.ts", &testserver.File{Content: content, ContentType: "video/mp2t"})
	path, requests, heard, err := getPiece(t, PieceRequest{URL: url, Length: -1})
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, path, content)
	if _, err := os.Stat(path + ".part"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf(".part left behind: %v", err)
	}
	reqs := s.Requests("/v/seg-1.ts")
	if requests != 1 || len(reqs) != 1 || reqs[0].Range != "" || heard != size {
		t.Fatalf("requests = %d, server saw %+v, heard %d bytes", requests, reqs, heard)
	}
}

// A byte-range piece asks for exactly its bytes and gets them.
func TestByteRangePiece(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(size)
	url := s.Handle("/v/main.mp4", &testserver.File{Content: content})
	path, _, _, err := getPiece(t, PieceRequest{URL: url, Offset: 1000, Length: 5000})
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, path, content[1000:6000])
	if reqs := s.Requests("/v/main.mp4"); len(reqs) != 1 || reqs[0].Range != "bytes=1000-5999" {
		t.Fatalf("server saw %+v", reqs)
	}
}

// A link that cuts every reply short still gets the piece, each request continuing from the last
// byte written, and every byte crosses the wire once. Progress resets the retry count: 2 retries are
// plenty for 5 cuts.
func TestFlakyPieceContinues(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(size)
	for _, c := range []struct {
		name string
		req  PieceRequest
		want []byte
	}{
		{"whole", PieceRequest{Length: -1, Retries: 2}, content},
		{"range", PieceRequest{Offset: 7, Length: size - 7, Retries: 2}, content[7:]},
	} {
		path := "/flaky/" + c.name
		c.req.URL = s.Handle(path, &testserver.File{Content: content, DropAfter: 64 * 1024})
		got, requests, heard, err := getPiece(t, c.req)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		assertFile(t, got, c.want)
		if reqs := s.Requests(path); requests < 5 || sent(reqs) != len(c.want) || heard != int64(len(c.want)) {
			t.Errorf("%s: %d requests, the server sent %d bytes for %d, heard %d", c.name, requests, sent(reqs), len(c.want), heard)
		}
	}
}

// Retries count failures in a row without a new byte: a link cut three times (each time with
// progress) and then refusing once still gets the piece with one retry allowed.
func TestRetriesCountOnlyFailuresWithoutProgress(t *testing.T) {
	content := testserver.Bytes(40_000)
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		call := n
		mu.Unlock()
		if call == 4 {
			w.WriteHeader(http.StatusServiceUnavailable) // no byte this time
			return
		}
		from := 0
		if rest, ok := strings.CutPrefix(r.Header.Get("Range"), "bytes="); ok {
			from, _ = strconv.Atoi(strings.TrimSuffix(rest, "-"))
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, len(content)-1, len(content)))
			w.Header().Set("Content-Length", strconv.Itoa(len(content)-from))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(len(content)))
		}
		if call <= 3 { // the first three replies are cut after 5000 bytes
			w.Write(content[from : from+5000])
			panic(http.ErrAbortHandler)
		}
		w.Write(content[from:])
	}))
	defer srv.Close()
	path, requests, _, err := getPiece(t, PieceRequest{URL: srv.URL + "/p.ts", Length: -1, Retries: 1})
	if err != nil {
		t.Fatalf("after %d requests: %v", requests, err)
	}
	assertFile(t, path, content)
	if requests != 5 {
		t.Errorf("%d requests, want 5 (three cut, one refused, one to finish)", requests)
	}
}

// A .part from an earlier try (a pause, a restart) is continued, not started over.
func TestPieceResumesItsPart(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(size)
	url := s.Handle("/v/seg-2.ts", &testserver.File{Content: content})
	path := filepath.Join(t.TempDir(), "video-00002.ts")
	if err := os.WriteFile(path+".part", content[:100000], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := getPiece(t, PieceRequest{URL: url, Length: -1, Path: path}); err != nil {
		t.Fatal(err)
	}
	assertFile(t, path, content)
	if reqs := s.Requests("/v/seg-2.ts"); len(reqs) != 1 || reqs[0].Range != "bytes=100000-" {
		t.Fatalf("server saw %+v", reqs)
	}
}

// A server that ignores Range sends the whole piece again: the .part starts over, and progress
// takes back the bytes it had counted.
func TestPieceStartsOverWhenRangeIsIgnored(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(size)
	url := s.Handle("/v/norange.ts", &testserver.File{Content: content, NoRange: true})
	path := filepath.Join(t.TempDir(), "video-00003.ts")
	os.WriteFile(path+".part", content[:5000], 0o644)
	_, _, heard, err := getPiece(t, PieceRequest{URL: url, Length: -1, Path: path})
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, path, content)
	if heard != size-5000 { // -5000 when it started over, +size for the whole piece
		t.Errorf("heard %d bytes, want %d", heard, size-5000)
	}

	// A byte range can't be taken from a whole file sent from byte 0: that fails, without retries.
	_, requests, _, err := getPiece(t, PieceRequest{URL: url, Offset: 10, Length: 100, Retries: 3})
	if !errors.Is(err, errIgnoredRange) || requests != 1 {
		t.Fatalf("range piece from a server without Range: %v after %d requests", err, requests)
	}
}

func TestPieceFailures(t *testing.T) {
	s := newServer(t)
	page := s.Handle("/login", &testserver.File{Content: []byte("<html>log in</html>"), ContentType: "text/html; charset=utf-8"})
	missing := s.URL + "/nothing.ts"
	busy := s.Handle("/busy.ts", &testserver.File{Content: []byte("x"), Challenge: 503})
	for _, c := range []struct {
		name     string
		url      string
		requests int
		check    func(error) bool
	}{
		{"web page", page, 1, func(err error) bool { return errors.Is(err, ErrWebPage) }},
		{"404", missing, 1, func(err error) bool { var se *StatusError; return errors.As(err, &se) && se.Code == 404 }},
		// Challenge pages aren't retried either (a browser is needed), so try a plain 503 below
		{"bot check", busy, 1, func(err error) bool { var se *StatusError; return errors.As(err, &se) && se.Challenge }},
	} {
		path, requests, _, err := getPiece(t, PieceRequest{URL: c.url, Length: -1, Retries: 3})
		if !c.check(err) || requests != c.requests {
			t.Errorf("%s: %v after %d requests", c.name, err, requests)
		}
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s: a failed piece was renamed into place", c.name)
		}
	}
	// A dead server (nothing listens any more): the first try and Retries more, then the error.
	gone := testserver.New()
	dead := gone.Handle("/dead.ts", &testserver.File{Content: testserver.Bytes(1000)})
	gone.Close()
	requests, err := New(quickRetries).Piece(context.Background(), PieceRequest{URL: dead, Length: -1, Retries: 2, Path: filepath.Join(t.TempDir(), "p")})
	if err == nil || requests != 3 {
		t.Errorf("dead server: %v after %d requests, want 3", err, requests)
	}
}

// Stopping keeps the .part for the next try.
func TestPieceStoppedKeepsItsPart(t *testing.T) {
	s := newServer(t)
	url := s.Handle("/slow.ts", &testserver.File{Content: testserver.Bytes(size), BytesPerSecond: 64 * 1024})
	path := filepath.Join(t.TempDir(), "p.ts")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := New(quickRetries).Piece(ctx, PieceRequest{URL: url, Length: -1, Path: path}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if fi, err := os.Stat(path + ".part"); err != nil || fi.Size() == 0 {
		t.Fatalf(".part after a stop: %v %v", fi, err)
	}
}

func TestFetch(t *testing.T) {
	s := newServer(t)
	body := []byte("#EXTM3U\n#EXT-X-ENDLIST\n")
	url := s.Handle("/v/index.m3u8", &testserver.File{Content: body, ContentType: "application/vnd.apple.mpegurl"})
	d := New(quickRetries)
	f, err := d.Fetch(context.Background(), FetchRequest{URL: url, Max: 1000})
	if err != nil || string(f.Data) != string(body) || f.URL != url || f.ContentType != "application/vnd.apple.mpegurl" || f.Requests != 1 {
		t.Fatalf("Fetch = %+v, %v", f, err)
	}
	// Too big fails at once: asking again gets the same reply.
	if f, err := d.Fetch(context.Background(), FetchRequest{URL: url, Max: 10, Retries: 3}); err == nil || f.Requests != 1 {
		t.Fatalf("too big: %+v, %v", f, err)
	}
	// A 404 isn't retried; a cut reply is.
	if f, err := d.Fetch(context.Background(), FetchRequest{URL: s.URL + "/none", Max: 10, Retries: 3}); err == nil || f.Requests != 1 {
		t.Fatalf("404: %+v, %v", f, err)
	}
	cut := s.Handle("/cut.m3u8", &testserver.File{Content: testserver.Bytes(50000), DropAfter: 100})
	if f, err := d.Fetch(context.Background(), FetchRequest{URL: cut, Max: 1 << 20, Retries: 2}); err == nil || f.Requests != 3 {
		t.Fatalf("cut reply: %+v, %v; want 3 tries", f, err)
	}
}
