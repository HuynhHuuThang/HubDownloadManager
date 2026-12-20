// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// running is one Run in the background.
type running struct {
	dir  string
	stop context.CancelFunc
	done chan error
}

func startRun(t *testing.T, dir string, port int) *running {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	r := &running{dir: dir, stop: stop, done: make(chan error, 1)}
	go func() {
		r.done <- Run(ctx, RunConfig{Dir: dir, Port: port, Version: "test", Scheduler: quick, Log: io.Discard})
	}()
	t.Cleanup(func() { r.close(t) })
	return r
}

// close stops the run and returns its error; repeated calls return nil.
func (r *running) close(t *testing.T) error {
	t.Helper()
	if r.done == nil {
		return nil
	}
	r.stop()
	select {
	case err := <-r.done:
		r.done = nil
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not return after its context was canceled")
		return nil
	}
}

// listening polls api.json until it names a port, and fails if Run returned first.
func (r *running) listening(t *testing.T) Info {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if info, err := ReadInfo(r.dir); err == nil && info.Port != 0 {
			return info
		}
		select {
		case err := <-r.done:
			r.done = nil
			t.Fatalf("Run returned %v before writing api.json", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
	t.Fatal("api.json never named a port")
	return Info{}
}

func get(t *testing.T, info Info, path string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d%s", info.Port, path), nil)
	req.Header.Set("Authorization", "Bearer "+info.Token)
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

// api.json is written only once the server is listening: the moment a client sees it, the port
// answers, with no retry. And the server binds 127.0.0.1 only.
func TestRunListensOnLoopbackOnly(t *testing.T) {
	r := startRun(t, t.TempDir(), 0)
	info := r.listening(t)
	if resp := get(t, info, "/v1/health"); resp.StatusCode != 200 {
		t.Fatalf("health: %d", resp.StatusCode)
	}
	if resp := get(t, info, "/v1/settings"); resp.StatusCode != 200 {
		t.Fatalf("settings with the token from api.json: %d", resp.StatusCode)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(info.Token) || info.PID != os.Getpid() || info.Version != "test" {
		t.Fatalf("api.json = %+v", info)
	}

	others := []string{"::1"}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ip, ok := a.(*net.IPNet); ok && !ip.IP.IsLoopback() && ip.IP.To4() != nil {
			others = append(others, ip.IP.String())
		}
	}
	var wg sync.WaitGroup
	for _, host := range others {
		addr := net.JoinHostPort(host, strconv.Itoa(info.Port))
		wg.Go(func() { // a refused dial can take the whole timeout, so try them all at once
			if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
				c.Close()
				t.Errorf("the engine answers on %s; it must listen on 127.0.0.1 only", addr)
			}
		})
	}
	wg.Wait()
	t.Logf("checked %v", others)
}

// Only one engine runs per data folder: a second Run returns ErrAlreadyRunning at once and leaves
// api.json alone. Once the first stops, the lock is free again.
func TestOneEnginePerFolder(t *testing.T) {
	dir := t.TempDir()
	first := startRun(t, dir, 0)
	info := first.listening(t)
	before, _ := os.ReadFile(filepath.Join(dir, InfoFile))

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second) // ends a second engine that wrongly starts
	defer cancel()
	err := Run(ctx, RunConfig{Dir: dir, Version: "test", Scheduler: quick, Log: io.Discard})
	if !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second Run: %v, want ErrAlreadyRunning", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("the second Run took %v", time.Since(start))
	}
	if after, _ := os.ReadFile(filepath.Join(dir, InfoFile)); string(after) != string(before) {
		t.Fatalf("the second Run changed api.json:\n%s\n%s", before, after)
	}
	if resp := get(t, info, "/v1/health"); resp.StatusCode != 200 {
		t.Fatal("the first engine stopped answering")
	}

	if err := first.close(t); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	stopped, err := ReadInfo(dir)
	if err != nil || stopped.Port != 0 || stopped.Token != info.Token {
		t.Fatalf("after a clean stop api.json = %+v, %v; want port 0 and the same token", stopped, err)
	}
	second := startRun(t, dir, 0)
	if again := second.listening(t); again.Token != info.Token {
		t.Fatal("the token changed on restart; it is created on the first run only")
	}
}

// A port that is taken fails the run, and api.json is never written for it.
func TestTakenPortWritesNoAPIFile(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dir := t.TempDir()
	err = Run(context.Background(), RunConfig{Dir: dir, Port: ln.Addr().(*net.TCPAddr).Port, Version: "test", Scheduler: quick, Log: io.Discard})
	if err == nil {
		t.Fatal("Run on a taken port succeeded")
	}
	if _, err := os.Stat(filepath.Join(dir, InfoFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("api.json exists after a failed start: %v", err)
	}
}

// A damaged api.json gets a new token rather than stopping the engine.
func TestBadAPIFileGetsANewToken(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, InfoFile), []byte(`{"token":"short"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	info := startRun(t, dir, 0).listening(t)
	if len(info.Token) != 64 {
		t.Fatalf("token = %q", info.Token)
	}
}

// An open event stream doesn't hold up a clean stop.
func TestStopWithAnOpenStream(t *testing.T) {
	r := startRun(t, t.TempDir(), 0)
	info := r.listening(t)
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/v1/events", info.Port), nil)
	req.Header.Set("Authorization", "Bearer "+info.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("events: %v %v", resp, err)
	}
	defer resp.Body.Close()
	start := time.Now()
	if err := r.close(t); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("stopping took %v with a stream open", d)
	}
}

// POST /shutdown (the desktop app's Exit) stops Run cleanly, as Ctrl+C would: it replies 202, Run
// returns nil and api.json says port 0. Without the token it is refused and the engine keeps running.
func TestShutdownThroughTheAPI(t *testing.T) {
	r := startRun(t, t.TempDir(), 0)
	info := r.listening(t)
	post := func(token string) int {
		req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/v1/shutdown", info.Port), nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := post(""); code != http.StatusUnauthorized {
		t.Fatalf("shutdown without the token: %d, want 401", code)
	}
	if code := post(strings.Repeat("0", 64)); code != http.StatusUnauthorized {
		t.Fatalf("shutdown with a wrong token: %d, want 401", code)
	}
	if resp := get(t, info, "/v1/health"); resp.StatusCode != 200 {
		t.Fatalf("the engine stopped after a refused shutdown: health %d", resp.StatusCode)
	}

	if code := post(info.Token); code != http.StatusAccepted {
		t.Fatalf("shutdown: %d, want 202", code)
	}
	select {
	case err := <-r.done:
		r.done = nil
		if err != nil {
			t.Fatalf("Run returned %v after a shutdown", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run kept running after POST /shutdown")
	}
	if after, err := ReadInfo(r.dir); err != nil || after.Port != 0 || after.Token != info.Token {
		t.Fatalf("api.json after the shutdown = %+v, %v; want port 0 and the same token", after, err)
	}
}

// A server that wasn't given a way to stop says so instead of pretending.
func TestShutdownWithoutRunIsNotSupported(t *testing.T) {
	e := newEnv(t, 1)
	w := e.do("POST", "/v1/shutdown", nil)
	if w.Code != http.StatusNotImplemented || decode[errorReply](t, w).Error.Code != "not_supported" {
		t.Fatalf("shutdown: %d %s", w.Code, w.Body.String())
	}
	if w := e.do("GET", "/v1/shutdown", nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /shutdown: %d, want 405", w.Code)
	}
}
