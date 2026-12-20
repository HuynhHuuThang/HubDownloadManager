// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

type added struct {
	BatchID  string               `json:"batchId"`
	JobIDs   []string             `json:"jobIds"`
	Warnings []listformat.Problem `json:"warnings"`
}

// listOf is a list body with one item per URL.
func listOf(urls ...string) map[string]any {
	var items []map[string]any
	for _, u := range urls {
		items = append(items, map[string]any{"url": u})
	}
	return map[string]any{"format": "hubdownload.list", "version": 1, "items": items}
}

// slow serves a 2 MiB file at 256 KiB/s, so a job stays running for a while.
func (e *env) slow(path string) string {
	return e.srv.Handle(path, &testserver.File{Content: testserver.Bytes(2 << 20), BytesPerSecond: 256 * 1024})
}

func (e *env) addBatch(body map[string]any) added {
	e.t.Helper()
	w := e.do("POST", "/v1/batches", body)
	expectStatus(e.t, w, 201)
	return decode[added](e.t, w)
}

// Spec #9: an invalid list gives 400 listing every error, the settings' errors included.
func TestAddBatchListsEveryError(t *testing.T) {
	e := newEnv(t, 1)
	list := map[string]any{"format": "hubdownload.list", "version": 1, "items": []map[string]any{
		{"url": "ftp://a.test/one.mp4"},
		{"url": "https://a.test/two.mp4", "expect": map[string]any{"sha256": "zz"}},
		{"url": "https://a.test/three.mp4", "headers": map[string]string{"X-Note": "a\r\nb"}},
		{"url": "https://a.test/three.mp4"}, // a warning: same URL
	}}
	w := e.do("POST", "/v1/batches", map[string]any{"list": list, "settings": map[string]any{"maxActiveFiles": 0, "retries": 99}})
	er := expectError(t, w, 400, "invalid_list")

	var got []string
	for _, raw := range er.Error.Details {
		var p struct {
			Item     int    `json:"item"`
			Field    string `json:"field"`
			Severity string `json:"severity"`
			Message  string `json:"message"`
		}
		if err := json.Unmarshal(raw, &p); err != nil || p.Message == "" {
			t.Fatalf("detail %s: %v", raw, err)
		}
		got = append(got, fmt.Sprintf("%d %s %s", p.Item, p.Field, p.Severity))
	}
	for _, want := range []string{
		"0 url error", "1 expect.sha256 error", "2 headers.X-Note error", "3 url warning",
		"-1 settings.maxActiveFiles error", "-1 settings.retries error",
	} {
		if !slices.Contains(got, want) {
			t.Errorf("details lack %q; got %q", want, got)
		}
	}
	if len(e.sched.Batches()) != 0 {
		t.Fatal("an invalid list was queued")
	}
}

func TestAddBatchRejectsBadSettings(t *testing.T) {
	e := newEnv(t, 1)
	for name, settings := range map[string]any{
		"a typo":                 map[string]any{"maxActivFiles": 2},
		"a wrong type":           map[string]any{"retries": "three"},
		"a relative folder":      map[string]any{"folder": "downloads"},
		"settings that are text": "fast",
	} {
		w := e.do("POST", "/v1/batches", map[string]any{"list": listOf("https://a.test/x.mp4"), "settings": settings})
		er := expectError(t, w, 400, "invalid_settings")
		if len(er.Error.Details) == 0 {
			t.Errorf("%s: no details", name)
		}
	}
}

func TestAddBatchRejectsBadBodies(t *testing.T) {
	e := newEnv(t, 1)
	for name, body := range map[string]string{
		"not JSON":         "{",
		"no list":          `{"name":"x"}`,
		"a null list":      `{"list":null}`,
		"an unknown key":   `{"list":{"items":[{"url":"https://a.test/x"}]},"priority":1}`,
		"two objects":      `{"list":{"items":[{"url":"https://a.test/x"}]}} {}`,
		"a very long name": `{"list":{"items":[{"url":"https://a.test/x"}]},"name":"` + strings.Repeat("n", 201) + `"}`,
	} {
		w := e.do("POST", "/v1/batches", body)
		if w.Code != 400 {
			t.Errorf("%s: status %d, want 400\n%s", name, w.Code, w.Body.String())
			continue
		}
		decode[errorReply](t, w)
	}
	big := `{"list":"` + strings.Repeat("x", maxBody) + `"}`
	expectError(t, e.do("POST", "/v1/batches", big), 413, "too_large")
}

