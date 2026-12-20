// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/stream"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// concatJoiner stands in for ffmpeg: it writes every track's pieces one after the other into
// Name + ".bin" and deletes the .parts folder, like stream.Joiner. It records the requests it got;
// checkErr fails Check (no ffmpeg) and joinErr fails Join (keeping the pieces).
type concatJoiner struct {
	mu       sync.Mutex
	reqs     []stream.JoinRequest
	checkErr error
	joinErr  error
}

func (c *concatJoiner) Check() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.checkErr
}

func (c *concatJoiner) Join(_ context.Context, req stream.JoinRequest) (string, int64, error) {
	c.mu.Lock()
	c.reqs = append(c.reqs, req)
	err := c.joinErr
	c.mu.Unlock()
	if err != nil {
		return "", 0, err
	}
	var out bytes.Buffer
	for _, track := range req.Tracks {
		for _, run := range track.Runs {
			for _, f := range run {
				b, err := os.ReadFile(f)
				if err != nil {
					return "", 0, err
				}
				out.Write(b)
			}
		}
	}
	path := req.Name + ".bin"
	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
		return "", 0, err
	}
	return path, int64(out.Len()), os.RemoveAll(req.Parts)
}

func (c *concatJoiner) set(check, join error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.checkErr, c.joinErr = check, join
}

// joined is what concatJoiner makes of a stream: the video's pieces, then the audio's.
func joined(st *testserver.Stream) []byte {
	return bytes.Join(append(slices.Clone(st.Video), st.Audio...), nil)
}

func (e *env) openJoining() (*Scheduler, *concatJoiner) {
	c := &concatJoiner{}
	opts := quick
	opts.Join = c
	return e.openWith(opts), c
}

// A stream's pieces as the server holds them: n pieces of about size bytes, each different.
func pieces(n, size int) [][]byte {
	return testserver.Split(testserver.Bytes(n*size), n)
}

