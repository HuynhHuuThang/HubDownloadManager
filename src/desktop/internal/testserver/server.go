// SPDX-License-Identifier: GPL-3.0-or-later

// Package testserver is a local HTTP server for the downloader's integration tests. Like the
// POC's demo site, it can demand a cookie and a Referer, support Range or ignore it, and slow
// each connection down; each File says which. It records every request so tests can check
// what the downloader actually sent.
package testserver

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// File is one URL on the server and how it behaves.
type File struct {
	Content            []byte
	ContentType        string // default application/octet-stream
	ContentDisposition string // sent as is when set
	ETag               string // also turns on If-Range: a request whose If-Range differs gets 200 and the whole file

	NoRange               bool   // ignore Range and always answer 200 with the whole file
	IgnoreRangeAfterProbe bool   // honour only "bytes=0-0", then ignore Range, like a broken proxy
	MisalignRanges        bool   // answer part requests from one byte later than asked, with a matching Content-Range
	RequireCookie         string // "name=value" that must appear in the Cookie header, or 403
	RequireReferer        string // prefix the Referer must start with, or 403
	Challenge             int    // > 0: answer every request with this status (403 or 503) and Cloudflare's bot-check page
	BytesPerSecond        int    // per connection; 0 means as fast as possible
	StallAfter            int    // > 0: send this many body bytes, then go silent until the client gives up
	DropAfter             int    // > 0: cut the connection after this many body bytes of every reply (a flaky link)

	SlowFirstConnection int // > 0: the first TCP connection the server accepts runs at this many bytes per second (/uneven/)
	MaxConcurrent       int // > 0: more replies than this in progress at once get 429 Too Many Requests
	MaxRangeBytes       int // > 0: a 206 carries at most this many bytes, like a CDN that caps ranges
}

// Request is what the server saw in one request.
type Request struct {
	Path           string
	Range          string
	Cookie         string
	Authorization  string
	Referer        string
	AcceptEncoding string
	IfRange        string
	At             time.Time // when the request arrived
	Ended          time.Time // when it stopped being in progress: the handler returned or the client hung up
	Conn           int64     // the TCP connection it came on: 1, 2, 3…
	Status         int
	Sent           int // body bytes written
}

// Server serves Files registered with Handle.
type Server struct {
	*httptest.Server

	mu       sync.Mutex
	files    map[string]*File
	requests []*Request     // in arrival order; fields fill in as the reply runs, under mu
	active   map[string]int // replies in progress, per path
	maxFiles int            // the most different paths that had replies in progress at once
	maxReqs  map[string]int // the most replies in progress at once, per path
	conns    atomic.Int64   // TCP connections accepted so far
	certPEM  []byte         // NewTLS's self-signed certificate
}

type connKey struct{}

// New starts a server. Call Close when done (t.Cleanup(s.Close) works).
func New() *Server {
	s := newServer()
	s.Start()
	return s
}

func newServer() *Server {
	s := &Server{files: map[string]*File{}, active: map[string]int{}, maxReqs: map[string]int{}}
	s.Server = httptest.NewUnstartedServer(http.HandlerFunc(s.serve))
	s.Config.ConnContext = func(ctx context.Context, _ net.Conn) context.Context {
		return context.WithValue(ctx, connKey{}, s.conns.Add(1)) // number each connection: 1, 2, 3…
	}
	return s
}

// Handle registers f at path ("/videos/a.mp4") and returns its full URL. Calling it again for the
// same path swaps the file, as if it changed on the server; replies already running keep the old one.
func (s *Server) Handle(path string, f *File) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[path] = f
	return s.URL + path
}

// Requests returns every request made to path so far, in arrival order. A request still in
// progress shows what it has done so far.
func (s *Server) Requests(path string) []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Request
	for _, r := range s.requests {
		if r.Path == path {
			out = append(out, *r)
		}
	}
	return out
}

// MaxFilesInProgress is the most different files the server was sending at the same moment.
func (s *Server) MaxFilesInProgress() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxFiles
}

// MaxConcurrentRequests is the most replies for path that were in progress at the same moment.
func (s *Server) MaxConcurrentRequests(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxReqs[path]
}

// Bytes returns n bytes of repeatable pseudo-random content, so a wrong offset can't go unnoticed
// the way it would with zeros or a repeating pattern.
func Bytes(n int) []byte {
	r := rand.New(rand.NewChaCha8([32]byte{'h', 'u', 'b'}))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

var rangeRE = regexp.MustCompile(`^bytes=(\d+)-(\d*)$`)

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	seen := &Request{
		Path: r.URL.Path, Range: r.Header.Get("Range"), Cookie: r.Header.Get("Cookie"),
		Referer: r.Header.Get("Referer"), Authorization: r.Header.Get("Authorization"), AcceptEncoding: r.Header.Get("Accept-Encoding"),
		IfRange: r.Header.Get("If-Range"), At: time.Now(),
	}
	seen.Conn, _ = r.Context().Value(connKey{}).(int64)
	s.mu.Lock()
	s.requests = append(s.requests, seen) // logged on arrival, so the log is in order
	s.mu.Unlock()
	status := s.respond(w, r, seen)
	s.setStatus(seen, status)
}

func (s *Server) setStatus(seen *Request, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen.Status = status
}

