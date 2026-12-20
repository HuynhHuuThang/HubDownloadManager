// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// fast keeps retries quick in tests; the real default backoff starts at 1 s.
var fast = Options{RetryDelay: time.Millisecond}

func TestSplit(t *testing.T) {
	for _, tc := range []struct {
		total int64
		parts int
		want  []Range
	}{
		{10, 1, []Range{{0, 9}}},
		{10, 3, []Range{{0, 3}, {4, 7}, {8, 9}}},
		{10, 4, []Range{{0, 2}, {3, 5}, {6, 8}, {9, 9}}},
		{1, 4, []Range{{0, 0}}},
	} {
		if got := split(tc.total, tc.parts); !slices.Equal(got, tc.want) {
			t.Errorf("split(%d, %d) = %v, want %v", tc.total, tc.parts, got, tc.want)
		}
	}
}

func TestPartCount(t *testing.T) {
	const mib = 1 << 20
	for _, tc := range []struct {
		total       int64
		connections int
		minPart     int64
		want        int
	}{
		{100 * mib, 4, mib, 4},
		{2*mib + 1, 4, mib, 2}, // not worth a connection for less than minPart
		{mib / 2, 4, mib, 1},
		{3, 8, 0, 3}, // never an empty part
		{100 * mib, 0, mib, 1},
		{100 * mib, 99, mib, 16}, // capped at the spec's maximum
	} {
		if got := partCount(tc.total, tc.connections, tc.minPart); got != tc.want {
			t.Errorf("partCount(%d, %d, %d) = %d, want %d", tc.total, tc.connections, tc.minPart, got, tc.want)
		}
	}
}

func TestPartsCoverTheFile(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(1<<20 + 7) // odd size, so the last part is shorter
	url := s.Handle("/big.bin", &testserver.File{Content: content})

	res, err, _ := fetch(t, Request{URL: url, Connections: 4}, fast)
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, res.Path, content)

	var ranges []string
	for _, r := range s.Requests("/big.bin")[1:] {
		ranges = append(ranges, r.Range)
	}
	slices.Sort(ranges)
	want := []string{"bytes=0-262145", "bytes=262146-524291", "bytes=524292-786437", "bytes=786438-1048582"}
	if !slices.Equal(ranges, want) {
		t.Fatalf("part requests = %v, want %v", ranges, want)
	}
}

func TestFourConnectionsAreFaster(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(768 * 1024)
	url := s.Handle("/slow.bin", &testserver.File{Content: content, BytesPerSecond: 512 * 1024})

	timed := func(connections int) time.Duration {
		start := time.Now()
		res, err, _ := fetch(t, Request{URL: url, Connections: connections}, fast)
		if err != nil {
			t.Fatal(err)
		}
		assertFile(t, res.Path, content)
		return time.Since(start)
	}
	one, four := timed(1), timed(4)
	t.Logf("1 connection: %v, 4 connections: %v (%.1fx)", one, four, float64(one)/float64(four))
	if float64(one) < 2.5*float64(four) {
		t.Fatalf("4 connections took %v and 1 took %v: less than 2.5x faster", four, one)
	}
}

func TestFlakyServer(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(2 << 20)
	// Every reply is cut after 150 000 bytes, so each 1 MiB part needs 7 requests: 6 retries, more than
	// the 3 allowed. Each cut reply delivered over 128 KiB, so the attempts reset and the job goes through.
	url := s.Handle("/flaky.bin", &testserver.File{Content: content, DropAfter: 150_000})

	res, err, _ := fetch(t, Request{URL: url, Connections: 2, Retries: 3}, fast)
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, res.Path, content)

	sent := 0
	for _, r := range s.Requests("/flaky.bin") {
		sent += r.Sent
	}
	// Resumes start at the last byte written, so the server sends the file about once. Bytes in
	// flight when a connection is cut can be lost, hence the 10 % allowance.
	if sent > len(content)*11/10 {
		t.Fatalf("server sent %d bytes for a %d-byte file: retries asked for too much again", sent, len(content))
	}
}

func TestServerThatNeverDelivers(t *testing.T) {
	s := newServer(t)
	url := s.Handle("/broken.bin", &testserver.File{Content: testserver.Bytes(512 * 1024), DropAfter: 1000})

	_, err, dir := fetch(t, Request{URL: url, Connections: 2, Retries: 3}, fast)
	if err == nil || !strings.Contains(err.Error(), "after 3 retries") {
		t.Fatalf("err = %v, want it to give up after 3 retries", err)
	}
	assertEmptyDir(t, dir)
}

