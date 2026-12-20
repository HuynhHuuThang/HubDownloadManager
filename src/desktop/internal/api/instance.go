// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/logbook"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/pages"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/scheduler"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/stream"
)

// InfoFile, in the data folder, tells clients where the engine listens and its token.
const InfoFile = "api.json"

// ErrAlreadyRunning: another engine holds the data folder. `hubdl serve` then exits quietly
// with 0, since the engine the caller wanted is running (docs/design/engine_lifetime.md).
var ErrAlreadyRunning = errors.New("another engine is already running for this data folder")

// Info is api.json. Port 0 means the engine stopped cleanly; a crashed engine leaves its old
// port, so clients check /health before trusting it.
type Info struct {
	Port    int    `json:"port"`
	Token   string `json:"token"` // 32 random bytes in hex, made on the first run and kept
	PID     int    `json:"pid"`
	Version string `json:"version"`
}

// ReadInfo reads dir's api.json.
func ReadInfo(dir string) (Info, error) {
	var info Info
	data, err := os.ReadFile(filepath.Join(dir, InfoFile))
	if err == nil {
		err = json.Unmarshal(data, &info)
	}
	return info, err
}

// RunConfig is how to run the engine.
type RunConfig struct {
	Dir       string // the data folder: store, lock, api.json
	Port      int    // on 127.0.0.1; 0 picks a free one
	Version   string
	Scheduler scheduler.Options
	Log       io.Writer // startup and server errors; never request contents
	// Reveal replaces Explorer for Show in folder (Config.Reveal): tests record the path. Nil is
	// the real Explorer; `hubdl serve` never sets it.
	Reveal func(path string) error
	// OpenFile and TrashFile replace Windows for Open and Delete file, the same way.
	OpenFile, TrashFile func(path string) error
	// StartApp starts the desktop app on a page, for POST /ui/show (Config.StartApp). `hubdl serve`
	// starts hubdownload.exe from its own folder; nil: the route answers 501.
	StartApp func(page string) error
}

var tokenRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Run is `hubdl serve`: it runs the engine until ctx is done. In order:
//
//  1. Lock the data folder, or return ErrAlreadyRunning. Only one engine may own the store.
//  2. Open the store and start the scheduler, which resumes unfinished jobs.
//  3. Listen on 127.0.0.1, and only there.
//  4. Write api.json, now that the port accepts connections: a client that reads it can
//     connect at once. Two relays racing to start the engine is safe: the loser stops at step 1
//     and the winner's api.json appears only when it can answer.
//
// It stops when ctx is done or a client sends POST /shutdown. On a clean stop it waits for the downloads to save their progress and writes port 0.
func Run(ctx context.Context, cfg RunConfig) error {
	ctx, stop := context.WithCancel(ctx) // POST /shutdown stops the engine like ctx would
	defer stop()
	logger := log.New(cfg.Log, "hubdl serve: ", log.LstdFlags)
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return err
	}
	unlock, err := lockDir(cfg.Dir)
	if err != nil {
		return err
	}
	defer unlock()

	st, err := store.Open(cfg.Dir)
	if err != nil {
		return err
	}
	if cfg.Scheduler.Log == nil {
		cfg.Scheduler.Log = logger // "TLS NOT VERIFIED" belongs in the engine log
	}
	bridge := NewBridge() // the relay's channel: the scheduler asks it for cookies and resolves, the API serves it
	cfg.Scheduler.Cookies, cfg.Scheduler.Resolver = bridge, bridge
	// ffmpeg joins stream jobs (spec v2 contract 9). It is looked for where the ffmpegPath setting
	// says, else on PATH, each time anew (within a few seconds), so installing it or changing the
	// setting needs no restart.
	var current atomic.Pointer[scheduler.Scheduler]
	ffmpeg := &stream.FFmpeg{Configured: func() string {
		if s := current.Load(); s != nil {
			return s.Settings().FFmpegPath
		}
		settings, _ := st.LoadSettings() // while the scheduler starts
		return settings.FFmpegPath
	}}
	if cfg.Scheduler.Join == nil {
		cfg.Scheduler.Join = &stream.Joiner{Tools: ffmpeg.Find}
	}
	sched, err := scheduler.New(st, cfg.Scheduler)
	if err != nil {
		return err
	}
	current.Store(sched)
	book, err := logbook.Open(cfg.Dir) // the review log (spec v2 contract 11)
	if err != nil {
		return err
	}
	defer sched.Close() // a no-op after the Close below; this one covers the early returns
	// The Pagination Controller's settings (spec contract 15.5).
	pagesBook, err := pages.Open(cfg.Dir)
	if err != nil {
		logger.Printf("the Pagination Controller settings can't be read, so no controller is answered until they are saved again: %v", err)
	}
	if err := sched.LoadErrors(); err != nil {
		logger.Printf("skipped saved records that can't be read: %v", err)
	}
	info := Info{Token: loadToken(cfg.Dir), PID: os.Getpid(), Version: cfg.Version}
	if info.Token == "" {
		if info.Token, err = newToken(); err != nil {
			return err
		}
	}

	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.Port)))
	if err != nil {
		return err
	}
	info.Port = ln.Addr().(*net.TCPAddr).Port
	api := New(sched, Config{Token: info.Token, Port: info.Port, Version: cfg.Version, Started: time.Now(), Bridge: bridge, Shutdown: stop, FFmpeg: ffmpeg.Find, Log: book, Pages: pagesBook, Reveal: cfg.Reveal, OpenFile: cfg.OpenFile, TrashFile: cfg.TrashFile, StartApp: cfg.StartApp})
	defer api.Close()
	srv := &http.Server{
		Handler:           api,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          logger,
	}
	srv.RegisterOnShutdown(api.Close) // event streams never end by themselves
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	if err := writePrivate(filepath.Join(cfg.Dir, InfoFile), info); err != nil {
		srv.Close()
		return fmt.Errorf("write %s: %w", InfoFile, err)
	}
	logger.Printf("listening on 127.0.0.1:%d, data in %s", info.Port, cfg.Dir)

	select {
	case <-ctx.Done():
	case err := <-served:
		return err // Serve only returns early on a broken listener
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if srv.Shutdown(stopCtx) != nil {
		srv.Close()
	}
	sched.Close()
	info.Port = 0
	return writePrivate(filepath.Join(cfg.Dir, InfoFile), info)
}

// loadToken returns the token of an earlier run, or "" if there is none or it is damaged.
func loadToken(dir string) string {
	info, err := ReadInfo(dir)
	if err != nil || !tokenRE.MatchString(info.Token) {
		return ""
	}
	return info.Token
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// writePrivate replaces path with v, atomically, readable by the current user only.
func writePrivate(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := createPrivate(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return err
	}
	_, err = tmp.Write(append(data, '\n'))
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// rename retries while Windows refuses to replace a file that a client has open for reading.
func rename(from, to string) error {
	delay := 10 * time.Millisecond
	for attempt := 1; ; attempt++ {
		err := os.Rename(from, to)
		if err == nil || !errors.Is(err, fs.ErrPermission) || attempt == 7 {
			return err
		}
		time.Sleep(delay)
		delay *= 2
	}
}

// tempFileName is a new temp file name next to base; the store deletes leftover *.tmp at start.
func tempFileName(dir, base string) (string, error) {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return filepath.Join(dir, base+"."+hex.EncodeToString(b)+".tmp"), nil
}