// Spec #9: a valid list gives 201 with job ids, which the job endpoints know.
func TestAddBatchQueuesEveryItem(t *testing.T) {
	e := newEnv(t, 1)
	urls := []string{e.slow("/a.bin"), e.slow("/b.bin"), e.slow("/a.bin")}
	w := e.do("POST", "/v1/batches", map[string]any{"list": listOf(urls...), "name": "  three files  "})
	expectStatus(t, w, 201)
	got := decode[added](t, w)
	if got.BatchID == "" || len(got.JobIDs) != 3 {
		t.Fatalf("reply = %+v", got)
	}
	if loc := w.Header().Get("Location"); loc != "/v1/batches/"+got.BatchID {
		t.Fatalf("Location = %q", loc)
	}
	if len(got.Warnings) != 1 || got.Warnings[0].Item != 2 || got.Warnings[0].Field != "url" {
		t.Fatalf("warnings = %+v, want the duplicate URL", got.Warnings)
	}

	w = e.do("GET", "/v1/jobs?batch="+got.BatchID, nil)
	expectStatus(t, w, 200)
	var ids []string
	for _, j := range decode[[]store.JobRecord](t, w) {
		ids = append(ids, j.ID)
	}
	if !slices.Equal(ids, got.JobIDs) {
		t.Fatalf("jobs = %v, want %v", ids, got.JobIDs)
	}
	w = e.do("GET", "/v1/batches/"+got.BatchID, nil)
	expectStatus(t, w, 200)
	if sum := decode[scheduler.Summary](t, w); sum.Jobs != 3 || sum.Name != "three files" {
		t.Fatalf("summary = %+v", sum)
	}
	w = e.do("GET", "/v1/batches", nil)
	expectStatus(t, w, 200)
	if all := decode[[]scheduler.Summary](t, w); len(all) != 1 || all[0].ID != got.BatchID {
		t.Fatalf("batches = %+v", all)
	}
	w = e.do("GET", "/v1/jobs/"+got.JobIDs[1], nil)
	expectStatus(t, w, 200)
	if j := decode[store.JobRecord](t, w); j.Item.URL != urls[1] || j.BatchID != got.BatchID {
		t.Fatalf("job = %+v", j)
	}
}

func TestEmptyListsAreArrays(t *testing.T) {
	e := newEnv(t, 1)
	for _, path := range []string{"/v1/batches", "/v1/jobs", "/v1/jobs?state=failed"} {
		w := e.do("GET", path, nil)
		expectStatus(t, w, 200)
		if body := strings.TrimSpace(w.Body.String()); body != "[]" {
			t.Errorf("%s = %s, want []", path, body)
		}
	}
	w := e.do("POST", "/v1/batches", map[string]any{"list": listOf("https://a.test/x.mp4")})
	expectStatus(t, w, 201)
	if !bytes.Contains(w.Body.Bytes(), []byte(`"warnings":[]`)) {
		t.Fatalf("no warnings should still be an array: %s", w.Body.String())
	}
}

// Since T16 a list's credentials are stored encrypted: the batch is accepted, and neither the
// reply nor the job shows them.
func TestCredentialsAreAccepted(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("credentials are stored with DPAPI, Windows only")
	}
	e := newEnv(t, 1)
	list := map[string]any{"items": []map[string]any{{"url": "https://a.test/x.mp4", "headers": map[string]string{"Authorization": "Bearer s3cret"}}}}
	w := e.do("POST", "/v1/batches", map[string]any{"list": list})
	expectStatus(t, w, 201)
	id := decode[map[string]any](t, w)["jobIds"].([]any)[0].(string)
	job := e.do("GET", "/v1/jobs/"+id, nil)
	if strings.Contains(w.Body.String()+job.Body.String(), "s3cret") || !strings.Contains(job.Body.String(), `"credentials": true`) && !strings.Contains(job.Body.String(), `"credentials":true`) {
		t.Fatalf("reply or job shows the secret, or isn't marked:\n%s\n%s", w.Body.String(), job.Body.String())
	}
}

// Where they can't be stored encrypted, the list is refused with credentials_unsupported.
func TestCredentialsThatCantBeStored(t *testing.T) {
	e := newEnv(t, 1)
	secrets := filepath.Join(e.store.Dir(), "secrets")
	os.RemoveAll(secrets)
	os.WriteFile(secrets, nil, 0o600)
	list := map[string]any{"items": []map[string]any{{"url": "https://a.test/x.mp4", "headers": map[string]string{"Authorization": "Bearer s3cret"}}}}
	w := e.do("POST", "/v1/batches", map[string]any{"list": list})
	expectError(t, w, 400, "credentials_unsupported")
	if strings.Contains(w.Body.String(), "s3cret") {
		t.Fatal("the reply repeats the secret")
	}
}

