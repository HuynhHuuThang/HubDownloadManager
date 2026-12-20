// SPDX-License-Identifier: GPL-3.0-or-later

package client

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

func TestReadSSE(t *testing.T) {
	stream := ": ping\n\n" +
		"event: browser\ndata: {\"connected\":false}\n\n" +
		"event: job\ndata: {\"id\":\"a\"}\n\n" +
		"data: one\ndata: two\n\n" + // no name, two data lines
		"event: batch\n" + // cut off before the blank line: never delivered
		"data: {\"id\":\"b\"}\n"
	var got []string
	err := readSSE(strings.NewReader(stream), func(ev Event) error {
		got = append(got, ev.Name+"="+string(ev.Data))
		return nil
	})
	if !errors.Is(err, ErrStreamClosed) {
		t.Fatalf("end of stream: %v, want ErrStreamClosed", err)
	}
	want := []string{`browser={"connected":false}`, `job={"id":"a"}`, "message=one\ntwo"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("events %q, want %q", got, want)
	}

	stop := errors.New("enough")
	err = readSSE(strings.NewReader(stream), func(Event) error { return stop })
	if !errors.Is(err, stop) {
		t.Fatalf("fn's error: %v, want it back", err)
	}
}

// Events against a real engine: the stream opens with the browser state, then carries a new
// batch's job states, and ends with ctx.
func TestEventsFromTheEngine(t *testing.T) {
	dir := t.TempDir()
	engine(t, dir)
	c, err := Connect(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := testserver.New()
	defer srv.Close()
	url := srv.Handle("/v/a.bin", &testserver.File{Content: testserver.Bytes(64 << 10)})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	first := make(chan string, 1)
	done := make(chan struct{})
	errc := make(chan error, 1)
	go func() {
		errc <- c.Events(ctx, func(ev Event) error {
			select {
			case first <- ev.Name:
			default:
			}
			var j struct{ State string }
			if ev.Name == "job" && json.Unmarshal(ev.Data, &j) == nil && j.State == "done" {
				close(done)
				cancel()
			}
			return nil
		})
	}()
	if name := <-first; name != "browser" {
		t.Fatalf("first event %q, want browser", name)
	}
	list := `{"items":[{"url":"` + url + `"}]}`
	if _, err := c.AddBatch(AddRequest{List: json.RawMessage(list), Settings: json.RawMessage(`{"folder":` + quote(t.TempDir()) + `}`)}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("no `done` job event")
	}
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("Events ended with %v, want context.Canceled", err)
	}
}

// SendRaw returns error replies as they are, and an error only when there was no reply.
func TestRaw(t *testing.T) {
	dir := t.TempDir()
	engine(t, dir)
	c, err := Connect(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	status, ctype, data, err := c.SendRaw(ctx, "GET", "/batches", nil)
	if err != nil || status != 200 || !strings.HasPrefix(ctype, "application/json") || string(data) != "[]\n" && string(data) != "[]" {
		t.Fatalf("GET /batches: %d %q %q %v", status, ctype, data, err)
	}
	status, _, data, err = c.SendRaw(ctx, "POST", "/batches", []byte(`{"list":{"items":[]}}`))
	if err != nil || status != 400 || !strings.Contains(string(data), `"invalid_list"`) {
		t.Fatalf("bad list: %d %q %v, want the 400 reply itself", status, data, err)
	}

	c.base = "http://127.0.0.1:1/v1" // nothing listens on port 1
	if _, _, _, err = c.SendRaw(ctx, "GET", "/batches", nil); err == nil || strings.Contains(err.Error(), "/v1/batches") {
		t.Fatalf("no engine: %v, want an error without Go's `Get \"<url>\"` in front", err)
	}
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// EventsFrom calls open once the engine accepted the subscription, before any event: the moment
// to load what the events then change.
func TestEventsFromOpens(t *testing.T) {
	dir := t.TempDir()
	engine(t, dir)
	c, err := Connect(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var order []string
	err = c.EventsFrom(ctx, func() { order = append(order, "open") }, func(ev Event) error {
		order = append(order, ev.Name)
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || len(order) != 2 || order[0] != "open" || order[1] != "browser" {
		t.Fatalf("EventsFrom: %v, order %q; want open, then the browser event", err, order)
	}
}