// An HLS master with separate audio: both tracks' pieces download, at most connectionsPerFile at
// a time, into <name>.parts next to the final file; the joiner gets them in order; the job ends
// done with pieces and bytes counted, and the events carry the pieces as they come.
func TestHLSStreamJob(t *testing.T) {
	e := newEnv(t, 3)
	st := e.srv.HLS("/show", pieces(12, 20_000), pieces(6, 5_000), testserver.File{BytesPerSecond: 100_000}) // about 1.5 s
	s, joiner := e.openJoining()
	var mu sync.Mutex
	var seen []store.Pieces
	var states []store.JobState
	stop := s.Subscribe(func(ev Event) {
		if ev.Kind == JobChanged && ev.StateChanged {
			mu.Lock()
			states = append(states, ev.Job.State)
			mu.Unlock()
		}
		if ev.Kind == JobChanged && ev.Job.Pieces != nil {
			mu.Lock()
			seen = append(seen, *ev.Job.Pieces)
			mu.Unlock()
		}
	})
	defer stop()
	j := e.runOneJob(s, list(st.URL), func(b *store.BatchSettings) { b.ConnectionsPerFile = 3 })

	if j.State != store.StateDone {
		t.Fatalf("job is %s: %s", j.State, j.Error)
	}
	parts := filepath.Join(e.folder, "show.parts")
	if j.Path != filepath.Join(e.folder, "show.bin") || j.Stream == nil || j.Stream.Parts != parts || j.Stream.Kind != "hls" {
		t.Fatalf("path %s, stream %+v", j.Path, j.Stream)
	}
	assertContent(t, j.Path, joined(st))
	total := int64(st.Bytes())
	if *j.Pieces != (store.Pieces{Done: 18, Total: 18}) || j.Received != total || j.Size != total {
		t.Errorf("pieces %+v, received %d, size %d; want 18 of 18 and %d", *j.Pieces, j.Received, j.Size, total)
	}
	if j.Requests != 3+18 { // master, video and audio playlists, then each piece once
		t.Errorf("requests = %d, want 21", j.Requests)
	}
	if n := e.srv.MaxFilesInProgress(); n > 3 || n < 2 {
		t.Errorf("at most %d pieces at once; want up to 3 (and more than 1)", n)
	}
	req := joiner.reqs[0]
	if req.Parts != parts || req.Name != filepath.Join(e.folder, "show") || len(req.Tracks) != 2 ||
		len(req.Tracks[0].Runs) != 1 || len(req.Tracks[0].Runs[0]) != 12 || req.Tracks[1].Name != "audio" ||
		filepath.Base(req.Tracks[1].Runs[0][5]) != "audio-00005.aac" || req.Duration != 24 {
		t.Errorf("join request = %+v", req)
	}
	if _, err := os.Stat(parts); !os.IsNotExist(err) {
		t.Errorf("the .parts folder is still there after the join: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []store.JobState{store.StateProbing, store.StateDownloading, store.StateJoining, store.StateDone}
	if fmt.Sprint(states) != fmt.Sprint(want) {
		t.Errorf("states %v, want %v", states, want)
	}
	progress := false
	for _, p := range seen {
		progress = progress || p.Done > 0 && p.Done < p.Total
	}
	if !progress {
		t.Errorf("no event showed pieces in progress: %v", seen)
	}
}

// DASH the same way; the item's fileName names the files.
func TestDASHStreamJob(t *testing.T) {
	e := newEnv(t, 3)
	st := e.srv.DASH("/dash", pieces(8, 10_000), pieces(8, 2_000), testserver.File{})
	s, _ := e.openJoining()
	l := list(st.URL)
	l.Items[0].FileName = "talk.mp4"
	j := e.runOneJob(s, l, nil)
	if j.State != store.StateDone || j.Path != filepath.Join(e.folder, "talk.bin") || j.Stream.Kind != "dash" {
		t.Fatalf("job %s %s, path %s", j.State, j.Error, j.Path)
	}
	assertContent(t, j.Path, joined(st))
}

// A playlist behind an address without .m3u8 is found by the probe's content type.
func TestStreamFoundByTheProbe(t *testing.T) {
	e := newEnv(t, 3)
	st := e.srv.HLS("/hidden", pieces(3, 1000), nil, testserver.File{})
	// The same media playlist, behind an address that doesn't say what it is.
	body := fmt.Sprintf("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1,RESOLUTION=2x2\n%s/hidden/video.m3u8\n", e.srv.URL)
	url := e.srv.Handle("/play", &testserver.File{Content: []byte(body), ContentType: "application/x-mpegURL"})
	s, _ := e.openJoining()
	j := e.runOneJob(s, list(url), nil)
	if j.State != store.StateDone {
		t.Fatalf("job is %s: %s", j.State, j.Error)
	}
	assertContent(t, j.Path, joined(st))
}

// Spec v2 criterion 5: without ffmpeg (no joiner at all, or one whose Check fails) a stream job
// fails at once with the install message and sends nothing; the batch's file job finishes.
func TestNoFFmpeg(t *testing.T) {
	for _, tc := range []struct {
		name string
		join Joiner
	}{
		{"no joiner", nil},
		{"ffmpeg missing", &concatJoiner{checkErr: stream.ErrNoFFmpeg}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, 3)
			st := e.srv.HLS("/s", pieces(5, 1000), nil, testserver.File{})
			content := testserver.Bytes(50_000)
			file := e.srv.Handle("/clip.mp4", &testserver.File{Content: content})
			opts := quick
			opts.Join = tc.join
			s := e.openWith(opts)
			b := e.add(s, list(st.URL, file), e.settings(nil))
			finished(t, s, b.ID)
			j := jobOf(t, s, b.JobIDs[0])
			if j.State != store.StateFailed || j.Error != stream.ErrNoFFmpeg.Error() {
				t.Fatalf("stream job %s %q", j.State, j.Error)
			}
			if n := len(e.srv.Requests("/s/master.m3u8")) + sent(e.srv, st.Pieces); n != 0 {
				t.Errorf("the stream job sent requests (%d) before failing", n)
			}
			if f := jobOf(t, s, b.JobIDs[1]); f.State != store.StateDone {
				t.Fatalf("the file job is %s: %s", f.State, f.Error)
			} else {
				assertContent(t, f.Path, content)
			}
		})
	}
}