func TestJobActions(t *testing.T) {
	e := newEnv(t, 1)
	b := e.addBatch(map[string]any{"list": listOf(e.slow("/a.bin"), e.slow("/b.bin"))})
	running, queued := b.JobIDs[0], b.JobIDs[1]
	e.wait("the first job runs", func() bool { j, _ := e.sched.Job(running); return j.Received > 0 })

	act := func(id, action string, status int) store.JobRecord {
		t.Helper()
		w := e.do("POST", "/v1/jobs/"+id+"/"+action, nil)
		expectStatus(t, w, status)
		return decode[store.JobRecord](t, w)
	}
	if j := act(queued, "pause", 200); j.State != store.StatePaused {
		t.Fatalf("after pause: %s", j.State)
	}
	if j := act(queued, "resume", 200); j.State != store.StateQueued {
		t.Fatalf("after resume: %s", j.State)
	}
	expectError(t, e.do("POST", "/v1/jobs/"+queued+"/retry", nil), 409, "invalid_state")
	expectError(t, e.do("POST", "/v1/jobs/"+queued+"/dance", nil), 404, "not_found")
	expectError(t, e.do("POST", "/v1/jobs/20260101-000000-abcdef/pause", nil), 404, "not_found")
	expectError(t, e.do("POST", "/v1/jobs/..%2Fsettings/pause", nil), 404, "not_found")
	w := e.do("GET", "/v1/jobs/"+queued+"/pause", nil)
	expectError(t, w, 405, "method_not_allowed")
	if w.Header().Get("Allow") != "POST" {
		t.Fatalf("Allow = %q", w.Header().Get("Allow"))
	}

	// The running job stops asynchronously; the reply is its state at the time.
	act(running, "pause", 200)
	e.wait("the first job is paused", func() bool { j, _ := e.sched.Job(running); return j.State == store.StatePaused })

	w = e.do("GET", "/v1/jobs?state=paused", nil)
	expectStatus(t, w, 200)
	if got := decode[[]store.JobRecord](t, w); len(got) != 1 || got[0].ID != running {
		t.Fatalf("paused jobs = %+v", got)
	}
	expectError(t, e.do("GET", "/v1/jobs?state=sleeping", nil), 400, "invalid_request")
	expectStatus(t, e.do("GET", "/v1/jobs?state=joining", nil), 200) // a stream job's (spec v2 contract 9)
	expectError(t, e.do("GET", "/v1/jobs?batch=20260101-000000-abcdef", nil), 404, "not_found")
}

func TestBatchActions(t *testing.T) {
	e := newEnv(t, 1)
	b := e.addBatch(map[string]any{"list": listOf(e.slow("/a.bin"), e.slow("/b.bin"))})
	w := e.do("POST", "/v1/batches/"+b.BatchID+"/pause", nil)
	expectStatus(t, w, 200)
	if sum := decode[scheduler.Summary](t, w); sum.ID != b.BatchID {
		t.Fatalf("summary = %+v", sum)
	}
	e.wait("both jobs are paused", func() bool { s, _ := e.sched.Batch(b.BatchID); return s.Counts[store.StatePaused] == 2 })
	expectStatus(t, e.do("POST", "/v1/batches/"+b.BatchID+"/resume", nil), 200)
	expectStatus(t, e.do("POST", "/v1/batches/"+b.BatchID+"/cancel", nil), 200)
	e.wait("both jobs are canceled", func() bool { s, _ := e.sched.Batch(b.BatchID); return s.Counts[store.StateCanceled] == 2 })
	expectStatus(t, e.do("POST", "/v1/batches/"+b.BatchID+"/retry", nil), 200)
	expectError(t, e.do("POST", "/v1/batches/"+b.BatchID+"/dance", nil), 404, "not_found")
	expectError(t, e.do("POST", "/v1/batches/20260101-000000-abcdef/pause", nil), 404, "not_found")
}

