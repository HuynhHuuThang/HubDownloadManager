// SPDX-License-Identifier: GPL-3.0-or-later

package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// Event is one Server-Sent Event of GET /v1/events (spec, details settled in T12).
type Event struct {
	Name string          // job, batch, browser, overflow
	Data json.RawMessage // one JSON value
}

// ErrStreamClosed: the engine ended the event stream (it stopped, or the client fell behind and
// got `overflow`). Reconnect and reload.
var ErrStreamClosed = errors.New("the engine closed the event stream")

// maxEventLine caps one SSE line. The engine's largest event is a batch summary, far below this.
const maxEventLine = 4 << 20

// Events streams the engine's events into fn until ctx ends, the stream ends, or fn returns an
// error, and says which: ctx.Err(), ErrStreamClosed (or a read error), or fn's error.
func (c *Client) Events(ctx context.Context, fn func(Event) error) error {
	return c.EventsFrom(ctx, nil, fn)
}

// EventsFrom is Events with open, called once the engine has accepted the subscription and
// before the first event: from then on no event is missed, so it is the moment to load what the
// events will change (contract 4: subscribe first, then load).
func (c *Client) EventsFrom(ctx context.Context, open func(), fn func(Event) error) error {
	return c.EventsAs(ctx, "", open, fn)
}

// EventsAs is EventsFrom for a named client: "app" is the desktop app, which POST /ui/show
// reaches with `show` events (spec v2 contract 12).
func (c *Client) EventsAs(ctx context.Context, name string, open func(), fn func(Event) error) error {
	path := "/events"
	if name != "" {
		path += "?client=" + url.QueryEscape(name)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", c.base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("the engine stopped answering: %w", withoutURL(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		return apiError(resp, data)
	}
	if open != nil {
		open()
	}
	err = readSSE(resp.Body, fn)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// readSSE parses the stream: `event:` and `data:` lines, a blank line ends an event, and lines
// starting with ':' are comments (the engine's keep-alive pings). Several data lines are joined
// with newlines, as the SSE standard says; the engine sends one.
func readSSE(r io.Reader, fn func(Event) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), maxEventLine)
	var ev Event
	var data []byte
	for sc.Scan() {
		line := sc.Bytes()
		switch {
		case len(line) == 0:
			if ev.Name != "" || data != nil {
				if ev.Name == "" {
					ev.Name = "message" // the standard's default
				}
				ev.Data = data
				if err := fn(ev); err != nil {
					return err
				}
			}
			ev, data = Event{}, nil
		case line[0] == ':':
		default:
			field, value, _ := bytes.Cut(line, []byte(":"))
			value = bytes.TrimPrefix(value, []byte(" "))
			switch string(field) {
			case "event":
				ev.Name = string(value)
			case "data":
				if data != nil {
					data = append(data, '\n')
				}
				data = append(data, value...) // a copy: appending to nil allocates, and the scanner reuses its buffer
			}
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return ErrStreamClosed
}