func TestServerIgnoresRangeOnAPart(t *testing.T) {
	s := newServer(t)
	url := s.Handle("/liar.bin", &testserver.File{Content: testserver.Bytes(512 * 1024), IgnoreRangeAfterProbe: true})

	_, err, dir := fetch(t, Request{URL: url, Connections: 2, Retries: 3}, fast)
	if err == nil || !strings.Contains(err.Error(), "ignored Range") {
		t.Fatalf("err = %v, want a loud failure about Range", err)
	}
	assertEmptyDir(t, dir)
	if n := len(s.Requests("/liar.bin")); n > 3 {
		t.Fatalf("%d requests: a server that ignores Range should not be retried", n)
	}
}

func TestWrongContentRangeIsNotWritten(t *testing.T) {
	s := newServer(t)
	url := s.Handle("/shifted.bin", &testserver.File{Content: testserver.Bytes(512 * 1024), MisalignRanges: true})

	_, err, dir := fetch(t, Request{URL: url, Connections: 2, Retries: 1}, fast)
	if err == nil || !strings.Contains(err.Error(), "Content-Range") {
		t.Fatalf("err = %v, want a refusal of the shifted Content-Range", err)
	}
	assertEmptyDir(t, dir)
}

func TestFileChangesDuringDownload(t *testing.T) {
	s := newServer(t)
	oldContent, newContent := testserver.Bytes(512*1024), testserver.Bytes(400*1024)
	slices.Reverse(newContent) // different bytes, so a mix of the two versions can't pass
	behave := func(content []byte, etag string) *testserver.File {
		return &testserver.File{Content: content, ETag: etag, DropAfter: 100 * 1024, BytesPerSecond: 1 << 20}
	}
	url := s.Handle("/changing.bin", behave(oldContent, `"v1"`))

	// Swap the file once both parts have started; each part needs 3 requests, so both still have to resume.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for ctx.Err() == nil && len(s.Requests("/changing.bin")) < 3 {
			time.Sleep(time.Millisecond)
		}
		s.Handle("/changing.bin", behave(newContent, `"v2"`))
	}()

	res, err, _ := fetch(t, Request{URL: url, Connections: 2, Retries: 3}, fast)
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, res.Path, newContent)

	probes := 0
	for _, r := range s.Requests("/changing.bin") {
		if r.Range == "bytes=0-0" {
			probes++
		} else if r.IfRange == "" {
			t.Errorf("part request %s without If-Range", r.Range)
		}
	}
	if probes != 2 {
		t.Fatalf("%d probes, want 2: one at the start, one after the restart", probes)
	}
}

func TestIfRangeUsesOnlyStrongValidators(t *testing.T) {
	for _, tc := range []struct{ etag, lastModified, want string }{
		{`"abc"`, "", `"abc"`},
		{`W/"abc"`, "Tue, 03 Nov 2026 10:00:00 GMT", "Tue, 03 Nov 2026 10:00:00 GMT"}, // weak ETags aren't allowed in If-Range
		{`W/"abc"`, "", ""},
		{"", "", ""},
	} {
		p := probeResult{etag: tc.etag, lastModified: tc.lastModified}
		if got := p.validator(); got != tc.want {
			t.Errorf("validator(%q, %q) = %q, want %q", tc.etag, tc.lastModified, got, tc.want)
		}
	}
}

func TestBackoff(t *testing.T) {
	for attempt, base := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second} {
		for range 100 {
			d := backoff(time.Second, attempt+1)
			if d < base*3/4 || d > base*5/4 {
				t.Fatalf("attempt %d: %v outside %v ±25%%", attempt+1, d, base)
			}
		}
	}
	if d := backoff(time.Second, 40); d > 5*time.Minute {
		t.Fatalf("attempt 40: %v; the delay must be capped", d)
	}
}

// The POC's case 3 (T24): asked for 4 connections, a server that ignores Range gives one stream, used as it
// comes: one request, the file identical, no part asked for again.
func TestFourConnectionsFallBackToOneWithoutRange(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(768 * 1024)
	url := s.Handle("/norange.bin", &testserver.File{Content: content, NoRange: true})
	res, err, _ := fetch(t, Request{URL: url, Connections: 4}, fast)
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, res.Path, content)
	if reqs := s.Requests("/norange.bin"); len(reqs) != 1 {
		t.Fatalf("%d requests; want the probe's one stream", len(reqs))
	}
}