// A failed join keeps the pieces; a retry joins again without downloading anything more.
func TestFailedJoinKeepsThePieces(t *testing.T) {
	e := newEnv(t, 3)
	st := e.srv.HLS("/s", pieces(5, 1000), nil, testserver.File{})
	s, joiner := e.openJoining()
	joiner.set(nil, errors.New("ffmpeg couldn't join the pieces: Invalid data found when processing input"))
	j := e.runOneJob(s, list(st.URL), nil)
	if j.State != store.StateFailed || !strings.HasPrefix(j.Error, "ffmpeg couldn't join") || *j.Pieces != (store.Pieces{Done: 5, Total: 5}) {
		t.Fatalf("job %s %q, pieces %+v", j.State, j.Error, j.Pieces)
	}
	if entries, _ := os.ReadDir(j.Stream.Parts); len(entries) != 5 {
		t.Fatalf("%d files in %s, want the 5 pieces", len(entries), j.Stream.Parts)
	}
	before := sent(e.srv, st.Pieces)
	joiner.set(nil, nil)
	if err := s.Retry(j.ID); err != nil {
		t.Fatal(err)
	}
	finished(t, s, j.BatchID)
	if j = jobOf(t, s, j.ID); j.State != store.StateDone {
		t.Fatalf("after the retry the job is %s: %s", j.State, j.Error)
	}
	assertContent(t, j.Path, joined(st))
	if after := sent(e.srv, st.Pieces); after != before {
		t.Errorf("the retry fetched %d more piece bytes; the pieces were all there", after-before)
	}
}

// A link that cuts every reply short still completes, each piece continuing where it was cut, and
// the server sends each byte once.
func TestFlakyStream(t *testing.T) {
	e := newEnv(t, 3)
	st := e.srv.HLS("/flaky", pieces(6, 100_000), pieces(3, 20_000), testserver.File{DropAfter: 30_000})
	s, _ := e.openJoining()
	j := e.runOneJob(s, list(st.URL), nil)
	if j.State != store.StateDone {
		t.Fatalf("job is %s: %s", j.State, j.Error)
	}
	assertContent(t, j.Path, joined(st))
	if got, total := sent(e.srv, st.Pieces), st.Bytes(); got > total*11/10 {
		t.Errorf("the server sent %d bytes for %d", got, total)
	}
}

// Spec v2 criterion 4 in the scheduler: stopped mid-stream (a kill or a clean close), the next start
// completes it, fetching only the missing pieces, and the server sends at most 1.1× their bytes.
func TestStreamRestartResumes(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop func(*Scheduler)
	}{
		{"killed", (*Scheduler).kill},
		{"closed", (*Scheduler).Close},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, 3)
			st := e.srv.HLS("/long", pieces(20, 50_000), pieces(10, 10_000), testserver.File{BytesPerSecond: 250_000})
			s, _ := e.openJoining()
			b := e.add(s, list(st.URL), e.settings(func(b *store.BatchSettings) { b.ConnectionsPerFile = 4 }))
			wait(t, s, "40 % of the pieces are in", func() bool {
				j := jobOf(t, s, b.JobIDs[0])
				return j.Pieces != nil && j.Pieces.Done >= 12
			})
			tc.stop(s)
			if j := mustJobs(t, e.store)[0]; j.Stream == nil || j.Pieces == nil {
				t.Fatalf("after the stop the record has no stream state: %+v", j)
			}

			s2, _ := e.openJoining()
			finished(t, s2, b.ID)
			j := jobOf(t, s2, b.JobIDs[0])
			if j.State != store.StateDone {
				t.Fatalf("job is %s: %s", j.State, j.Error)
			}
			assertContent(t, j.Path, joined(st))
			got, total := sent(e.srv, st.Pieces), st.Bytes()
			if got > total*11/10 {
				t.Fatalf("the server sent %d bytes for %d (%.2fx), more than 1.1x", got, total, float64(got)/float64(total))
			}
			t.Logf("the server sent %.3fx the pieces' bytes", float64(got)/float64(total))
		})
	}
}

// Pacing (contract 3) holds for pieces: no two requests to the host start closer than the delay.
func TestStreamPacing(t *testing.T) {
	e := newEnv(t, 3)
	st := e.srv.HLS("/paced", pieces(5, 1000), nil, testserver.File{})
	s, _ := e.openJoining()
	j := e.runOneJob(s, list(st.URL), func(b *store.BatchSettings) {
		b.ConnectionsPerFile = 4
		b.DelayMs = store.DelayRange{Min: 150, Max: 150}
	})
	if j.State != store.StateDone {
		t.Fatalf("job is %s: %s", j.State, j.Error)
	}
	var at []time.Time
	for _, p := range append(slices.Clone(st.Playlists), st.Pieces...) {
		for _, r := range e.srv.Requests(p) {
			at = append(at, r.At)
		}
	}
	slices.SortFunc(at, func(a, b time.Time) int { return a.Compare(b) })
	for i := 1; i < len(at); i++ {
		if gap := at[i].Sub(at[i-1]); gap < 140*time.Millisecond {
			t.Errorf("requests %d and %d started %v apart, under the 150 ms delay", i, i+1, gap)
		}
	}
}

