// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/stream"
)

// Spec #9: a missing or wrong token gives 401.
func TestTokenIsRequired(t *testing.T) {
	e := newEnv(t, 1)
	for _, path := range []string{"/v1/batches", "/v1/jobs", "/v1/settings", "/v1/no-such-thing"} {
		for name, auth := range map[string]string{
			"no header":     "",
			"wrong token":   "Bearer " + testToken[:63] + "0",
			"short token":   "Bearer " + testToken[:10],
			"no Bearer":     testToken,
			"other scheme":  "Basic " + testToken,
			"lower bearer":  "bearer " + testToken,
			"empty bearer":  "Bearer ",
			"token plus ws": "Bearer " + testToken + " ",
		} {
			w := e.do("GET", path, nil, func(r *http.Request) { r.Header.Set("Authorization", auth) })
			expectError(t, w, 401, "unauthorized")
			if w.Header().Get("WWW-Authenticate") == "" {
				t.Errorf("%s, %s: 401 without WWW-Authenticate", path, name)
			}
		}
		if w := e.do("GET", path, nil); w.Code == 401 {
			t.Fatalf("%s: the right token got 401", path)
		}
	}
}

// An engine started without a token must not accept an empty one.
func TestEmptyTokenNeverMatches(t *testing.T) {
	e := newEnv(t, 1)
	e.api.Close()
	e.api = New(e.sched, Config{Port: testPort, Version: "test", Started: time.Now()})
	for _, auth := range []string{"", "Bearer ", "Bearer"} {
		w := e.do("GET", "/v1/settings", nil, func(r *http.Request) { r.Header.Set("Authorization", auth) })
		expectError(t, w, 401, "unauthorized")
	}
}

// Spec #9: a wrong Host gives 403 (DNS rebinding), even with the right token.
func TestHostMustBeLoopbackWithOurPort(t *testing.T) {
	e := newEnv(t, 1)
	for _, host := range []string{
		"evil.test:4000", "127.0.0.1:4001", "127.0.0.1", "localhost", "[::1]:4000",
		"127.0.0.1.evil.test:4000", "localhost.evil.test:4000", "127.0.0.2:4000", "0.0.0.0:4000", "",
	} {
		for _, path := range []string{"/v1/settings", "/v1/health"} {
			w := e.do("GET", path, nil, func(r *http.Request) { r.Host = host })
			expectError(t, w, 403, "forbidden")
		}
	}
	for _, host := range []string{"127.0.0.1:4000", "localhost:4000", "LocalHost:4000"} {
		w := e.do("GET", "/v1/settings", nil, func(r *http.Request) { r.Host = host })
		expectStatus(t, w, 200)
	}
}

// Spec #9: any Origin header gives 403. Browsers send one on cross-site requests, and our own
// clients (CLI, relay, scripts) never do, so a web page can't drive the engine.
func TestAnyOriginIsForbidden(t *testing.T) {
	e := newEnv(t, 1)
	for _, origin := range []string{"http://evil.test", "null", "chrome-extension://abcdefghijklmnop", "http://127.0.0.1:4000", ""} {
		for _, path := range []string{"/v1/settings", "/v1/health", "/v1/batches"} {
			w := e.do("GET", path, nil, func(r *http.Request) { r.Header.Set("Origin", origin) })
			expectError(t, w, 403, "forbidden")
		}
	}
	// A CORS preflight carries an Origin too, so it never gets the headers that would let a page through.
	w := e.do("OPTIONS", "/v1/batches", nil, func(r *http.Request) {
		r.Header.Set("Origin", "http://evil.test")
		r.Header.Set("Access-Control-Request-Method", "POST")
	})
	expectError(t, w, 403, "forbidden")
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("a preflight got Access-Control-Allow-Origin")
	}
}

// Spec #9: /health works without auth, so clients can find the engine.
func TestHealthNeedsNoToken(t *testing.T) {
	e := newEnv(t, 1)
	w := e.do("GET", "/v1/health", nil, func(r *http.Request) { r.Header.Del("Authorization") })
	expectStatus(t, w, 200)
	h := decode[map[string]any](t, w)
	if h["version"] != "test" || h["browserConnected"] != false {
		t.Fatalf("health = %v", h)
	}
	if up, ok := h["uptime"].(float64); !ok || up < 0 {
		t.Fatalf("uptime = %v", h["uptime"])
	}
	expectError(t, e.do("POST", "/v1/health", nil), 405, "method_not_allowed")
}

// /health?nonce=N answers proof = HMAC-SHA256(token, "hubdl-health:" + N). A client checks it
// before sending the token, so a program that took the port after the engine stopped never gets it.
func TestHealthProvesItKnowsTheToken(t *testing.T) {
	e := newEnv(t, 1)
	noToken := func(r *http.Request) { r.Header.Del("Authorization") }
	nonce := "00112233445566778899aabbccddeeff"
	w := e.do("GET", "/v1/health?nonce="+nonce, nil, noToken)
	expectStatus(t, w, 200)
	got := decode[map[string]any](t, w)["proof"]
	if want := HealthProof(testToken, nonce); got != want || len(want) != 64 {
		t.Fatalf("proof = %v, want %s", got, want)
	}
	if HealthProof(testToken, nonce) == HealthProof(testToken[:63]+"0", nonce) {
		t.Fatal("the proof doesn't depend on the token")
	}
	if HealthProof(testToken, nonce) == HealthProof(testToken, nonce[:31]+"0") {
		t.Fatal("the proof doesn't depend on the nonce, so an old answer could be replayed")
	}
	if p := decode[map[string]any](t, e.do("GET", "/v1/health", nil, noToken))["proof"]; p != nil {
		t.Fatalf("a proof without a nonce: %v", p)
	}
	for _, bad := range []string{"xyz", "0011", strings.Repeat("a", 130)} {
		expectError(t, e.do("GET", "/v1/health?nonce="+bad, nil, noToken), 400, "invalid_request")
	}
}

// Health says whether stream jobs can be joined: ffmpeg found, and its version (spec v2 contract 14).
func TestHealthReportsFFmpeg(t *testing.T) {
	e := newEnv(t, 1)
	get := func() map[string]any {
		return decode[map[string]any](t, e.do("GET", "/v1/health", nil))["ffmpeg"].(map[string]any)
	}
	if f := get(); f["found"] != false || f["version"] != nil {
		t.Errorf("ffmpeg with no finder = %v", f)
	}
	e.api.cfg.FFmpeg = func() (stream.Tools, error) { return stream.Tools{FFmpeg: `C:\ff\ffmpeg.exe`, Version: "9.0.1"}, nil }
	if f := get(); f["found"] != true || f["version"] != "9.0.1" || len(f) != 2 {
		t.Errorf("ffmpeg found = %v (the path stays private)", f)
	}
	e.api.cfg.FFmpeg = func() (stream.Tools, error) { return stream.Tools{}, stream.ErrNoFFmpeg }
	if f := get(); f["found"] != false {
		t.Errorf("ffmpeg missing = %v", f)
	}
}
