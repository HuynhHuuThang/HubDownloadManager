// SPDX-License-Identifier: GPL-3.0-or-later

package scheduler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/download"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// CookieSource gives live browser cookies: api.Bridge, which asks the extension through the relay.
type CookieSource interface {
	Connected() bool
	// Cookies returns the Cookie header value the browser would send to url ("" for none).
	Cookies(ctx context.Context, url string) (string, error)
}

// ErrNeedsBrowser: the job needs cookies only a browser can give, and none is connected
// (spec contract 2).
var ErrNeedsBrowser = errors.New("needs browser cookies: open Chrome with HubDownload installed")

// ErrNoCookie ends a 401 or 403 when Chrome is connected but has no cookie for the site. Usually
// nobody has opened the site since Chrome started: a login that lasts the session dies with Chrome.
// The job's OpenSite then says which page to open there.
var ErrNoCookie = errors.New("Chrome has no cookie for this site")

// noCookieInChrome adds ErrNoCookie to a refusal, keeping the server's StatusError for the report.
func noCookieInChrome(err error) error {
	return fmt.Errorf("%w: %w", err, ErrNoCookie)
}

// needsCookies: the job failed for want of the site's cookies, which opening the site in Chrome
// gives: Chrome isn't there to ask, or has none for the site.
func needsCookies(err error) bool {
	return errors.Is(err, ErrNeedsBrowser) || errors.Is(err, ErrNoCookie)
}

// siteToOpen is the page to open in Chrome so it gets the site's cookies: the page the link was
// found on, else the file's own site. Only http and https; "" when neither is one.
func siteToOpen(item listformat.Item) string {
	if u, err := url.Parse(item.Page); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		return u.String()
	}
	if u, err := url.Parse(item.URL); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		return u.Scheme + "://" + u.Host + "/"
	}
	return ""
}

// errNoBrowser: no CookieSource, or it has no browser right now.
var errNoBrowser = errors.New("no browser is connected")

// fetch runs a job's download with its cookies, in the order of spec contract 2: the list's own
// (from the encrypted secret), else the browser's live ones, else none. A batch's `cookies`
// setting can force "browser" (live only) or "none" (no cookies at all). The list's
// Authorization header goes along in every mode.
//
// After a 401 or 403 it asks the browser again and, if that gives different cookies, tries once
// more, resuming where the first try stopped. With no browser to ask, the error says so.
func (s *Scheduler) fetch(ctx context.Context, j *job, dl *download.Downloader, req download.Request, settings store.BatchSettings, withSecret bool) (download.Result, error) {
	mode := settings.Cookies
	var sec store.Secret
	if withSecret {
		var err error
		if sec, err = s.store.LoadSecret(j.rec.ID); err != nil { // the ID never changes, so no lock
			return download.Result{}, fmt.Errorf("the credentials this job's list gave can't be read: %w", err)
		}
	}
	auth := sec.Headers["Authorization"]

	cookie, err := s.firstCookies(ctx, mode, sec.CookieHeader(time.Now()), req.URL)
	if err != nil {
		return download.Result{}, err
	}
	res, err := dl.Get(ctx, withCredentials(req, cookie, auth))
	if mode == "none" || ctx.Err() != nil || !refused(err) {
		return res, err
	}
	fresh, lerr := s.live(ctx, req.URL)
	switch {
	case lerr != nil:
		return res, fmt.Errorf("%w (%w)", ErrNeedsBrowser, err) // keeps the StatusError for the report
	case fresh == "" && cookie == "":
		return res, noCookieInChrome(err) // asking without cookies again gets the same answer
	case fresh == cookie:
		return res, err // the same cookies would get the same answer
	}

	s.mu.Lock()
	j.baseRequests, j.baseSteals = j.baseRequests+res.Requests, j.baseSteals+res.Steals
	req = s.request(j, settings) // resumes from the first try's last checkpoint
	s.mu.Unlock()
	res, err = dl.Get(ctx, withCredentials(req, fresh, auth))
	if fresh == "" && refused(err) {
		err = noCookieInChrome(err) // the list's cookie was refused, and Chrome has none
	}
	return res, err
}

// firstCookies picks the first try's Cookie header.
func (s *Scheduler) firstCookies(ctx context.Context, mode, fromList, url string) (string, error) {
	switch mode {
	case "none":
		return "", nil
	case "browser":
		c, err := s.live(ctx, url)
		switch {
		case errors.Is(err, errNoBrowser):
			return "", ErrNeedsBrowser
		case err != nil:
			return "", fmt.Errorf("%w (%v)", ErrNeedsBrowser, err)
		}
		return c, nil
	}
	if fromList != "" {
		return fromList, nil
	}
	if c, err := s.live(ctx, url); err == nil {
		return c, nil
	}
	return "", nil // auto: try without; a 401 or 403 then says what is missing
}

func (s *Scheduler) live(ctx context.Context, url string) (string, error) {
	if s.opts.Cookies == nil || !s.opts.Cookies.Connected() {
		return "", errNoBrowser
	}
	return s.opts.Cookies.Cookies(ctx, url)
}

// refused: the server wants credentials it didn't get, or rejected the ones it got.
func refused(err error) bool {
	var se *download.StatusError
	return errors.As(err, &se) && (se.Code == http.StatusUnauthorized || se.Code == http.StatusForbidden)
}

// withCredentials returns req with its Cookie and Authorization headers set. Go's client drops
// both on a redirect to another site, so they never leak to a different host.
func withCredentials(req download.Request, cookie, auth string) download.Request {
	req.Header = req.Header.Clone()
	if req.Header == nil {
		req.Header = http.Header{}
	}
	req.Header.Del("Cookie")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	return req
}
