// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"errors"
	"strings"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// A site's bot check (Cloudflare's "Cf-Mitigated: challenge") answers a non-browser with 403 or
// 503 and a web page. The error says so, keeps the status for the report, and isn't retried:
// asking again gets the same check. (Found on Pexels in Checkpoint 2.)
func TestBotCheckIsNamed(t *testing.T) {
	for _, status := range []int{403, 503} {
		s := newServer(t)
		url := s.Handle("/v.mp4", &testserver.File{Content: testserver.Bytes(4096), Challenge: status})
		res, err, dir := fetch(t, Request{URL: url, Retries: 3}, fast)
		var se *StatusError
		if !errors.As(err, &se) || se.Code != status || !se.Challenge ||
			!strings.Contains(err.Error(), "bot check") || !strings.Contains(err.Error(), "browser") {
			t.Fatalf("%d: err = %v", status, err)
		}
		if res.Requests != 1 || retryable(err) || busy(err) {
			t.Fatalf("%d: %d requests, retryable %v, busy %v; a bot check is final", status, res.Requests, retryable(err), busy(err))
		}
		assertEmptyDir(t, dir)
	}
	// A plain 403 stays plain.
	s := newServer(t)
	_, err, _ := fetch(t, Request{URL: s.Handle("/p.mp4", &testserver.File{Content: testserver.Bytes(64), RequireCookie: "a=b"})}, fast)
	if err == nil || strings.Contains(err.Error(), "bot check") {
		t.Fatalf("plain 403: %v", err)
	}
}

// A link to a web page, not a media file, fails with a clear reason instead of saving the page
// under the video's name and calling it done.
func TestWebPageIsNotAMediaFile(t *testing.T) {
	for _, ct := range []string{"text/html; charset=UTF-8", "application/xhtml+xml", "TEXT/HTML"} {
		s := newServer(t)
		url := s.Handle("/video/37852836/", &testserver.File{Content: []byte("<!doctype html><p>a page</p>"), ContentType: ct})
		_, err, dir := fetch(t, Request{URL: url}, fast)
		if !errors.Is(err, ErrWebPage) || !strings.Contains(err.Error(), "web page") {
			t.Fatalf("%s: err = %v", ct, err)
		}
		assertEmptyDir(t, dir)
	}
	// Text that isn't a page still downloads (a subtitle file, say).
	s := newServer(t)
	content := []byte("1\n00:00:01,000 --> 00:00:02,000\nhello\n")
	res, err, _ := fetch(t, Request{URL: s.Handle("/sub.srt", &testserver.File{Content: content, ContentType: "text/plain"})}, fast)
	if err != nil {
		t.Fatal(err)
	}
	assertFile(t, res.Path, content)
}
