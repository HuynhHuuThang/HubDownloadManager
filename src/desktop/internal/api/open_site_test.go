// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"strings"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

// T41: a download that failed for want of the site's cookies names the page to open, and Open site in Chrome
// opens that page and nothing else; a download that doesn't need one is refused.
func TestOpenSiteOpensTheJobsPage(t *testing.T) {
	e := newEnv(t, 1)
	var opened []string
	e.api.cfg.OpenSite = func(address string) error {
		opened = append(opened, address)
		return nil
	}
	locked := e.srv.Handle("/members/v.mp4", &testserver.File{Content: testserver.Bytes(1000), RequireCookie: "sid=good"})
	open := e.srv.Handle("/open/v.mp4", &testserver.File{Content: testserver.Bytes(1000), ContentType: "video/mp4"})
	w := e.do("POST", "/v1/batches", map[string]any{
		"list": map[string]any{"items": []map[string]string{
			{"url": locked, "page": "http://members.example/watch"},
			{"url": open},
		}},
		"settings": map[string]any{"folder": e.folder},
	})
	expectStatus(t, w, 201)
	added := decode[struct {
		BatchID string   `json:"batchId"`
		JobIDs  []string `json:"jobIds"`
	}](t, w)
	e.wait("the batch finishes", func() bool {
		sum, err := e.sched.Batch(added.BatchID)
		return err == nil && sum.Finished
	})

	w = e.do("GET", "/v1/jobs/"+added.JobIDs[0], nil)
	if !strings.Contains(w.Body.String(), `"openSite":"http://members.example/watch"`) {
		t.Fatalf("the failed job doesn't name its page: %s", w.Body)
	}
	expectStatus(t, e.do("POST", "/v1/jobs/"+added.JobIDs[0]+"/open-site", nil), 204)
	if len(opened) != 1 || opened[0] != "http://members.example/watch" {
		t.Fatalf("opened %q, want the job's page", opened)
	}

	w = e.do("POST", "/v1/jobs/"+added.JobIDs[1]+"/open-site", nil) // done: nothing to open
	expectStatus(t, w, 409)
	if !strings.Contains(w.Body.String(), "doesn't need a site opened") {
		t.Fatalf("a done job: %s", w.Body)
	}
	expectStatus(t, e.do("POST", "/v1/jobs/nope/open-site", nil), 404)
	expectStatus(t, e.do("POST", "/v1/batches/"+added.BatchID+"/open-site", nil), 404) // jobs only
	if len(opened) != 1 {
		t.Fatalf("Chrome opened again: %q", opened)
	}
}

// Only a web address goes to Chrome's command line.
func TestWebAddress(t *testing.T) {
	for s, want := range map[string]bool{
		"http://127.0.0.1:8765/": true, "https://example.com/watch?v=1&t=2": true,
		"": false, "--disable-web-security": false, "file:///C:/x": false, "javascript:alert(1)": false,
		"https://": false, `https://a.example/"x`: false, "https://a.example/ --flag": false,
	} {
		if webAddress(s) != want {
			t.Errorf("webAddress(%q) = %v", s, !want)
		}
	}
}
