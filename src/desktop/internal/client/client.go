// SPDX-License-Identifier: GPL-3.0-or-later

// Package client talks to a running engine over its API (spec contract 4), and starts one when
// none is running (docs/design/engine_lifetime.md). The CLI uses it; the Chrome relay (T15) will too.
package client

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/api"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/logbook"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/pages"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// ErrNotRunning: no engine answers for this data folder.
var ErrNotRunning = errors.New("the engine isn't running")

// Client is a connection to one engine. It is safe for concurrent use.
type Client struct {
	base  string // http://127.0.0.1:<port>/v1
	token string
	http  *http.Client
	Info  api.Info
}

// newHTTP never uses a proxy: the token must only ever go to 127.0.0.1.
func newHTTP(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: &http.Transport{Proxy: nil}}
}

// Connect finds the engine through dir's api.json. Before trusting the port with the token, it
// asks /health to prove the engine knows the token (an HMAC of a random nonce). A crashed
// engine leaves its old port in api.json, and by now something else may be listening there.
func Connect(dir string) (*Client, error) {
	info, err := api.ReadInfo(dir)
	if err != nil || info.Port == 0 {
		return nil, ErrNotRunning
	}
	nonce := make([]byte, 16)
	rand.Read(nonce)
	n := hex.EncodeToString(nonce)
	base := fmt.Sprintf("http://127.0.0.1:%d/v1", info.Port)
	resp, err := newHTTP(3 * time.Second).Get(base + "/health?nonce=" + n)
	if err != nil {
		return nil, ErrNotRunning // nothing listens there
	}
	defer resp.Body.Close()
	var health struct {
		Proof string `json:"proof"`
	}
	json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&health)
	if !hmac.Equal([]byte(health.Proof), []byte(api.HealthProof(info.Token, n))) {
		return nil, fmt.Errorf("%w: port %d answers, but isn't this engine", ErrNotRunning, info.Port)
	}
	return &Client{base: base, token: info.Token, http: newHTTP(0), Info: info}, nil
}

