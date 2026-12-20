// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/bridge"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// fakeChrome runs hubdl the way Chrome does and speaks native messaging to it, like the POC's
// test_host.py.
type fakeChrome struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	msgs   chan map[string]any
	ended  chan error // the stdout reader's end: io.EOF when the stream ended cleanly
	exited chan error
}

func startChrome(t *testing.T, h *home) *fakeChrome {
	t.Helper()
	cmd := exec.Command(os.Args[0], "chrome-extension://"+testID+"/", "--parent-window=0")
	cmd.Env = append(os.Environ(), "HUBDL_TEST_MAIN=1", store.DirEnv+"="+h.dir)
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := &fakeChrome{t: t, cmd: cmd, stdin: stdin, msgs: make(chan map[string]any, 10000), ended: make(chan error, 1), exited: make(chan error, 1)}
	streamEnd := make(chan error, 1)
	go func() {
		for {
			// Every byte on stdout must be a framed JSON message: a stray print breaks this.
			msg, err := bridge.ReadMessage(stdout, bridge.MaxOut)
			if err != nil {
				streamEnd <- err
				close(c.msgs)
				return
			}
			var m map[string]any
			if err := json.Unmarshal(msg, &m); err != nil {
				streamEnd <- fmt.Errorf("not JSON: %q", msg)
				close(c.msgs)
				return
			}
			c.msgs <- m
		}
	}()
	go func() {
		c.ended <- <-streamEnd // all of stdout is read before Wait closes it
		c.exited <- cmd.Wait()
	}()
	t.Cleanup(func() {
		stdin.Close()
		cmd.Process.Kill()
		if stderr.Len() > 0 {
			t.Logf("relay stderr: %s", stderr.String())
		}
	})
	return c
}

func (c *fakeChrome) send(v any) {
	c.t.Helper()
	data, _ := json.Marshal(v)
	frame := binary.NativeEndian.AppendUint32(nil, uint32(len(data)))
	if _, err := c.stdin.Write(append(frame, data...)); err != nil {
		c.t.Fatal(err)
	}
}

// waitFor returns the first message that ok accepts, within 30 s.
func (c *fakeChrome) waitFor(what string, ok func(map[string]any) bool) map[string]any {
	c.t.Helper()
	timeout := time.After(30 * time.Second)
	for {
		select {
		case m, open := <-c.msgs:
			if !open {
				c.t.Fatalf("waiting for %s: the relay's stdout ended", what)
			}
			if ok(m) {
				return m
			}
		case <-timeout:
			c.t.Fatalf("no %s within 30 s", what)
		}
	}
}

func replyTo(id float64) func(map[string]any) bool {
	return func(m map[string]any) bool { return m["id"] == id && m["type"] != "reply-part" }
}