// respond writes the reply and returns its status code.
func (s *Server) respond(w http.ResponseWriter, r *http.Request, seen *Request) int {
	s.mu.Lock()
	f := s.files[r.URL.Path]
	busy := f != nil && f.MaxConcurrent > 0 && s.active[r.URL.Path] >= f.MaxConcurrent
	if f != nil && !busy {
		s.active[r.URL.Path]++
		s.maxFiles = max(s.maxFiles, len(s.active))
		s.maxReqs[r.URL.Path] = max(s.maxReqs[r.URL.Path], s.active[r.URL.Path])
		// A reply stops counting when its handler returns or when the client closes the connection,
		// whichever comes first. A throttled handler only notices a closed connection at its next
		// write, but the connection is already gone: counting it longer would report a connection
		// the client no longer has.
		done := func() {
			s.mu.Lock()
			seen.Ended = time.Now()
			if s.active[r.URL.Path]--; s.active[r.URL.Path] == 0 {
				delete(s.active, r.URL.Path) // so len(s.active) counts files in progress
			}
			s.mu.Unlock()
		}
		stop := context.AfterFunc(r.Context(), done)
		defer func() {
			if stop() { // the client was still connected: count the end here
				done()
			}
		}()
	}
	s.mu.Unlock()
	if f == nil {
		http.NotFound(w, r)
		return http.StatusNotFound
	}
	if busy {
		w.WriteHeader(http.StatusTooManyRequests)
		return http.StatusTooManyRequests
	}
	if f.Challenge > 0 { // as Cloudflare does for a client that isn't a browser
		w.Header().Set("Server", "cloudflare")
		w.Header().Set("Cf-Mitigated", "challenge")
		w.Header().Set("Content-Type", "text/html; charset=UTF-8")
		w.WriteHeader(f.Challenge)
		w.Write([]byte("<!DOCTYPE html><title>Just a moment...</title>"))
		return f.Challenge
	}
	if !hasCookie(r, f.RequireCookie) || !strings.HasPrefix(r.Referer(), f.RequireReferer) {
		w.WriteHeader(http.StatusForbidden)
		return http.StatusForbidden
	}

	h := w.Header()
	h.Set("Content-Type", valueOrDefault(f.ContentType, "application/octet-stream"))
	if f.ContentDisposition != "" {
		h.Set("Content-Disposition", f.ContentDisposition)
	}
	if f.ETag != "" {
		h.Set("ETag", f.ETag)
	}

	size := int64(len(f.Content))
	start, end := int64(0), size-1
	status := http.StatusOK
	if m := rangeRE.FindStringSubmatch(r.Header.Get("Range")); m != nil && honoursRange(r, f) {
		start, _ = strconv.ParseInt(m[1], 10, 64)
		if f.MisalignRanges && r.Header.Get("Range") != "bytes=0-0" {
			start++
		}
		if m[2] != "" {
			end, _ = strconv.ParseInt(m[2], 10, 64)
			end = min(end, size-1)
		}
		if f.MaxRangeBytes > 0 && start < size {
			end = min(end, start+int64(f.MaxRangeBytes)-1)
		}
		if start >= size || start > end {
			h.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return http.StatusRequestedRangeNotSatisfiable
		}
		status = http.StatusPartialContent
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
	}
	if !f.NoRange {
		h.Set("Accept-Ranges", "bytes")
	}
	h.Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	s.setStatus(seen, status) // set before writeBody: DropAfter ends the handler with a panic
	w.WriteHeader(status)
	s.writeBody(w, r, f, f.Content[start:end+1], seen)
	return status
}

// honoursRange decides whether this request gets a 206.
func honoursRange(r *http.Request, f *File) bool {
	if f.NoRange || f.IgnoreRangeAfterProbe && r.Header.Get("Range") != "bytes=0-0" {
		return false
	}
	// If-Range means "only if the file is still this version": otherwise send the whole new file.
	ifRange := r.Header.Get("If-Range")
	return ifRange == "" || ifRange == f.ETag
}

// writeBody sends body in small pieces, sleeping before each to keep to the connection's speed.
// Sleeping before (not after) a piece means the handler returns as soon as the last byte is out.
func (s *Server) writeBody(w http.ResponseWriter, r *http.Request, f *File, body []byte, seen *Request) {
	const piece = 16 * 1024
	flusher, _ := w.(http.Flusher)
	sent := 0
	for len(body) > 0 {
		n := min(piece, len(body))
		if f.StallAfter > 0 {
			n = min(n, f.StallAfter-sent)
			if n <= 0 {
				<-r.Context().Done() // silent until the client hangs up
				return
			}
		}
		if f.DropAfter > 0 {
			n = min(n, f.DropAfter-sent)
			if n <= 0 {
				panic(http.ErrAbortHandler) // the server closes the connection mid-body, without logging
			}
		}
		if rate := speed(r, f); rate > 0 {
			time.Sleep(time.Duration(n) * time.Second / time.Duration(rate))
		}
		if _, err := w.Write(body[:n]); err != nil {
			return // the client went away; normal when it cancels
		}
		if flusher != nil {
			flusher.Flush()
		}
		body, sent = body[n:], sent+n
		s.mu.Lock()
		seen.Sent = sent
		s.mu.Unlock()
	}
}

// speed is the bytes per second for this request's connection; 0 means no limit.
func speed(r *http.Request, f *File) int {
	if f.SlowFirstConnection > 0 && r.Context().Value(connKey{}) == int64(1) {
		return f.SlowFirstConnection
	}
	return f.BytesPerSecond
}

func hasCookie(r *http.Request, want string) bool {
	if want == "" {
		return true
	}
	for _, c := range r.Cookies() {
		if c.Name+"="+c.Value == want {
			return true
		}
	}
	return false
}

func valueOrDefault(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