// Contract 2 for streams: the item's headers go everywhere; the browser's cookies are asked once
// per host and sent there.
func TestStreamHeadersAndLiveCookies(t *testing.T) {
	e := newEnv(t, 3)
	st := e.srv.HLS("/members", pieces(4, 1000), nil, testserver.File{RequireCookie: "sid=good", RequireReferer: "https://site.example/"})
	browser := &fakeBrowser{connected: true, answers: []string{"sid=good"}}
	opts := quick
	opts.Join, opts.Cookies = &concatJoiner{}, browser
	s := e.openWith(opts)
	l := list(st.URL)
	l.Items[0].Headers = map[string]string{"Referer": "https://site.example/watch"}
	j := e.runOneJob(s, l, nil)
	if j.State != store.StateDone {
		t.Fatalf("job is %s: %s", j.State, j.Error)
	}
	if n := browser.timesAsked(); n != 1 {
		t.Errorf("the browser was asked %d times; once for the one host is enough", n)
	}
}

// The list's own cookie and Authorization go to the item's host only: a CDN on another host
// never gets them.
func TestListCredentialsStayOnTheItemsHost(t *testing.T) {
	needsDPAPI(t)
	e := newEnv(t, 3)
	cdn := testserver.New()
	t.Cleanup(cdn.Close)
	var body strings.Builder
	body.WriteString("#EXTM3U\n")
	for i := range 3 {
		u := cdn.Handle(fmt.Sprintf("/p%d.ts", i), &testserver.File{Content: testserver.Bytes(500)})
		fmt.Fprintf(&body, "#EXTINF:2,\n%s\n", u)
	}
	body.WriteString("#EXT-X-ENDLIST\n")
	url := e.srv.Handle("/own/index.m3u8", &testserver.File{Content: []byte(body.String()), RequireCookie: "sid=good"})
	s, _ := e.openJoining()
	j := e.runOneJob(s, withCookie(url, "sid=good"), nil) // with Authorization: Bearer TOKEN-sid=good
	if j.State != store.StateDone {
		t.Fatalf("job is %s: %s", j.State, j.Error)
	}
	if r := e.srv.Requests("/own/index.m3u8"); len(r) != 1 || r[0].Authorization != "Bearer TOKEN-sid=good" {
		t.Errorf("the playlist's request: %+v", r)
	}
	for i := range 3 {
		for _, r := range cdn.Requests(fmt.Sprintf("/p%d.ts", i)) {
			if r.Cookie != "" || r.Authorization != "" {
				t.Errorf("the CDN got Cookie %q, Authorization %q", r.Cookie, r.Authorization)
			}
		}
	}
}

// A playlist refused with no browser to ask says the browser is needed, like a file job.
func TestStreamNeedsTheBrowser(t *testing.T) {
	e := newEnv(t, 3)
	st := e.srv.HLS("/locked", pieces(2, 100), nil, testserver.File{RequireCookie: "sid=good"})
	s, _ := e.openJoining()
	j := e.runOneJob(s, list(st.URL), nil)
	if j.State != store.StateFailed || !strings.HasPrefix(j.Error, ErrNeedsBrowser.Error()) || j.HTTPStatus != http.StatusForbidden {
		t.Fatalf("job %s %q (HTTP %d)", j.State, j.Error, j.HTTPStatus)
	}
}

// A playlist refused while Chrome, connected, has no cookie for its site says so, like a file job.
func TestStreamNoCookieInChrome(t *testing.T) {
	e := newEnv(t, 3)
	st := e.srv.HLS("/locked", pieces(2, 100), nil, testserver.File{RequireCookie: "sid=good"})
	opts := quick
	opts.Join, opts.Cookies = &concatJoiner{}, &fakeBrowser{connected: true, answers: []string{""}}
	j := e.runOneJob(e.openWith(opts), list(st.URL), nil)
	if j.State != store.StateFailed || !strings.HasSuffix(j.Error, "403 Forbidden: "+ErrNoCookie.Error()) || j.HTTPStatus != http.StatusForbidden || j.OpenSite == "" {
		t.Fatalf("job %s %q (HTTP %d)", j.State, j.Error, j.HTTPStatus)
	}
}

