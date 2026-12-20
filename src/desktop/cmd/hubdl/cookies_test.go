// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

const goodCookie = "sid=MEMBER-SESSION-7f3a"

func protected(t *testing.T) (*testserver.Server, string, []byte) {
	t.Helper()
	srv := testserver.New()
	t.Cleanup(srv.Close)
	content := testserver.Bytes(256 << 10)
	return srv, srv.Handle("/members/video.mp4", &testserver.File{Content: content, RequireCookie: goodCookie}), content
}

// scanForSecret fails if any file in dir holds the value (spec criterion 8, part).
func scanForSecret(t *testing.T, dir, value string) {
	t.Helper()
	n := 0
	filepath.Walk(dir, func(path string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return nil
		}
		n++
		if data, _ := os.ReadFile(path); bytes.Contains(data, []byte(value)) {
			t.Errorf("%s holds the cookie value", path)
		}
		return nil
	})
	if n == 0 {
		t.Fatalf("nothing to scan in %s", dir)
	}
}

// T16 acceptance, through the real binary: the extension (a fake Chrome here) offers cookies, the
// engine asks for them through the relay, and a members-only file downloads. The cookie is never
// written anywhere in the data folder, logs included.
func TestCookiesThroughTheRelay(t *testing.T) {
	h := newHome(t)
	srv, url, content := protected(t)
	folder := filepath.Join(t.TempDir(), "out")

	c := startChrome(t, h)
	c.send(map[string]any{"id": 1, "type": "provide"})
	c.waitFor("providing", replyTo(1))
	c.send(map[string]any{"id": 4, "type": "subscribe"})
	c.waitFor("subscribed", replyTo(4))
	c.waitFor("the engine to see the browser", func(m map[string]any) bool {
		data, _ := m["data"].(map[string]any)
		return m["event"] == "browser" && data["connected"] == true
	})
	c.send(map[string]any{"id": 2, "type": "hello"})
	if m := c.waitFor("hello", replyTo(2)); m["engine"].(map[string]any)["browserConnected"] != true {
		t.Fatalf("health doesn't see the browser: %v", m)
	}
	c.send(map[string]any{"id": 3, "type": "api", "method": "POST", "path": "/batches", "body": map[string]any{
		"list": map[string]any{"items": []map[string]any{{"url": url}}}, "settings": map[string]any{"folder": folder, "categoryFolders": false}}})
	asked := 0
	c.waitFor("the job done", func(m map[string]any) bool {
		if m["type"] == "cookie-request" {
			asked++
			if m["url"] != url {
				t.Errorf("asked about %v", m["url"])
			}
			c.send(map[string]any{"type": "cookie-reply", "id": m["id"], "cookie": goodCookie})
		}
		data, _ := m["data"].(map[string]any)
		if m["event"] == "job" && data["state"] == "failed" {
			t.Fatalf("the job failed: %v", data["error"])
		}
		return m["event"] == "job" && data["state"] == "done"
	})
	if asked != 1 {
		t.Fatalf("asked %d times, want 1", asked)
	}
	if got, _ := os.ReadFile(filepath.Join(folder, "video.mp4")); !bytes.Equal(got, content) {
		t.Fatal("the file isn't the members-only video")
	}
	for _, r := range srv.Requests("/members/video.mp4") {
		if r.Cookie != goodCookie {
			t.Fatalf("a request carried Cookie %q", r.Cookie)
		}
	}
	c.stdin.Close()
	<-c.exited
	scanForSecret(t, h.dir, "MEMBER-SESSION")
}

// T16 acceptance: with no browser, the same file fails with the exact message, and `--wait` lists it.
func TestNeedsBrowserCookies(t *testing.T) {
	h := newHome(t)
	_, url, _ := protected(t)
	code, out, errOut := h.hubdl("add-url", url, "--folder", t.TempDir(), "--category-folders", "off", "--wait")
	if code != 1 || !strings.Contains(out, "needs browser cookies: open Chrome with HubDownload installed") {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}

	// T41: it says which site to open in Chrome (here the file's own: the link had no page), and the retry.
	_, batch, _ := strings.Cut(out, "Details: hubdl report ")
	batch = strings.TrimSpace(batch)
	site := url[:strings.Index(url, "/members/")+1]
	want := "needs the site's cookies: open " + site + " in Chrome (sign in if it asks), then: hubdl retry "
	if !strings.Contains(out, want+batch+"\n") {
		t.Fatalf("add --wait doesn't say what to do (want %q):\n%s", want+batch, out)
	}
	if code, out, _ := h.hubdl("status", batch); code != 0 || !strings.Contains(out, want+batch+"\n") {
		t.Fatalf("status %s: %d\n%s", batch, code, out)
	}
	_, row, _ := strings.Cut(out, "\n  failed   ")
	job := strings.Fields(row)[0]
	if code, out, _ := h.hubdl("status", job); code != 0 || !strings.Contains(out, want+job+"\n") {
		t.Fatalf("status %s: %d\n%s", job, code, out)
	}
	if code, _, _ := h.hubdl("retry", job); code != 0 {
		t.Fatalf("retry: %d", code)
	}
}

// A list that brings its own cookie: stored with DPAPI, used for the download, and nowhere in
// plain text afterwards.
func TestListCookiesAreStoredEncrypted(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("DPAPI is Windows only")
	}
	h := newHome(t)
	_, url, content := protected(t)
	data, _ := json.Marshal(map[string]any{"includesCredentials": true, "items": []map[string]any{
		{"url": url, "headers": map[string]string{"Cookie": goodCookie}}}})
	path := filepath.Join(t.TempDir(), "members.json")
	os.WriteFile(path, data, 0o600)
	folder := t.TempDir()
	code, out, errOut := h.hubdl("add", path, "--folder", folder, "--category-folders", "off", "--wait")
	if code != 0 {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	if got, _ := os.ReadFile(filepath.Join(folder, "video.mp4")); !bytes.Equal(got, content) {
		t.Fatal("wrong file")
	}
	secrets, _ := filepath.Glob(filepath.Join(h.dir, "secrets", "*.bin"))
	if len(secrets) != 1 {
		t.Fatalf("secrets: %v", secrets)
	}
	scanForSecret(t, h.dir, "MEMBER-SESSION")
}
