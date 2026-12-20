// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// errStopping: Exit has begun, so the app must not start the engine again.
var errStopping = errors.New("HubDownload is exiting")

// link is the app's connection to the engine (spec v2 contract 12: the app is a client, like the
// CLI). It finds the engine through the data folder's api.json and starts it when none answers,
// so the app keeps an engine running for as long as the app runs. Safe for concurrent use: the
// window's status line and the tray's Exit both use it.
type link struct {
	dir   string        // the data folder, the same one hubdl and the relay use
	start func() error  // starts the engine in the background (client.StartEngine in the real app)
	wait  time.Duration // how long a started engine has to answer

	mu       sync.Mutex
	c        *client.Client
	started  bool // this app started the engine it is connected to
	stopping bool
}

// Status is what the window's status line shows. The page gets it as JSON.
type Status struct {
	Connected  bool   `json:"connected"`
	Version    string `json:"version,omitempty"` // the engine's
	Active     int    `json:"active"`            // jobs not yet finished, failed, paused or canceled
	Started    bool   `json:"started"`           // the app started the engine (it wasn't running)
	Browser    bool   `json:"browser"`           // Chrome is connected (a relay is polling)
	SpeedLimit int64  `json:"speedLimit"`        // bytes per second for everything; 0: none
	Error      string `json:"error,omitempty"`
}

// connect returns the current client, finding or starting the engine first if needed.
func (l *link) connect() (*client.Client, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopping {
		return nil, errStopping
	}
	if l.c != nil {
		return l.c, nil
	}
	c, started, err := client.Ensure(l.dir, l.start, l.wait)
	if err != nil {
		return nil, err
	}
	l.c, l.started = c, started // a reconnect may find an engine someone else started
	return c, nil
}

// forget drops c after it stopped answering, so the next call finds or starts the engine again.
func (l *link) forget(c *client.Client) {
	l.mu.Lock()
	if l.c == c {
		l.c = nil
	}
	l.mu.Unlock()
}

// use runs fn with the engine's client. When the engine stopped answering (an error reply is the
// engine's answer, not that), the link finds the engine again, starting it if needed, and fn runs
// once more: the engine may have restarted on another port.
func (l *link) use(fn func(*client.Client) error) error {
	for try := 0; ; try++ {
		c, err := l.connect()
		if err != nil {
			return err
		}
		err = fn(c)
		var ae *client.APIError
		if err == nil || errors.As(err, &ae) || try > 0 {
			return err
		}
		l.forget(c)
	}
}

// Status asks the engine how it is. An engine that went away (killed, crashed) is started again
// on the next call, unless Exit has begun.
func (l *link) Status() Status {
	var s Status
	err := l.use(func(c *client.Client) error {
		batches, err := c.Batches()
		if err != nil {
			return err
		}
		health, err := c.Health()
		if err != nil {
			return err
		}
		settings, err := c.Settings()
		if err != nil {
			return err
		}
		s = Status{Connected: true, Version: c.Info.Version, Active: activeJobs(batches),
			Browser: health.BrowserConnected, SpeedLimit: settings.MaxBytesPerSecond}
		return nil
	})
	if err != nil {
		return Status{Error: err.Error()}
	}
	l.mu.Lock()
	s.Started = l.started
	l.mu.Unlock()
	return s
}

// Active counts the jobs still to finish, without starting an engine: -1 when none answers.
func (l *link) Active() int {
	l.mu.Lock()
	c := l.c
	l.mu.Unlock()
	if c == nil {
		var err error
		if c, err = client.Connect(l.dir); err != nil {
			return -1
		}
	}
	batches, err := c.Batches()
	if err != nil {
		return -1
	}
	return activeJobs(batches)
}

// Stop is Exit's half that concerns the engine: no more restarts, then ask the engine to stop and
// wait up to wait for it to go, so the downloads have saved their progress when the app quits.
// An engine that isn't running is not an error.
func (l *link) Stop(wait time.Duration) error {
	l.mu.Lock()
	l.stopping = true
	c := l.c
	l.c = nil
	l.mu.Unlock()
	if c == nil {
		var err error
		if c, err = client.Connect(l.dir); err != nil {
			return nil // nothing to stop
		}
	}
	if err := c.Shutdown(); err != nil {
		return fmt.Errorf("stop the engine: %w", err)
	}
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if _, err := client.Connect(l.dir); err != nil {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("the engine still answers %v after being asked to stop", wait)
}

// activeJobs counts the jobs that are still on their way: everything but done, failed, paused
// and canceled. Exit asks before stopping these.
func activeJobs(batches []scheduler.Summary) int {
	n := 0
	for _, b := range batches {
		for state, count := range b.Counts {
			switch state {
			case store.StateDone, store.StateFailed, store.StatePaused, store.StateCanceled:
			default:
				n += count
			}
		}
	}
	return n
}