// When the stream changed between two runs (another set of pieces), the pieces on disk are thrown
// away, not mixed in.
func TestStreamThatChangedStartsOver(t *testing.T) {
	e := newEnv(t, 3)
	first := e.srv.HLS("/c", pieces(4, 1000), nil, testserver.File{})
	s, joiner := e.openJoining()
	joiner.set(nil, errors.New("join failed")) // so the job stops with every piece in
	j := e.runOneJob(s, list(first.URL), nil)
	oldPlan := j.Stream.Plan
	// The site re-encodes: 6 pieces now, with other names.
	video := pieces(6, 700)
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	for i, p := range video {
		e.srv.Handle(fmt.Sprintf("/c/new%d.ts", i), &testserver.File{Content: p})
		fmt.Fprintf(&b, "#EXTINF:2,\nnew%d.ts\n", i)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	e.srv.Handle("/c/video.m3u8", &testserver.File{Content: []byte(b.String())})
	if err := s.Retry(j.ID); err != nil {
		t.Fatal(err)
	}
	finished(t, s, j.BatchID)
	j = jobOf(t, s, j.ID)
	if j.Stream.Plan == oldPlan || *j.Pieces != (store.Pieces{Done: 6, Total: 6}) {
		t.Fatalf("plan %s (was %s), pieces %+v", j.Stream.Plan, oldPlan, j.Pieces)
	}
	entries, _ := os.ReadDir(j.Stream.Parts)
	if len(entries) != 6 {
		t.Fatalf("%d files in the .parts folder, want the 6 new pieces only", len(entries))
	}
	// The new pieces have the old ones' file names (video-00000.ts…): only their bytes tell whether
	// an old piece was kept in place of a new one.
	for i, want := range video {
		assertContent(t, filepath.Join(j.Stream.Parts, fmt.Sprintf("video-%05d.ts", i)), want)
	}
}

// Cancel deletes the pieces; a retry then starts from nothing, in a folder of its own.
func TestCancelDeletesThePieces(t *testing.T) {
	e := newEnv(t, 3)
	st := e.srv.HLS("/slow", pieces(10, 50_000), nil, testserver.File{BytesPerSecond: 50_000})
	s, _ := e.openJoining()
	b := e.add(s, list(st.URL), e.settings(nil))
	id := b.JobIDs[0]
	wait(t, s, "a piece is in", func() bool { j := jobOf(t, s, id); return j.Pieces != nil && j.Pieces.Done > 0 })
	parts := jobOf(t, s, id).Stream.Parts
	if err := s.Cancel(id); err != nil {
		t.Fatal(err)
	}
	finished(t, s, b.ID)
	j := jobOf(t, s, id)
	if j.State != store.StateCanceled || j.Stream != nil || j.Pieces != nil {
		t.Fatalf("job %s, stream %+v, pieces %+v", j.State, j.Stream, j.Pieces)
	}
	if _, err := os.Stat(parts); !os.IsNotExist(err) {
		t.Fatalf("%s is still there: %v", parts, err)
	}
}

// encryptPiece is what an HLS packager does: AES-128-CBC with PKCS#7 padding.
func encryptPiece(key, iv, data []byte) []byte {
	pad := aes.BlockSize - len(data)%aes.BlockSize
	padded := append(bytes.Clone(data), bytes.Repeat([]byte{byte(pad)}, pad)...)
	block, _ := aes.NewCipher(key)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)
	return out
}

