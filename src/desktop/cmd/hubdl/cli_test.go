// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/api"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// TestMain lets the test binary act as hubdl itself: with HUBDL_TEST_MAIN=1 it runs the command
// line instead of the tests. So the CLI tests run a real hubdl process, and when it starts the
// engine (os.Executable() + "serve"), that is a real detached engine too.
func TestMain(m *testing.M) {
	if os.Getenv("HUBDL_TEST_MAIN") == "1" {
		os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

// home is one data folder, with the engine the CLI starts in it.
type home struct {
	t   *testing.T
	dir string
}

func newHome(t *testing.T) *home {
	h := &home{t: t, dir: t.TempDir()}
	t.Cleanup(h.stopEngine)
	return h
}

// hubdl runs the real binary and returns its exit code and output.
func (h *home) hubdl(args ...string) (code int, stdout, stderr string) {
	h.t.Helper()
	return h.hubdlIn("", args...)
}

// hubdlIn runs hubdl with dir as its working folder ("" = the test's).
func (h *home) hubdlIn(dir string, args ...string) (code int, stdout, stderr string) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HUBDL_TEST_MAIN=1", store.DirEnv+"="+h.dir)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		code = exit.ExitCode()
	case err != nil:
		h.t.Fatalf("hubdl %v: %v", args, err)
	}
	return code, out.String(), errOut.String()
}

// stopEngine kills the engine the CLI started. Only an engine that proves it knows the token is
// killed, so a stale pid can never hit another process.
func (h *home) stopEngine() {
	c, err := client.Connect(h.dir)
	if err != nil {
		return
	}
	if p, err := os.FindProcess(c.Info.PID); err == nil {
		p.Kill()
		p.Wait() // its files must be closed before the temp folder goes
	}
}

var batchRE = regexp.MustCompile(`batch (\S+): (\d+) jobs? queued`)

func batchID(t *testing.T, stdout string) string {
	t.Helper()
	m := batchRE.FindStringSubmatch(stdout)
	if m == nil {
		t.Fatalf("no batch id in %q", stdout)
	}
	return m[1]
}

type item struct {
	URL    string            `json:"url"`
	Expect map[string]any    `json:"expect,omitempty"`
	Extra  map[string]string `json:"-"`
}

