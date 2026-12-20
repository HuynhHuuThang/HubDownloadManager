// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"fmt"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// withLimit saves the global settings with a speed limit, before the scheduler opens.
func (e *env) withLimit(bps int64) {
	e.t.Helper()
	settings, err := e.store.LoadSettings()
	if err != nil {
		e.t.Fatal(err)
	}
	settings.MaxBytesPerSecond = bps
	if err := e.store.SaveSettings(settings); err != nil {
		e.t.Fatal(err)
	}
}

// Spec v2 criterion 6, timed for real: two batches, four files, three connections each, a stream
// among them; together they hold to 2 MiB/s (±5 %). Measured where the limit is, in the engine: the
// bytes over the time from adding the batches to both finishing. (The server's side would mislead: on
// loopback its writes land in the sockets' buffers, megabytes of them, long before the engine reads.)
func TestSpeedLimitHoldsAcrossEverything(t *testing.T) {
	e := newEnv(t, 8)
	const limit = 2 << 20
	e.withLimit(limit)
	total := 0
	urls := func(prefix string, n int) []string {
		var out []string
		for i := range n {
			out = append(out, e.srv.Handle(fmt.Sprintf("/%s%d.bin", prefix, i), &testserver.File{Content: testserver.Bytes(1_500_000)}))
			total += 1_500_000
		}
		return out
	}
	st := e.srv.HLS("/vod", pieces(6, 250_000), nil, testserver.File{})
	total += st.Bytes()
	s, _ := e.openJoining()
	connections := func(b *store.BatchSettings) { b.ConnectionsPerFile, b.MinPartSize = 3, 64<<10 }
	start := time.Now()
	b1 := e.add(s, list(urls("a", 2)...), e.settings(connections))
	b2 := e.add(s, list(append(urls("b", 2), st.URL)...), e.settings(connections))
	finished(t, s, b1.ID)
	finished(t, s, b2.ID)
	took := time.Since(start)
	for _, b := range []string{b1.ID, b2.ID} {
		for _, j := range s.Jobs(b) {
			if j.State != store.StateDone {
				t.Fatalf("job %s: %s %s", j.ID, j.State, j.Error)
			}
		}
	}
	rate := float64(total) / took.Seconds()
	if d := rate/limit - 1; d < -0.05 || d > 0.05 {
		t.Fatalf("%d bytes in %v: %.3f MiB/s, want 2 MiB/s ±5 %%", total, took, rate/(1<<20))
	}
	t.Logf("%d bytes in %v across 2 batches, 5 jobs: %.3f MiB/s", total, took.Round(time.Millisecond), rate/(1<<20))
}

// Turning the limit off reaches a download already running within a second (spec v2 contract 10).
func TestSpeedLimitOffAppliesAtOnce(t *testing.T) {
	e := newEnv(t, 1)
	e.withLimit(256 << 10) // 20 MB would take 80 s
	url := e.srv.Handle("/big.bin", &testserver.File{Content: testserver.Bytes(20 << 20)})
	s := e.open()
	b := e.add(s, list(url), e.settings(nil))
	wait(t, s, "the download is under way", func() bool {
		sum, _ := s.Batch(b.ID)
		return sum.Received > 300<<10
	})
	settings := s.Settings()
	settings.MaxBytesPerSecond = 0
	off := time.Now()
	if err := s.SetSettings(settings); err != nil {
		t.Fatal(err)
	}
	finished(t, s, b.ID)
	if took := time.Since(off); took > 2*time.Second {
		t.Fatalf("after the limit went off, the rest took %v", took)
	} else {
		t.Logf("the remaining ~19.7 MB took %v once the limit was off", took.Round(time.Millisecond))
	}
}