// Ensure connects, starting the engine with start when it isn't running, and waits up to wait
// for it to answer. started says whether this call started it. Another client may start an
// engine at the same moment; only one wins the data folder (the other exits quietly), and
// either way api.json leads to the winner.
func Ensure(dir string, start func() error, wait time.Duration) (c *Client, started bool, err error) {
	if c, err = Connect(dir); err == nil || !errors.Is(err, ErrNotRunning) {
		return c, false, err
	}
	if err := start(); err != nil {
		return nil, false, fmt.Errorf("start the engine: %w", err)
	}
	deadline := time.Now().Add(wait)
	for {
		if c, err = Connect(dir); err == nil {
			return c, true, nil
		}
		if time.Now().After(deadline) {
			return nil, false, fmt.Errorf("the engine didn't start within %v (%v)", wait, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// APIError is an error reply (contract 4).
type APIError struct {
	Status  int
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Details []json.RawMessage `json:"details"`
}

func (e *APIError) Error() string { return e.Message }

// Problems decodes Details as list problems (POST /batches errors).
func (e *APIError) Problems() []listformat.Problem {
	var out []listformat.Problem
	for _, raw := range e.Details {
		var p listformat.Problem
		if json.Unmarshal(raw, &p) == nil && p.Message != "" {
			out = append(out, p)
		}
	}
	return out
}

// do sends one request. A non-nil body is sent as JSON, a []byte as it is (a file the engine
// checks itself); a 2xx reply is decoded into out (when it is a pointer) or copied into it (when
// it is a *[]byte).
func (c *Client) do(method, path string, body, out any) error {
	var r io.Reader
	if raw, ok := body.([]byte); ok {
		r = bytes.NewReader(raw)
	} else if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, c.base+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("the engine stopped answering: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return apiError(resp, data)
	}
	switch o := out.(type) {
	case nil:
		return nil
	case *[]byte:
		*o = data
		return nil
	default:
		return json.Unmarshal(data, out)
	}
}

// apiError decodes an error reply.
func apiError(resp *http.Response, data []byte) *APIError {
	var e struct {
		Error APIError `json:"error"`
	}
	if json.Unmarshal(data, &e) != nil || e.Error.Code == "" {
		return &APIError{Status: resp.StatusCode, Code: "unknown", Message: resp.Status}
	}
	e.Error.Status = resp.StatusCode
	return &e.Error
}

// maxRaw caps a reply Raw reads. The largest replies are reports and job lists of big batches.
const maxRaw = 256 << 20

// SendRaw sends one request as it is and returns the reply as it is, error statuses included: the
// relay passes the extension's API calls through this. path is below /v1 ("/batches?x=y"). err
// is set only when no reply came, so the caller can't know whether the engine acted on it.
func (c *Client) SendRaw(ctx context.Context, method, path string, body []byte) (status int, contentType string, data []byte, err error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, r)
	if err != nil {
		return 0, "", nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, "", nil, fmt.Errorf("the engine stopped answering: %w", withoutURL(err))
	}
	defer resp.Body.Close()
	data, err = io.ReadAll(io.LimitReader(resp.Body, maxRaw+1))
	if err == nil && len(data) > maxRaw {
		err = fmt.Errorf("the engine's reply is over %d MiB", maxRaw>>20)
	}
	if err != nil {
		return 0, "", nil, err
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), data, nil
}

// withoutURL drops the method and URL Go's client puts in front of its errors: the relay shows
// the message to the extension, where "connection refused" says it better.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// AddRequest is POST /batches. List is the list file's JSON as is: the engine checks it.
type AddRequest struct {
	List     json.RawMessage `json:"list"`
	Settings json.RawMessage `json:"settings,omitempty"`
	Name     string          `json:"name,omitempty"`
}

type AddReply struct {
	BatchID  string               `json:"batchId"`
	JobIDs   []string             `json:"jobIds"`
	Warnings []listformat.Problem `json:"warnings"`
}

func (c *Client) AddBatch(req AddRequest) (AddReply, error) {
	var out AddReply
	err := c.do("POST", "/batches", req, &out)
	return out, err
}

func (c *Client) Batches() ([]scheduler.Summary, error) {
	var out []scheduler.Summary
	err := c.do("GET", "/batches", nil, &out)
	return out, err
}

func (c *Client) Batch(id string) (scheduler.Summary, error) {
	var out scheduler.Summary
	err := c.do("GET", "/batches/"+url.PathEscape(id), nil, &out)
	return out, err
}

// Jobs lists a batch's jobs, or every job when batchID is empty.
func (c *Client) Jobs(batchID string) ([]store.JobRecord, error) {
	var out []store.JobRecord
	err := c.do("GET", "/jobs?batch="+url.QueryEscape(batchID), nil, &out)
	return out, err
}

// Act applies pause, resume, cancel or retry to id, a batch or a job (ids never clash), and says
// which it was.
func (c *Client) Act(id, action string) (kind string, err error) {
	path := "/" + url.PathEscape(id) + "/" + url.PathEscape(action)
	err = c.do("POST", "/batches"+path, nil, nil)
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound && ae.Code == "not_found" {
		if err = c.do("POST", "/jobs"+path, nil, nil); err == nil {
			return "job", nil
		}
		return "", err
	}
	return "batch", err
}

// Action is POST /{kind}s/{id}/{action}, for a caller that knows what id is: kind "job" (pause,
// resume, cancel, retry, reveal, open, trash or open-site) or "batch" (pause, resume, cancel or retry).
func (c *Client) Action(kind, id, action string) error {
	base, ok := map[string]string{"job": "/jobs/", "batch": "/batches/"}[kind]
	if !ok {
		return fmt.Errorf("unknown kind %q", kind)
	}
	return c.do("POST", base+url.PathEscape(id)+"/"+url.PathEscape(action), nil, nil)
}

// Job is one job's record.
func (c *Client) Job(id string) (store.JobRecord, error) {
	var out store.JobRecord
	err := c.do("GET", "/jobs/"+url.PathEscape(id), nil, &out)
	return out, err
}

// ForgetJob is DELETE /jobs/{id}: a running job is stopped and its unfinished bytes are deleted; a
// finished file stays where it is.
func (c *Client) ForgetJob(id string) error {
	return c.do("DELETE", "/jobs/"+url.PathEscape(id), nil, nil)
}

// ForgetBatch is DELETE /batches/{id}: the engine forgets the batch and its jobs. Files that
// were downloaded stay where they are.
func (c *Client) ForgetBatch(id string) error {
	return c.do("DELETE", "/batches/"+url.PathEscape(id), nil, nil)
}

// Health is what GET /health says besides the version: whether a browser is connected (a relay
// is polling), and whether ffmpeg was found.
type Health struct {
	Version          string `json:"version"`
	BrowserConnected bool   `json:"browserConnected"`
	FFmpeg           struct {
		Found   bool   `json:"found"`
		Version string `json:"version,omitempty"`
	} `json:"ffmpeg"`
}

// Health asks GET /health.
func (c *Client) Health() (Health, error) {
	var out Health
	err := c.do("GET", "/health", nil, &out)
	return out, err
}

// Shutdown asks the engine to stop cleanly. It returns once the engine has accepted; the engine
// then saves its downloads' progress and exits within a few seconds.
func (c *Client) Shutdown() error {
	return c.do("POST", "/shutdown", nil, nil)
}

// ShowPage asks the engine to open the desktop app's window on page ("downloads" or "review"),
// starting the app when none is connected: "connected" or "started".
func (c *Client) ShowPage(page string) (string, error) {
	var out struct {
		App string `json:"app"`
	}
	err := c.do("POST", "/ui/show", map[string]string{"page": page}, &out)
	return out.App, err
}

// PagesSettings is GET /pages/settings: the Pagination Controller's settings (spec contract 15.5).
func (c *Client) PagesSettings() (PagesSettings, error) {
	var out PagesSettings
	err := c.do("GET", "/pages/settings", nil, &out)
	return out, err
}

// ChangePagesSettings changes the Pagination Controller's settings named in changes ("allowed",
// "settleS"). Bad values come back as an *APIError naming each field.
func (c *Client) ChangePagesSettings(changes map[string]any) (PagesSettings, error) {
	var out PagesSettings
	err := c.do("PUT", "/pages/settings", changes, &out)
	return out, err
}

// PagesActivity is GET /pages/activity: the receiver's recent messages, oldest first.
func (c *Client) PagesActivity() ([]pages.Note, error) {
	var out []pages.Note
	err := c.do("GET", "/pages/activity", nil, &out)
	return out, err
}

// ClearPagesActivity is DELETE /pages/activity.
func (c *Client) ClearPagesActivity() error {
	return c.do("DELETE", "/pages/activity", nil, nil)
}

// PagesSettings is GET /pages/settings' answer: the settings, whether they were ever saved, and
// the extension IDs the relay is installed for.
type PagesSettings struct {
	pages.Settings
	Saved     bool     `json:"saved"`
	Receivers []string `json:"receivers"`
}

// Settings returns the engine's global settings.
func (c *Client) Settings() (store.Settings, error) {
	var out store.Settings
	err := c.do("GET", "/settings", nil, &out)
	return out, err
}

// ChangeSettings changes only the settings named in changes (their JSON names) and returns the
// settings now in force. Out-of-range values come back as an *APIError naming each field.
func (c *Client) ChangeSettings(changes map[string]any) (store.Settings, error) {
	var out store.Settings
	err := c.do("PUT", "/settings", changes, &out)
	return out, err
}

// Log returns the review log (GET /log), in the order it was logged.
func (c *Client) Log() ([]logbook.Entry, error) {
	var out []logbook.Entry
	err := c.do("GET", "/log", nil, &out)
	return out, err
}

// EditLog is PATCH /log/{id}: changes holds "fileName", "folder" or both; "" clears one. A value
// the engine refuses comes back as an *APIError naming the problem.
func (c *Client) EditLog(id string, changes map[string]string) (logbook.Entry, error) {
	var out logbook.Entry
	err := c.do("PATCH", "/log/"+url.PathEscape(id), changes, &out)
	return out, err
}

// DeleteLog is DELETE /log/{id}.
func (c *Client) DeleteLog(id string) error {
	return c.do("DELETE", "/log/"+url.PathEscape(id), nil, nil)
}

// ClearLog is DELETE /log: every entry goes.
func (c *Client) ClearLog() error {
	return c.do("DELETE", "/log", nil, nil)
}

// ImportReply is what POST /log/import did.
type ImportReply struct {
	Added              int                  `json:"added"`
	Already            int                  `json:"already"`            // in the log before
	CredentialsLeftOut int                  `json:"credentialsLeftOut"` // items whose cookies were left out
	Warnings           []listformat.Problem `json:"warnings"`
}

// ImportLog is POST /log/import with a list file as it is. A list the engine refuses is an
// *APIError whose Problems name every error.
func (c *Client) ImportLog(list []byte) (ImportReply, error) {
	var out ImportReply
	err := c.do("POST", "/log/import", list, &out)
	return out, err
}

// ExportReply is POST /log/export's answer: the list file, and the entries whose token nobody has
// any more (exported without it).
type ExportReply struct {
	Count     int      `json:"count"`
	Text      string   `json:"text"`
	Recapture []string `json:"recapture"`
}

// ExportLog is POST /log/export: the entries ids as a list file, with their credentials only when
// withCredentials is set.
func (c *Client) ExportLog(ids []string, withCredentials bool) (ExportReply, error) {
	var out ExportReply
	err := c.do("POST", "/log/export", map[string]any{"ids": ids, "withCredentials": withCredentials}, &out)
	return out, err
}

// LogDownloadReply is POST /log/download's answer: the new batch, as POST /batches says it, and the
// entries whose token nobody has any more (they download without it).
type LogDownloadReply struct {
	AddReply
	Recapture []string `json:"recapture"`
}

// DownloadLog is POST /log/download: the entries ids as a new batch, with these settings.
func (c *Client) DownloadLog(ids []string, settings json.RawMessage, name string) (LogDownloadReply, error) {
	var out LogDownloadReply
	body := map[string]any{"ids": ids, "name": name}
	if len(settings) > 0 {
		body["settings"] = settings
	}
	err := c.do("POST", "/log/download", body, &out)
	return out, err
}

// Report returns a batch report: "json" or "csv".
func (c *Client) Report(batchID, format string) ([]byte, error) {
	var out []byte
	err := c.do("GET", "/batches/"+url.PathEscape(batchID)+"/report?format="+url.QueryEscape(format), nil, &out)
	return out, err
}