func writeItems(t *testing.T, items []item) string {
	t.Helper()
	data, _ := json.Marshal(map[string]any{"format": "hubdownload.list", "version": 1, "items": items})
	path := filepath.Join(t.TempDir(), "list.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// Spec #1: `hubdl add` with a 500-item list and --wait finishes 500/500, every file matching its
// expected size and SHA-256, with no manual steps (the CLI starts the engine itself).
func TestAdd500WithWait(t *testing.T) {
	h := newHome(t)
	srv := testserver.New()
	defer srv.Close()
	contents := map[string][]byte{}
	var items []item
	for i := range 500 {
		content := testserver.Bytes(8*1024 + i*13) // every file a different size
		name := fmt.Sprintf("v%03d.bin", i)
		sum := sha256.Sum256(content)
		contents[name] = content
		items = append(items, item{URL: srv.Handle("/v/"+name, &testserver.File{Content: content}),
			Expect: map[string]any{"size": len(content), "sha256": hex.EncodeToString(sum[:])}})
	}
	folder := filepath.Join(t.TempDir(), "out")

	start := time.Now()
	code, out, errOut := h.hubdl("add", writeItems(t, items), "--parallel", "16", "--folder", folder, "--category-folders", "off", "--name", "five hundred", "--wait")
	if code != 0 || !strings.Contains(out, "500/500 done") {
		t.Fatalf("exit %d after %v\nstdout:\n%s\nstderr:\n%s", code, time.Since(start), out, errOut)
	}
	if !strings.Contains(errOut, "started the engine") {
		t.Fatalf("stderr doesn't say the engine was started: %q", errOut)
	}
	t.Logf("500 files in %v", time.Since(start))
	for name, want := range contents {
		got, err := os.ReadFile(filepath.Join(folder, name))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: %v (or content differs)", name, err)
		}
	}

	report := filepath.Join(t.TempDir(), "report.csv")
	if code, _, errOut := h.hubdl("report", batchID(t, out), "--csv", "-o", report); code != 0 {
		t.Fatalf("report: %d %s", code, errOut)
	}
	data, _ := os.ReadFile(report)
	rows, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF")))).ReadAll()
	if err != nil || len(rows) != 501 {
		t.Fatalf("report has %d rows, %v", len(rows), err)
	}
	for _, r := range rows[1:] {
		if r[4] != "done" { // job_id, url, page, file, state
			t.Fatalf("report row %v", r)
		}
	}
}

// Spec #4, small: failed items are listed with their status, --wait exits 1, and retry on a
// fixed item makes it pass.
func TestWaitExitsOneOnFailureAndRetryFixesIt(t *testing.T) {
	h := newHome(t)
	srv := testserver.New()
	defer srv.Close()
	file := &testserver.File{Content: testserver.Bytes(64 * 1024)}
	items := []item{{URL: srv.Handle("/a.bin", file)}, {URL: srv.URL + "/gone1.bin"}, {URL: srv.Handle("/b.bin", file)}, {URL: srv.URL + "/gone2.bin"}}
	folder := t.TempDir()
	code, out, errOut := h.hubdl("add", writeItems(t, items), "--folder", folder, "--category-folders", "off", "--wait")
	if code != 1 || !strings.Contains(out, "2/4 done, 2 failed") || strings.Count(out, "404") != 2 {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	id := batchID(t, out)

	srv.Handle("/gone1.bin", file)
	srv.Handle("/gone2.bin", file)
	if code, out, errOut := h.hubdl("retry", id); code != 0 || !strings.Contains(out, "retrying batch "+id) {
		t.Fatalf("retry: %d %q %q", code, out, errOut)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		_, out, _ := h.hubdl("status", id)
		if strings.Contains(out, "4/4 done") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after retry:\n%s", out)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestStatusAndActions(t *testing.T) {
	h := newHome(t)
	srv := testserver.New()
	defer srv.Close()
	slow := &testserver.File{Content: testserver.Bytes(4 << 20), BytesPerSecond: 256 * 1024}
	code, out, errOut := h.hubdl("add-url", srv.Handle("/a.bin", slow), srv.Handle("/b.bin", slow), "--parallel", "1", "--folder", t.TempDir(), "--category-folders", "off")
	if code != 0 {
		t.Fatalf("add-url: %d %s", code, errOut)
	}
	id := batchID(t, out)
	if !strings.Contains(out, ": 2 jobs queued") {
		t.Fatalf("two URLs: %q", out)
	}

	if code, out, _ := h.hubdl("pause", id); code != 0 || out != "paused batch "+id+"\n" {
		t.Fatalf("pause: %d %q", code, out)
	}
	var jobID string
	deadline := time.Now().Add(20 * time.Second)
	for {
		_, out, _ = h.hubdl("status", id)
		if strings.Contains(out, "2 paused") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("never paused:\n%s", out)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(out, "JOB") || !strings.Contains(out, "a.bin") {
		t.Fatalf("status of a batch:\n%s", out)
	}
	jobID = regexp.MustCompile(`(?m)^(\d{8}-\d{6}-[0-9a-f]{6})\s+paused`).FindStringSubmatch(out)[1]

	if code, out, _ := h.hubdl("resume", jobID); code != 0 || out != "resumed job "+jobID+"\n" {
		t.Fatalf("resume job: %d %q", code, out)
	}
	if code, out, _ := h.hubdl("status", jobID); code != 0 || !strings.Contains(out, "job "+jobID) || !strings.Contains(out, "url host: 127.0.0.1") {
		t.Fatalf("status of a job: %d\n%s", code, out)
	}
	if code, _, errOut := h.hubdl("retry", jobID); code != 1 || !strings.Contains(errOut, "not allowed") {
		t.Fatalf("retry of a job that hasn't failed: %d %q", code, errOut)
	}
	if code, _, errOut := h.hubdl("cancel", "20260101-000000-abcdef"); code != 1 || !strings.Contains(errOut, "no batch or job") {
		t.Fatalf("cancel of an unknown id: %d %q", code, errOut)
	}
	if code, out, _ := h.hubdl("status"); code != 0 || !strings.Contains(out, "BATCH") || !strings.Contains(out, id) {
		t.Fatalf("status:\n%s", out)
	}
}

// A broken list is reported offline: every error, exit 1, and no engine is started for it.
func TestBrokenListDoesntStartTheEngine(t *testing.T) {
	h := newHome(t)
	list := writeItems(t, []item{{URL: "ftp://a/x"}, {URL: ""}})
	code, _, errOut := h.hubdl("add", list, "--wait")
	if code != 1 || strings.Count(errOut, "error") < 2 || !strings.Contains(errOut, "items[1].url") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(h.dir, api.InfoFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("an engine was started for a broken list")
	}
}

func TestBadFlags(t *testing.T) {
	h := newHome(t)
	list := writeItems(t, []item{{URL: "http://127.0.0.1:1/a.bin"}})
	for _, args := range [][]string{{"add"}, {"add", list, "--delay", "abc"}, {"add", list, "--nope"}, {"add-url"}, {"report"}, {"pause"}} {
		if code, _, _ := h.hubdl(args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	// Out-of-range values are the engine's call; the message names the flag the user typed.
	code, _, errOut := h.hubdl("add", list, "--parallel", "100", "--connections", "0")
	if code != 2 || !strings.Contains(errOut, "--parallel: must be 1 to 64, got 100") || !strings.Contains(errOut, "--connections:") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
}

// When the engine can't start, the CLI says so and says what to do.
func TestCantReachTheEngine(t *testing.T) {
	h := newHome(t)
	h.dir = filepath.Join(t.TempDir(), "a-file")
	os.WriteFile(h.dir, []byte("not a folder"), 0o644)
	code, _, errOut := h.hubdl("status")
	if code != 1 || !strings.Contains(errOut, "can't reach the engine") || !strings.Contains(errOut, "hubdl serve") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
}

// The engine the CLI starts doesn't keep the CLI's working folder: on Windows a folder that is
// some process's working folder can't be deleted, and the engine runs for a long time.
func TestEngineDoesntHoldTheCallersFolder(t *testing.T) {
	h := newHome(t)
	work := filepath.Join(t.TempDir(), "work")
	os.Mkdir(work, 0o755)
	if code, _, errOut := h.hubdlIn(work, "status"); code != 0 || !strings.Contains(errOut, "started the engine") {
		t.Fatalf("status: %d %q", code, errOut)
	}
	if err := os.Remove(work); err != nil {
		t.Fatalf("the folder hubdl ran in can't be removed while the engine runs: %v", err)
	}
}

// Spec #11, with the real binary: a self-signed site fails by default with a clear reason;
// --ca-cert trusts that certificate and still rejects a different one; --insecure succeeds and
// both the report and the engine log carry "TLS NOT VERIFIED".
func TestSelfSignedSites(t *testing.T) {
	h := newHome(t)
	site, other := testserver.NewTLS(), testserver.NewTLS()
	defer site.Close()
	defer other.Close()
	file := &testserver.File{Content: testserver.Bytes(256 * 1024)}
	a, b := site.Handle("/a.bin", file), other.Handle("/b.bin", file)
	certDir := t.TempDir()
	os.WriteFile(filepath.Join(certDir, "site.pem"), site.CertPEM(), 0o644)

	code, out, errOut := h.hubdl("add-url", a, "--folder", t.TempDir(), "--category-folders", "off", "--wait")
	if code != 1 || !strings.Contains(out, "certificate signed by unknown authority") {
		t.Fatalf("default: exit %d\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(out, ": 1 job queued") {
		t.Fatalf("one URL: %q", out)
	}

	// A relative --ca-cert works too: the CLI makes it absolute before the engine sees it.
	code, out, errOut = h.hubdlIn(certDir, "add-url", a, b, "--ca-cert", "site.pem", "--folder", t.TempDir(), "--category-folders", "off", "--wait")
	if code != 1 || !strings.Contains(out, "1/2 done, 1 failed") || !strings.Contains(out, "b.bin") || !strings.Contains(out, "certificate signed by unknown authority") {
		t.Fatalf("--ca-cert: exit %d\n%s\n%s", code, out, errOut)
	}

	code, out, errOut = h.hubdl("add-url", a, "--insecure", "--folder", t.TempDir(), "--category-folders", "off", "--wait")
	if code != 0 || !strings.Contains(out, "1/1 done, TLS NOT VERIFIED") || !strings.Contains(errOut, "warning: TLS NOT VERIFIED") {
		t.Fatalf("--insecure: exit %d\n%s\n%s", code, out, errOut)
	}
	_, report, _ := h.hubdl("report", batchID(t, out), "--csv")
	if !strings.Contains(report, ",NOT VERIFIED\r\n") {
		t.Fatalf("report:\n%s", report)
	}
	if log, _ := os.ReadFile(filepath.Join(h.dir, client.LogFile)); !strings.Contains(string(log), "TLS NOT VERIFIED") {
		t.Fatalf("engine.log:\n%s", log)
	}

	code, _, errOut = h.hubdl("add-url", a, "--insecure", "--ca-cert", filepath.Join(certDir, "site.pem"))
	if code != 2 || !strings.Contains(errOut, "--ca-cert: can't be used with insecureSkipVerify") {
		t.Fatalf("both: exit %d %q", code, errOut)
	}
}
