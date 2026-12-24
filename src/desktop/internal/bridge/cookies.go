// SPDX-License-Identifier: GPL-3.0-or-later

package bridge

import (
	"cmp"
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"time"
)

// provide is the bridge's relay half (spec contracts 2 and 8): it long-polls the engine's
// /bridge/poll, forwards each request to the extension as a cookie-request or resolve-request, and
// bridgeReply posts the extension's answers to /bridge/reply. While it polls, the engine counts
// the browser as connected. Like the event stream, only its first connection may start the engine.
//
// Cookie values and media addresses pass through in memory: the log names the host asked about
// and a resolve's status, never the cookies or a URL's path and query.
func (r *Relay) provide(ctx context.Context, w *Writer) {
	start := true
	// An engine that isn't running fails the same way every Retry, for hours: each error is logged once, and the end of it.
	lastError, failures := "", 0
	for ctx.Err() == nil {
		eng, err := r.engine(start)
		start = false
		if err == nil {
			err = r.pollOnce(ctx, w, eng)
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if failures++; err.Error() != lastError {
				r.Log.Warn("cookie poll", "error", err)
				lastError = err.Error()
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(r.Retry):
			}
		} else if failures > 0 {
			r.Log.Info("cookie poll works again", "failures", failures)
			lastError, failures = "", 0
		}
	}
}

func (r *Relay) pollOnce(ctx context.Context, w *Writer, eng Engine) error {
	status, _, data, err := eng.SendRaw(ctx, "POST", "/bridge/poll", []byte("{}"))
	if err != nil {
		r.forget(eng)
		return err
	}
	var reply struct {
		Requests []struct {
			ID    string `json:"id"`
			Kind  string `json:"kind"`
			URL   string `json:"url"`
			Click bool   `json:"click"`
		} `json:"requests"`
	}
	if status != 200 || json.Unmarshal(data, &reply) != nil {
		return &pollError{status}
	}
	for _, q := range reply.Requests {
		if q.Kind == "cancel" {
			r.cancelResolve(w, q.ID)
			continue
		}
		msgType, ok := requestTypes[q.Kind]
		if !ok || q.ID == "" {
			continue // a kind this relay doesn't know; the engine times it out
		}
		r.mu.Lock()
		if r.asked == nil {
			r.asked = map[string]string{}
		}
		r.asked[q.ID] = q.Kind
		r.mu.Unlock()
		r.Log.Info(labels[q.Kind]+" request", "host", hostOf(q.URL))
		msg := map[string]any{"type": msgType, "id": q.ID, "url": q.URL}
		if q.Kind == "resolve" && q.Click {
			msg["click"] = true // the batch allows one poster click (T18d)
		}
		r.send(w, msg)
	}
	return nil
}

// cancelResolve tells the extension the engine stopped waiting for a resolve (T18c), so it closes the
// tab. Only for a resolve this relay forwarded and that is still open; its answer would now be refused.
func (r *Relay) cancelResolve(w *Writer, id string) {
	r.mu.Lock()
	known := id != "" && r.asked[id] == "resolve"
	if known {
		delete(r.asked, id)
	}
	r.mu.Unlock()
	if !known {
		return // answered meanwhile, or never ours
	}
	r.Log.Info("resolve cancel")
	r.send(w, map[string]any{"type": "resolve-cancel", "id": id})
}

// requestTypes maps the engine's request kinds to the messages the extension gets.
var requestTypes = map[string]string{"cookies": "cookie-request", "resolve": "resolve-request", "token": "token-request"}

// labels name the kinds in the log and in errors.
var labels = map[string]string{"cookies": "cookie", "resolve": "resolve", "token": "token"}

// replyKinds maps the extension's answers back to the kind they answer.
var replyKinds = map[string]string{"cookie-reply": "cookies", "resolve-reply": "resolve", "token-reply": "token"}

type pollError struct{ status int }

func (e *pollError) Error() string { return "the engine answered " + strconv.Itoa(e.status) }

// bridgeReply posts one answer. Only to a request this relay forwarded, of the same kind, once; a
// resolve's "needs-you" comes before its final answer, so it keeps the request open.
func (r *Relay) bridgeReply(ctx context.Context, w *Writer, req request) {
	var id string
	if json.Unmarshal(req.ID, &id) != nil {
		id = ""
	}
	kind := replyKinds[req.Type]
	r.mu.Lock()
	known := id != "" && r.asked[id] == kind
	if known && !(kind == "resolve" && req.Status == "needs-you") {
		delete(r.asked, id)
	}
	r.mu.Unlock()
	if !known {
		r.fail(w, req.ID, "unknown_request", "no "+cmp.Or(labels[kind], "such")+" request with that id is waiting")
		return
	}
	var answer any = struct {
		ID     string `json:"id"`
		Cookie string `json:"cookie"`
		Error  string `json:"error,omitempty"`
	}{id, req.Cookie, req.Error}
	if kind == "token" { // the value passes through, never logged (spec v2 contract 11)
		answer = struct {
			ID    string `json:"id"`
			Token string `json:"token"`
			Error string `json:"error,omitempty"`
		}{id, req.Token, req.Error}
	}
	if kind == "resolve" {
		r.Log.Info("resolve reply", "status", req.Status)
		answer = struct {
			ID     string          `json:"id"`
			Status string          `json:"status"`
			Media  json.RawMessage `json:"media,omitempty"`
		}{id, req.Status, req.Media}
	}
	body, _ := json.Marshal(map[string]any{"replies": []any{answer}})
	eng, err := r.engine(false)
	if err == nil {
		var status int
		status, _, _, err = eng.SendRaw(ctx, "POST", "/bridge/reply", body)
		if err == nil && status != 204 {
			err = &pollError{status}
		}
	}
	clear(body)
	if err != nil {
		r.Log.Warn(labels[kind]+" reply", "error", err) // the engine times the request out
	}
}

// hostOf is the URL's host, for logs: signed URLs carry secrets in the path and query.
func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Host
	}
	return "?"
}
