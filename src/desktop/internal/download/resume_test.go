// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// checkpoints records what OnCheckpoint reported, as the scheduler would save it.
type checkpoints struct {
	mu   sync.Mutex
	list []Checkpoint
}

func (c *checkpoints) add(cp Checkpoint) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = append(c.list, cp)
}

func (c *checkpoints) last() Checkpoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.list[len(c.list)-1]
}

var checkpointFast = Options{RetryDelay: time.Millisecond, CheckpointEvery: 20 * time.Millisecond}

// interrupt starts a download and cancels it after d, as a pause or an engine shutdown would.
func interrupt(t *testing.T, req Request, d time.Duration) *checkpoints {
	t.Helper()
	cps := &checkpoints{}
	req.OnCheckpoint, req.KeepPart = cps.add, true
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	if _, err := New(checkpointFast).Get(ctx, req); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("interrupted download: err = %v", err)
	}
	return cps
}

func resumeFrom(cp Checkpoint) *Resume {
	return &Resume{Path: cp.Path, Size: cp.Size, Validator: cp.Validator, Segments: cp.Segments}
}

func sentBytes(s *testserver.Server, path string) int {
	n := 0
	for _, r := range s.Requests(path) {
		n += r.Sent
	}
	return n
}

func TestResumeContinuesFromTheSavedSegments(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(2 << 20)
	url := s.Handle("/big.bin", &testserver.File{Content: content, ETag: `"v1"`, BytesPerSecond: 1 << 20})
	req := Request{URL: url, Dir: t.TempDir(), Connections: 4, DynamicSplit: true, SplitFloor: floor32k, Retries: 3}

	cp := interrupt(t, req, 300*time.Millisecond).last()
	if cp.Path == "" || cp.Size != int64(len(content)) || cp.Validator != `"v1"` || len(cp.Segments) == 0 ||
		cp.Received == 0 || cp.Received >= cp.Size {
		t.Fatalf("checkpoint after the interruption = %+v", cp)
	}
	if _, err := os.Stat(cp.Path + ".part"); err != nil {
		t.Fatalf("KeepPart: the .part file is gone: %v", err)
	}
	// The resume talks to a second server with the same file and ETag. The first server logs a
	// request when its handler ends, so its interrupted requests would show up late in its log.
	s2 := newServer(t)
	req.URL = s2.Handle("/big.bin", &testserver.File{Content: content, ETag: `"v1"`, BytesPerSecond: 1 << 20})
	req.Resume = resumeFrom(cp)
	res, err := New(checkpointFast).Get(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != cp.Path {
		t.Fatalf("resumed into %q, want the same file %q", res.Path, cp.Path)
	}
	assertFile(t, res.Path, content)

	for _, r := range s2.Requests("/big.bin") {
		if strings.HasPrefix(r.Range, "bytes=0-") && r.Range != "bytes=0-0" {
			t.Errorf("the resume asked for %s: bytes already on disk were downloaded again", r.Range)
		}
	}
	if sent := sentBytes(s, "/big.bin") + sentBytes(s2, "/big.bin"); sent > len(content)*11/10 {
		t.Fatalf("server sent %d bytes for a %d-byte file across the interruption (over 1.1x)", sent, len(content))
	}
}

func TestResumeStartsOverWhenTheFileChanged(t *testing.T) {
	s := newServer(t)
	oldContent := testserver.Bytes(1 << 20)
	url := s.Handle("/v.bin", &testserver.File{Content: oldContent, ETag: `"v1"`, BytesPerSecond: 1 << 20})
	req := Request{URL: url, Dir: t.TempDir(), Connections: 2, Retries: 3}
	cp := interrupt(t, req, 200*time.Millisecond).last()

	newContent := slices.Clone(oldContent)
	slices.Reverse(newContent)
	s.Handle("/v.bin", &testserver.File{Content: newContent, ETag: `"v2"`})
	req.Resume = resumeFrom(cp)
	res, err := New(checkpointFast).Get(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != cp.Path {
		t.Fatalf("path %q, want the reserved %q", res.Path, cp.Path)
	}
	assertFile(t, res.Path, newContent) // no old bytes left in it
}

func TestResumeWithoutThePartFileStartsOver(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(1 << 20)
	url := s.Handle("/gone.bin", &testserver.File{Content: content, ETag: `"v1"`, BytesPerSecond: 1 << 20})
	req := Request{URL: url, Dir: t.TempDir(), Connections: 2, Retries: 3}
	cp := interrupt(t, req, 200*time.Millisecond).last()
	if err := os.Remove(cp.Path + ".part"); err != nil {
		t.Fatal(err)
	}

	req.Resume = resumeFrom(cp)
	res, err := New(checkpointFast).Get(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, res.Path, content)
}

func TestKeepPart(t *testing.T) {
	s := newServer(t)
	content := testserver.Bytes(512 * 1024)
	flaky := s.Handle("/flaky.bin", &testserver.File{Content: content, DropAfter: 1000})
	good := s.Handle("/good.bin", &testserver.File{Content: content})

	// A network failure keeps the .part, so a retry can resume.
	cps := &checkpoints{}
	dir := t.TempDir()
	_, err := New(fast).Get(context.Background(), Request{URL: flaky, Dir: dir, Connections: 2, KeepPart: true, OnCheckpoint: cps.add})
	if err == nil {
		t.Fatal("the flaky download should fail with Retries: 0")
	}
	if cp := cps.last(); cp.Path == "" || len(cp.Segments) == 0 {
		t.Fatalf("last checkpoint = %+v, want the segments to resume from", cp)
	} else if _, err := os.Stat(cp.Path + ".part"); err != nil {
		t.Fatalf("the .part was deleted: %v", err)
	}

	// A wrong hash means the bytes are bad: never keep them.
	_, err, dir = fetch(t, Request{URL: good, KeepPart: true, ExpectSHA256: strings.Repeat("0", 64)}, fast)
	if err == nil {
		t.Fatal("hash mismatch accepted")
	}
	assertEmptyDir(t, dir)
}

func TestCheckpointsAnnounceVerifying(t *testing.T) {
	s := newServer(t)
	url := s.Handle("/a.bin", &testserver.File{Content: testserver.Bytes(64 * 1024)})
	cps := &checkpoints{}
	if _, err, _ := fetch(t, Request{URL: url, OnCheckpoint: cps.add}, fast); err != nil {
		t.Fatal(err)
	}
	first, last := cps.list[0], cps.last()
	if first.Path == "" || first.Verifying {
		t.Fatalf("first checkpoint = %+v, want the reserved path, not verifying yet", first)
	}
	if !last.Verifying || last.Received != 64*1024 {
		t.Fatalf("last checkpoint = %+v, want verifying with every byte received", last)
	}
}
