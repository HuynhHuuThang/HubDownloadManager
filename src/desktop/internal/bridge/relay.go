// SPDX-License-Identifier: GPL-3.0-or-later

package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
)

// Engine is what the relay needs from the engine: *client.Client, or a fake in tests.
type Engine interface {
	SendRaw(ctx context.Context, method, path string, body []byte) (status int, contentType string, data []byte, err error)
	Events(ctx context.Context, fn func(client.Event) error) error
}

// Relay is `hubdl native-host`. Chrome starts it when the extension calls connectNative and
// talks to it over stdin and stdout; the relay talks to the engine over the API with the token,
// which the extension never sees (spec assumption 3). Messages, both ways, are JSON objects with
// a "type" (docs/design/relay_protocol.md):
//
//	→ {id, type:"hello"}                        ← {id, type:"hello", relay, engine: <GET /health>}
//	→ {id, type:"api", method, path, body?}     ← {id, type:"reply", status, contentType, body | text}
//	                                              (or reply-part messages, then a reply with parts: n)
//	→ {id, type:"subscribe"}                    ← {id, type:"subscribed"}, then {type:"engine", connected}
//	                                              and {type:"event", event, data} as they come
//	→ {id, type:"provide"}                      ← {id, type:"providing"}, then {type:"cookie-request", id, url}
//	→ {type:"cookie-reply", id, cookie, error?}   (answered to the engine, nothing back)
//	                                            ← {type:"resolve-request", id, url}  (also after provide)
//	→ {type:"resolve-reply", id, status, media?}  (answered to the engine, nothing back; "needs-you"
//	                                               comes before the final answer)
//	                                            ← {id?, type:"error", error: {code, message}}
type Relay struct {
	Version string
	// Connect finds the engine. start says whether it may start one: requests may, but the event
	// stream reconnecting after the engine went away may not (the user may have stopped it).
	Connect    func(start bool) (Engine, error)
	Log        *slog.Logger
	Retry      time.Duration // between event stream reconnects; 2 s when zero
	MaxMessage int           // the largest message accepted from Chrome; MaxIn when zero
	Origin     string        // the extension, as Chrome names it on the command line; only logged

	mu         sync.Mutex
	eng        Engine // the engine last connected to; nil after it stopped answering
	subscribed bool
	providing  bool
	asked      map[string]string // id → kind ("cookies", "resolve") of requests forwarded to the extension, not answered yet
}

const (
	maxInFlight = 8         // requests handled at once; more wait their turn
	partSize    = 128 << 10 // a reply part: JSON escaping makes it at most 6× bigger, still under 1 MB
)

type request struct {
	ID     json.RawMessage `json:"id"` // echoed as it came: a number or a string
	Type   string          `json:"type"`
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   json.RawMessage `json:"body"`
	Cookie string          `json:"cookie"` // cookie-reply
	Token  string          `json:"token"`  // token-reply
	Error  string          `json:"error"`  // cookie-reply, token-reply
	Status string          `json:"status"` // resolve-reply
	Media  json.RawMessage `json:"media"`  // resolve-reply: passed on as it came
}

type reply struct {
	ID          json.RawMessage `json:"id,omitempty"`
	Type        string          `json:"type"`
	Status      int             `json:"status"`
	ContentType string          `json:"contentType"`
	Body        json.RawMessage `json:"body,omitempty"`
	Text        *string         `json:"text,omitempty"`
	Parts       int             `json:"parts,omitempty"`
}

type part struct {
	ID   json.RawMessage `json:"id"`
	Type string          `json:"type"`
	Text string          `json:"text"`
}