// T15 acceptance: a fake Chrome drives `hubdl native-host`: the relay starts the engine, submits
// a batch, and streams its events back. The engine keeps running after the relay exits. Nothing
// but framed messages reaches stdout, and the logs hold no secrets.
func TestNativeHostEndToEnd(t *testing.T) {
	h := newHome(t)
	srv := testserver.New()
	defer srv.Close()
	var items []map[string]any
	for i := range 3 {
		url := srv.Handle(fmt.Sprintf("/v/%d.bin", i), &testserver.File{Content: testserver.Bytes(200<<10 + i)})
		items = append(items, map[string]any{"url": url + "?sig=SECRET-SIGNATURE"})
	}
	folder := filepath.Join(t.TempDir(), "out")

	c := startChrome(t, h)
	c.send(map[string]any{"id": 1, "type": "hello"})
	hello := c.waitFor("hello", replyTo(1))
	engine, _ := hello["engine"].(map[string]any)
	if hello["type"] != "hello" || hello["relay"] != version || engine["version"] != version {
		t.Fatalf("hello: %v", hello)
	}

	c.send(map[string]any{"id": 2, "type": "subscribe"})
	c.waitFor("subscribed", replyTo(2))
	c.waitFor("engine connected", func(m map[string]any) bool { return m["type"] == "engine" && m["connected"] == true })

	c.send(map[string]any{"id": 3, "type": "api", "method": "POST", "path": "/batches", "body": map[string]any{
		"list": map[string]any{"items": items}, "settings": map[string]any{"folder": folder, "categoryFolders": false}, "name": "from chrome"}})
	added := c.waitFor("the batch reply", replyTo(3))
	body, _ := added["body"].(map[string]any)
	batch, _ := body["batchId"].(string)
	if added["status"] != 201.0 || batch == "" {
		t.Fatalf("POST /batches: %v", added)
	}

	done := map[string]bool{}
	c.waitFor("3 done jobs", func(m map[string]any) bool {
		data, _ := m["data"].(map[string]any)
		if m["type"] == "event" && m["event"] == "job" && data["batchId"] == batch && data["state"] == "done" {
			done[data["id"].(string)] = true
		}
		return len(done) == 3
	})
	c.waitFor("the finished batch summary", func(m map[string]any) bool {
		data, _ := m["data"].(map[string]any)
		return m["event"] == "batch" && data["id"] == batch && data["finished"] == true
	})

	c.send(map[string]any{"id": 4, "type": "api", "method": "GET", "path": "/jobs?batch=" + batch})
	jobs := c.waitFor("the job list", replyTo(4))
	if list, _ := jobs["body"].([]any); jobs["status"] != 200.0 || len(list) != 3 {
		t.Fatalf("GET /jobs: %v", jobs)
	}
	c.send(map[string]any{"id": 5, "type": "api", "method": "GET", "path": "/bridge/poll"})
	if m := c.waitFor("the refusal", replyTo(5)); m["type"] != "error" {
		t.Fatalf("/bridge/poll: %v", m)
	}
	files, _ := os.ReadDir(folder)
	if len(files) != 3 {
		t.Fatalf("%d files downloaded, want 3", len(files))
	}

	// Chrome closes the port: the relay exits cleanly, its stdout ends between two messages.
	c.stdin.Close()
	select {
	case err := <-c.exited:
		if err != nil {
			t.Fatalf("relay exit: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the relay didn't exit after Chrome closed stdin")
	}
	if err := <-c.ended; err != io.EOF {
		t.Fatalf("stdout carried something that isn't a message: %v", err)
	}

	// The engine outlives the relay (docs/design/engine_lifetime.md).
	if _, err := client.Connect(h.dir); err != nil {
		t.Fatalf("the engine stopped with the relay: %v", err)
	}
	relayLog, _ := os.ReadFile(filepath.Join(h.dir, relayLog))
	for _, want := range []string{"relay started", "chrome-extension://" + testID, "started the engine", "path=/batches", "Chrome closed the connection"} {
		if !strings.Contains(string(relayLog), want) {
			t.Errorf("relay.log lacks %q:\n%s", want, relayLog)
		}
	}
	engineLog, _ := os.ReadFile(filepath.Join(h.dir, client.LogFile))
	if strings.Contains(string(relayLog)+string(engineLog), "SECRET") {
		t.Fatalf("a URL's query reached a log:\n%s\n%s", relayLog, engineLog)
	}
}

// A stray print after protectStdout lands in the log, never on the real stdout.
func TestProtectStdout(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	log, _ := os.Create(filepath.Join(t.TempDir(), "relay.log"))
	defer log.Close()
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout = w
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()

	out := protectStdout(log)
	fmt.Println("a stray line")
	fmt.Fprintln(os.Stderr, "a stray error")
	os.Stdout, os.Stderr = oldOut, oldErr
	if out != w {
		t.Fatal("protectStdout didn't return the real stdout")
	}
	w.Close()
	if leaked, _ := io.ReadAll(r); len(leaked) != 0 {
		t.Fatalf("reached stdout: %q", leaked)
	}
	logged, _ := os.ReadFile(log.Name())
	if !strings.Contains(string(logged), "a stray line") || !strings.Contains(string(logged), "a stray error") {
		t.Fatalf("log: %q", logged)
	}
}

// relay.log starts over past 1 MiB, keeping the previous one.
func TestRelayLogRolls(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, relayLog)
	os.WriteFile(path, bytes.Repeat([]byte("x"), relayLogMax+1), 0o600)
	f := openRelayLog(dir)
	defer f.Close()
	if fi, _ := os.Stat(path); fi.Size() != 0 {
		t.Fatalf("relay.log is %d bytes, want a fresh one", fi.Size())
	}
	if fi, err := os.Stat(path + ".old"); err != nil || fi.Size() != relayLogMax+1 {
		t.Fatalf("relay.log.old: %v", err)
	}
}