// DELETE forgets the entry and keeps downloaded files (contract 4).
func TestDeleteKeepsFiles(t *testing.T) {
	e := newEnv(t, 2)
	content := testserver.Bytes(64 * 1024)
	b := e.addBatch(map[string]any{"list": listOf(e.srv.Handle("/a.bin", &testserver.File{Content: content}), e.slow("/b.bin"))})
	done, running := b.JobIDs[0], b.JobIDs[1]
	var path string
	e.wait("one job is done and one runs", func() bool {
		d, _ := e.sched.Job(done)
		r, _ := e.sched.Job(running)
		path = d.Path
		return d.State == store.StateDone && r.Received > 0
	})

	w := e.do("DELETE", "/v1/jobs/"+running, nil)
	expectStatus(t, w, 204)
	if w.Body.Len() != 0 {
		t.Fatalf("204 with a body: %q", w.Body.String())
	}
	expectError(t, e.do("GET", "/v1/jobs/"+running, nil), 404, "not_found")
	expectError(t, e.do("DELETE", "/v1/jobs/"+running, nil), 404, "not_found")

	expectStatus(t, e.do("DELETE", "/v1/batches/"+b.BatchID, nil), 204)
	expectError(t, e.do("GET", "/v1/batches/"+b.BatchID, nil), 404, "not_found")
	expectError(t, e.do("GET", "/v1/jobs/"+done, nil), 404, "not_found")
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("the downloaded file is gone or changed: %v", err)
	}
}

func TestSettings(t *testing.T) {
	e := newEnv(t, 2)
	w := e.do("GET", "/v1/settings", nil)
	expectStatus(t, w, 200)
	before := decode[store.Settings](t, w)
	if before.MaxActiveFiles != 2 || before.Folder != e.folder {
		t.Fatalf("settings = %+v", before)
	}

	w = e.do("PUT", "/v1/settings", map[string]any{"retries": 5, "delayMs": map[string]int{"min": 100, "max": 200}})
	expectStatus(t, w, 200)
	after := decode[store.Settings](t, w)
	want := before
	want.Retries, want.DelayMs = 5, store.DelayRange{Min: 100, Max: 200}
	if after != want {
		t.Fatalf("after PUT = %+v, want %+v", after, want)
	}
	if saved, _ := e.store.LoadSettings(); saved != want {
		t.Fatalf("saved = %+v", saved)
	}

	er := expectError(t, e.do("PUT", "/v1/settings", map[string]any{"retries": 99, "maxActiveFiles": 0}), 400, "invalid_settings")
	var fields []string
	for _, raw := range er.Error.Details {
		var f store.FieldError
		json.Unmarshal(raw, &f)
		fields = append(fields, f.Field)
	}
	slices.Sort(fields)
	if !slices.Equal(fields, []string{"maxActiveFiles", "retries"}) {
		t.Fatalf("fields = %v", fields)
	}
	expectError(t, e.do("PUT", "/v1/settings", map[string]any{"caCert": `C:\ca.pem`}), 400, "invalid_settings") // per batch only
	expectError(t, e.do("PUT", "/v1/settings", "[1,2]"), 400, "invalid_settings")
	if got := e.sched.Settings(); got != want {
		t.Fatalf("a rejected PUT changed the settings: %+v", got)
	}
	expectError(t, e.do("DELETE", "/v1/settings", nil), 405, "method_not_allowed")
}

func TestUnknownPathsAreJSON404(t *testing.T) {
	e := newEnv(t, 1)
	for _, path := range []string{"/", "/v1", "/v1/", "/v2/batches", "/v1/batches/", "/v1/jobs/a/b/c"} {
		w := e.do("GET", path, nil)
		if w.Code == 301 || w.Code == 307 || w.Code == 308 {
			continue // ServeMux tidies some paths with a redirect; that's fine
		}
		expectError(t, w, 404, "not_found")
	}
}

func TestRepliesAreJSONAndNotCached(t *testing.T) {
	e := newEnv(t, 1)
	noToken := func(r *http.Request) { r.Header.Del("Authorization") }
	for _, w := range []*httptest.ResponseRecorder{
		e.do("GET", "/v1/settings", nil), e.do("GET", "/v1/nope", nil), e.do("GET", "/v1/settings", nil, noToken),
	} {
		h := w.Header()
		if got := h["Content-Type"]; len(got) != 1 || got[0] != "application/json; charset=utf-8" {
			t.Errorf("Content-Type = %v", got)
		}
		if got := h["Cache-Control"]; len(got) != 1 || got[0] != "no-store" {
			t.Errorf("Cache-Control = %v", got)
		}
		if got := h["X-Content-Type-Options"]; len(got) != 1 || got[0] != "nosniff" {
			t.Errorf("X-Content-Type-Options = %v", got)
		}
	}
}
