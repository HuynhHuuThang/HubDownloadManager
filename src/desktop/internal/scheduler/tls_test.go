// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// Each batch gets its own TLS: batches to the same self-signed server never share a connection
// pool, so one batch's --insecure can't quietly turn off another's checks.
func TestTLSIsPerBatch(t *testing.T) {
	e := newEnv(t, 4)
	srv := testserver.NewTLS()
	defer srv.Close()
	content := testserver.Bytes(128 * 1024)
	url := srv.Handle("/a.bin", &testserver.File{Content: content})
	ca := filepath.Join(t.TempDir(), "ca.pem")
	os.WriteFile(ca, srv.CertPEM(), 0o644)

	var logs syncBuffer
	opts := quick
	opts.Log = log.New(&logs, "", 0)
	s := e.openWith(opts)
	insecure := e.add(s, list(url), e.settings(func(b *store.BatchSettings) { b.InsecureSkipVerify = true }))
	plain := e.add(s, list(url), e.settings(nil))
	withCA := e.add(s, list(url), e.settings(func(b *store.BatchSettings) { b.CACert = ca }))
	missingCA := e.add(s, list(url), e.settings(func(b *store.BatchSettings) { b.CACert = filepath.Join(t.TempDir(), "gone.pem") }))
	for _, b := range []store.BatchRecord{insecure, plain, withCA, missingCA} {
		finished(t, s, b.ID)
	}

	for _, tc := range []struct {
		b     store.BatchRecord
		state store.JobState
		err   string
		tls   string
	}{
		{insecure, store.StateDone, "", TLSNotVerified},
		{plain, store.StateFailed, "certificate signed by unknown authority", TLSVerified},
		{withCA, store.StateDone, "", TLSCustomCA},
		{missingCA, store.StateFailed, "caCert", TLSCustomCA},
	} {
		j := jobOf(t, s, tc.b.JobIDs[0])
		if j.State != tc.state || !strings.Contains(j.Error, tc.err) {
			t.Errorf("batch with TLS %q: job %s, error %q", tc.tls, j.State, j.Error)
		}
		if sum, _ := s.Batch(tc.b.ID); sum.TLS != tc.tls {
			t.Errorf("summary TLS = %q, want %q", sum.TLS, tc.tls)
		}
	}
	if got := logs.String(); !strings.Contains(got, "batch "+insecure.ID+": TLS NOT VERIFIED") || strings.Count(got, "TLS NOT VERIFIED") != 1 {
		t.Fatalf("log:\n%s", got)
	}
}

// After a restart, an insecure batch with work left is logged again, so the log of every run
// that downloads without checks carries the mark.
func TestInsecureBatchIsLoggedAfterARestart(t *testing.T) {
	e := newEnv(t, 1)
	s := e.open()
	b := e.add(s, list("https://127.0.0.1:1/a.bin"), e.settings(func(b *store.BatchSettings) { b.InsecureSkipVerify = true }))
	if err := s.PauseBatch(b.ID); err != nil {
		t.Fatal(err)
	}
	s.Close()

	var logs syncBuffer
	opts := quick
	opts.Log = log.New(&logs, "", 0)
	e.openWith(opts)
	if !strings.Contains(logs.String(), "batch "+b.ID+": TLS NOT VERIFIED") {
		t.Fatalf("log after restart:\n%s", logs.String())
	}
}