// AES-128 HLS (spec v2 contract 9): two rotating keys, one IV from the playlist and one from the
// sequence numbers. The pieces come out clear, each key is fetched once, and no key or IV is
// anywhere on disk or in the engine's log afterwards.
func TestAES128Stream(t *testing.T) {
	e := newEnv(t, 3)
	key1, key2 := []byte("k1-sixteen-bytes"), []byte("k2-sixteen-bytes")
	iv := []byte("iv-sixteen-bytes")
	clear := pieces(6, 30_000)
	// The keys are fetched like the browser's player fetches them: with the item's headers.
	e.srv.Handle("/aes/k1.key", &testserver.File{Content: key1, RequireReferer: "https://site.example/"})
	e.srv.Handle("/aes/k2.key", &testserver.File{Content: key2, RequireReferer: "https://site.example/"})
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:40\n")
	for i, p := range clear {
		switch i {
		case 0:
			fmt.Fprintf(&b, "#EXT-X-KEY:METHOD=AES-128,URI=\"k1.key\",IV=0x%x\n", iv)
		case 3:
			b.WriteString("#EXT-X-KEY:METHOD=AES-128,URI=\"k2.key\"\n") // the IV is the sequence number now
		}
		enc := encryptPiece(key1, iv, p)
		if i >= 3 {
			seq := make([]byte, 16)
			binary.BigEndian.PutUint64(seq[8:], uint64(40+i))
			enc = encryptPiece(key2, seq, p)
		}
		e.srv.Handle(fmt.Sprintf("/aes/p%d.ts", i), &testserver.File{Content: enc})
		fmt.Fprintf(&b, "#EXTINF:2,\np%d.ts\n", i)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	url := e.srv.Handle("/aes/index.m3u8", &testserver.File{Content: []byte(b.String())})

	var engineLog bytes.Buffer
	opts := quick
	opts.Join = &concatJoiner{}
	opts.Log = log.New(&engineLog, "", 0)
	s := e.openWith(opts)
	l := list(url)
	l.Items[0].Headers = map[string]string{"Referer": "https://site.example/watch"}
	j := e.runOneJob(s, l, nil)
	if j.State != store.StateDone {
		t.Fatalf("job is %s: %s", j.State, j.Error)
	}
	assertContent(t, j.Path, bytes.Join(clear, nil))
	for _, k := range []string{"/aes/k1.key", "/aes/k2.key"} {
		if n := len(e.srv.Requests(k)); n != 1 {
			t.Errorf("%s fetched %d times, want once", k, n)
		}
	}
	if j.Requests != 1+2+6 { // the playlist, the keys, the pieces
		t.Errorf("requests = %d, want 9", j.Requests)
	}
	secrets := []string{string(key1), string(key2), hex.EncodeToString(key1), hex.EncodeToString(key2), string(iv), hex.EncodeToString(iv)}
	noSecretOnDisk(t, e.store.Dir(), secrets...)
	noSecretOnDisk(t, e.folder, secrets...)
	for _, v := range secrets {
		if strings.Contains(engineLog.String(), v) {
			t.Errorf("the engine log holds %q", v)
		}
	}
}

// A key the server refuses fails the job naming only the key's host; nothing is decrypted wrong.
func TestAES128KeyRefused(t *testing.T) {
	e := newEnv(t, 3)
	e.srv.Handle("/aes/k.key", &testserver.File{Content: []byte("k1-sixteen-bytes"), RequireCookie: "sid=good"})
	e.srv.Handle("/aes/p0.ts", &testserver.File{Content: encryptPiece([]byte("k1-sixteen-bytes"), make([]byte, 16), []byte("piece"))})
	url := e.srv.Handle("/aes/index.m3u8", &testserver.File{Content: []byte(
		"#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-KEY:METHOD=AES-128,URI=\"k.key?token=SECRET\"\n#EXTINF:2,\np0.ts\n#EXT-X-ENDLIST\n")})
	s, _ := e.openJoining()
	j := e.runOneJob(s, list(url), nil)
	host := strings.TrimPrefix(e.srv.URL, "http://")
	if want := "video piece 1 of 1 (" + host + "): the AES-128 key: " + host + ": server answered 403 Forbidden"; j.State != store.StateFailed || j.Error != want {
		t.Fatalf("job %s %q\nwant %q", j.State, j.Error, want)
	}
}

// Spec v2 contract 9 with contract 8: resolve in browser finds a playlist on the page, and the job
// goes on as a stream job, with the player request's Referer on the playlist and on the pieces.
func TestResolveFindsAPlaylist(t *testing.T) {
	e := newEnv(t, 3)
	page := e.srv.Handle("/watch/2", &testserver.File{Content: []byte("<!doctype html><video>"), ContentType: "text/html; charset=utf-8"})
	st := e.srv.HLS("/player", pieces(4, 2000), pieces(2, 500), testserver.File{RequireReferer: page})
	tab := &fakeTab{connected: true, answer: finds(Media{URL: st.URL, ContentType: "application/vnd.apple.mpegurl",
		Headers: map[string]string{"Referer": page}})}
	opts := quick
	opts.Resolver, opts.Join = tab, &concatJoiner{}
	s := e.openWith(opts)
	l := list(page)
	l.Items[0].Title = "Episode 2"
	j := e.runOneJob(s, l, browserResolve)
	if j.State != store.StateDone || j.Stream == nil || !j.Resolved {
		t.Fatalf("job %s (%s), stream %+v", j.State, j.Error, j.Stream)
	}
	assertContent(t, j.Path, joined(st))
	if filepath.Base(j.Path) != "Episode 2.bin" { // named for the page, not "master"
		t.Errorf("named %s", filepath.Base(j.Path))
	}
}