type errorReply struct {
	ID    json.RawMessage `json:"id,omitempty"`
	Type  string          `json:"type"`
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// Run relays until Chrome closes stdin (it returns nil then) or reading fails.
func (r *Relay) Run(ctx context.Context, in io.Reader, out io.Writer) error {
	if r.Retry == 0 {
		r.Retry = 2 * time.Second
	}
	if r.MaxMessage == 0 {
		r.MaxMessage = MaxIn
	}
	ctx, cancel := context.WithCancel(ctx)
	w := NewWriter(out)
	var wg sync.WaitGroup
	sem := make(chan struct{}, maxInFlight)
	r.Log.Info("relay started", "version", r.Version, "origin", r.Origin)

	var err error
	for {
		var msg []byte
		if msg, err = ReadMessage(in, r.MaxMessage); errors.Is(err, ErrTooLarge) {
			r.fail(w, nil, "too_large", err.Error())
			continue
		} else if err != nil {
			break
		}
		var req request
		if json.Unmarshal(msg, &req) != nil {
			r.fail(w, nil, "bad_message", "a message must be a JSON object")
			continue
		}
		switch req.Type {
		case "api", "hello":
			sem <- struct{}{}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				if req.Type == "hello" {
					r.hello(ctx, w, req)
				} else {
					r.api(ctx, w, req)
				}
			}()
		case "subscribe":
			r.send(w, map[string]any{"id": req.ID, "type": "subscribed"})
			if !r.subscribed { // one stream per relay, however often the extension asks
				r.subscribed = true
				wg.Add(1)
				go func() {
					defer wg.Done()
					r.forwardEvents(ctx, w)
				}()
			}
		case "provide":
			r.send(w, map[string]any{"id": req.ID, "type": "providing"})
			if !r.providing {
				r.providing = true
				wg.Add(1)
				go func() {
					defer wg.Done()
					r.provide(ctx, w)
				}()
			}
		case "cookie-reply", "resolve-reply", "token-reply":
			sem <- struct{}{}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				r.bridgeReply(ctx, w, req)
			}()
		default:
			r.fail(w, req.ID, "unknown_type", fmt.Sprintf("unknown message type %q", req.Type))
		}
	}
	cancel()
	wg.Wait()
	if err == io.EOF {
		r.Log.Info("Chrome closed the connection")
		return nil
	}
	r.Log.Error("reading from Chrome", "error", err)
	return err
}

// engine returns the engine, connecting (and with start, starting it) when there is none yet.
func (r *Relay) engine(start bool) (Engine, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.eng != nil {
		return r.eng, nil
	}
	eng, err := r.Connect(start)
	if err != nil {
		return nil, err
	}
	r.eng = eng
	return eng, nil
}

// forget drops eng after it stopped answering, so the next request looks for the engine again.
func (r *Relay) forget(eng Engine) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.eng == eng {
		r.eng = nil
	}
}

func (r *Relay) api(ctx context.Context, w *Writer, req request) {
	if err := checkRequest(req.Method, req.Path); err != nil {
		r.fail(w, req.ID, "bad_request", err.Error())
		return
	}
	logPath, _, _ := strings.Cut(req.Path, "?")
	eng, err := r.engine(true)
	if err != nil {
		r.Log.Warn("api", "method", req.Method, "path", logPath, "error", err)
		r.fail(w, req.ID, "engine_unavailable", err.Error())
		return
	}
	var body []byte
	if len(req.Body) > 0 && string(req.Body) != "null" {
		body = req.Body
	}
	began := time.Now()
	status, ctype, data, err := eng.SendRaw(ctx, req.Method, req.Path, body)
	if err != nil {
		// No reply: maybe the engine stopped. Not sent again, since it may have acted on it.
		r.forget(eng)
		r.Log.Warn("api", "method", req.Method, "path", logPath, "error", err)
		r.fail(w, req.ID, "engine_unavailable", err.Error())
		return
	}
	r.Log.Info("api", "method", req.Method, "path", logPath, "status", status, "bytes", len(data),
		"took", time.Since(began).Round(time.Millisecond))
	r.reply(w, req.ID, status, ctype, data)
}

// reply sends an API reply: inline when it fits in one message, else in parts of text that the
// extension joins (and parses when contentType is JSON).
func (r *Relay) reply(w *Writer, id json.RawMessage, status int, ctype string, data []byte) {
	msg := reply{ID: id, Type: "reply", Status: status, ContentType: ctype}
	isJSON := strings.HasPrefix(ctype, "application/json")
	switch {
	case isJSON && len(data) <= MaxOut-4096 && json.Valid(data):
		msg.Body = data
	case len(data) <= partSize && utf8.Valid(data):
		text := string(data)
		msg.Text = &text
	case !utf8.Valid(data):
		r.fail(w, id, "bad_reply", "the engine's reply isn't text")
		return
	default:
		for _, p := range splitText(data, partSize) {
			if err := w.Send(part{ID: id, Type: "reply-part", Text: p}); err != nil {
				r.Log.Warn("sending to Chrome", "error", err)
				return
			}
			msg.Parts++
		}
	}
	r.send(w, msg)
}

// splitText cuts valid UTF-8 into pieces of at most size bytes, never inside a character.
func splitText(data []byte, size int) []string {
	var out []string
	for len(data) > 0 {
		n := min(size, len(data))
		for n < len(data) && !utf8.RuneStart(data[n]) {
			n--
		}
		out = append(out, string(data[:n]))
		data = data[n:]
	}
	return out
}

func (r *Relay) hello(ctx context.Context, w *Writer, req request) {
	eng, err := r.engine(true)
	if err != nil {
		r.fail(w, req.ID, "engine_unavailable", err.Error())
		return
	}
	status, _, data, err := eng.SendRaw(ctx, "GET", "/health", nil)
	if err != nil {
		r.forget(eng)
		r.fail(w, req.ID, "engine_unavailable", err.Error())
		return
	}
	if status != 200 || !json.Valid(data) {
		r.fail(w, req.ID, "engine_unavailable", fmt.Sprintf("the engine's health check answered %d", status))
		return
	}
	r.send(w, map[string]any{"id": req.ID, "type": "hello", "relay": r.Version, "engine": json.RawMessage(data)})
}

// forwardEvents forwards the engine's events until ctx ends. When the stream ends it says the engine is
// gone, then tries again every Retry, and says when it is back: the extension then reloads its
// view, as after an `overflow`. Only the first connection may start the engine.
func (r *Relay) forwardEvents(ctx context.Context, w *Writer) {
	state := 0 // 0 not said yet, 1 connected, -1 not connected
	say := func(up bool, why error) {
		if up && state == 1 || !up && state == -1 {
			return
		}
		msg := map[string]any{"type": "engine", "connected": up}
		if state = -1; up {
			state = 1
		} else {
			msg["message"] = why.Error()
		}
		r.send(w, msg)
	}
	start := true
	for {
		eng, err := r.engine(start)
		start = false
		if err == nil {
			say(true, nil)
			err = eng.Events(ctx, func(ev client.Event) error {
				r.send(w, map[string]any{"type": "event", "event": ev.Name, "data": ev.Data})
				return nil
			})
			if ctx.Err() != nil {
				return
			}
			r.forget(eng)
			r.Log.Info("event stream ended", "error", err)
		}
		say(false, err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(r.Retry):
		}
	}
}

func (r *Relay) send(w *Writer, v any) {
	if err := w.Send(v); err != nil {
		r.Log.Warn("sending to Chrome", "error", err)
	}
}

func (r *Relay) fail(w *Writer, id json.RawMessage, code, message string) {
	e := errorReply{ID: id, Type: "error"}
	e.Error.Code, e.Error.Message = code, message
	r.send(w, e)
}

// apiRoots are the parts of the API the extension may call (spec contract 4). Not /events (that
// is `subscribe`) and not /bridge, which belongs to the relay itself (T16).
var apiRoots = map[string]bool{"health": true, "batches": true, "jobs": true, "settings": true, "log": true}

// apiPaths are single paths the extension may call besides apiRoots: POST /ui/show, the popup's
// Review log, All downloads and Settings (spec v2 contract 12, T39); the Pagination Controller's
// settings, which the receiver reads on every message, and its activity lines (spec contract 15.5).
var apiPaths = map[string]bool{"/ui/show": true, "/pages/settings": true, "/pages/activity": true}

// checkRequest accepts only a plain path below /v1 with an optional query, under apiRoots, with
// no "." or ".." parts (escaped or not), so a message can't reach anything else.
func checkRequest(method, p string) error {
	switch method {
	case "GET", "POST", "PUT", "DELETE":
	default:
		return fmt.Errorf("method %q: want GET, POST, PUT or DELETE", method)
	}
	for _, c := range []byte(p) {
		if c < 0x20 || c == 0x7f || c == '\\' || c == '#' {
			return fmt.Errorf("path %q: control characters, '\\' and '#' aren't allowed", p)
		}
	}
	raw, _, _ := strings.Cut(p, "?")
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return fmt.Errorf("path %q: want a path below /v1, like /batches", p)
	}
	clean, err := url.PathUnescape(raw)
	if err != nil || path.Clean(clean) != clean {
		return fmt.Errorf("path %q: want a plain path, without '.' or '..' parts", p)
	}
	root, _, _ := strings.Cut(clean[1:], "/")
	// Opening a downloaded file (a program would run) and deleting one are the desktop window's only:
	// nothing in Chrome asks for them, so nothing in Chrome can.
	if root == "jobs" && (strings.HasSuffix(clean, "/open") || strings.HasSuffix(clean, "/trash")) {
		return fmt.Errorf("path %q: only the HubDownload window may open or delete files", p)
	}
	if !apiRoots[root] && !apiPaths[clean] {
		return fmt.Errorf("path %q: the extension may call /health, /batches, /jobs, /settings, /log, /ui/show and /pages/settings and /pages/activity", p)
	}
	return nil
}
