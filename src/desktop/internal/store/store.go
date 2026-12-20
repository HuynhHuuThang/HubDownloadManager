// SPDX-License-Identifier: GPL-3.0-or-later

// Package store keeps the engine's state on disk: settings.json, and one JSON file per job
// (jobs/) and per batch (batches/). Every write goes to a temp file first, which is then renamed
// over the real one, so a crash or a power cut leaves the old version or the new one, never half a file.
//
// Credentials never reach these files: a job whose item holds a cookie or an Authorization header
// is refused. Those go to the encrypted secret store (T16).
package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
)

// ErrNotFound is returned for a job or batch id with no file.
var ErrNotFound = errors.New("not found")

// JobState is a job's place in the spec's lifecycle (contract 5).
type JobState string

const (
	StateQueued      JobState = "queued"
	StateWaiting     JobState = "waiting" // for the per-host rate limit or delay
	StateProbing     JobState = "probing"
	StateDownloading JobState = "downloading"
	StateVerifying   JobState = "verifying"
	StateDone        JobState = "done"
	StateFailed      JobState = "failed"
	StatePaused      JobState = "paused"
	StateCanceled    JobState = "canceled"
	// StateResolving: the link wasn't a media file; the browser is looking for one (contract 8).
	StateResolving JobState = "resolving"
	// StateJoining: a stream job's pieces are all in, and ffmpeg is joining them (spec v2 contract 9).
	StateJoining JobState = "joining"
)

// Segment is an unfinished byte range of a job's file. It records Written, never the claimed
// position, so bytes in flight when the engine stopped are downloaded again rather than skipped.
type Segment struct {
	Start   int64 `json:"start"`
	Written int64 `json:"written"`
	End     int64 `json:"end"` // inclusive
}

// JobRecord is one file of a batch, as saved in jobs/<id>.json.
type JobRecord struct {
	ID      string          `json:"id"`
	BatchID string          `json:"batchId"`
	Item    listformat.Item `json:"item"` // with defaults resolved; never holds credentials
	// Credentials: the list gave this item a Cookie, Authorization or cookies. They are in the
	// job's encrypted secret (LoadSecret), never in this file.
	Credentials bool     `json:"credentials,omitempty"`
	State       JobState `json:"state"`
	// Category is the file's kind (internal/category): a guess from the item until the download has
	// its name. The desktop window filters by it, and CategoryFolders sorts by it.
	Category string `json:"category,omitempty"`

	Path      string    `json:"path,omitempty"`      // the final file; Path + ".part" until it is done
	Size      int64     `json:"size"`                // -1 until the probe says
	Validator string    `json:"validator,omitempty"` // ETag or Last-Modified, for If-Range after a restart
	Segments  []Segment `json:"segments,omitempty"`
	Received  int64     `json:"received"`

	// Stream: the job is a streamed video (HLS or DASH), downloaded as pieces (spec v2 contract 9).
	Stream *Stream `json:"stream,omitempty"`
	// Pieces counts a stream job's pieces; nil for a file job.
	Pieces *Pieces `json:"pieces,omitempty"`

	Attempts   int    `json:"attempts"`
	Requests   int    `json:"requests"` // every request the job ever sent, over all attempts
	Steals     int    `json:"steals"`
	HTTPStatus int    `json:"httpStatus,omitempty"`
	Error      string `json:"error,omitempty"`
	// OpenSite: the job failed for want of the site's cookies (Chrome isn't there, or has none for
	// the site). It is the page to open in Chrome before a retry, http or https only. Empty otherwise.
	OpenSite string `json:"openSite,omitempty"`
	// Note is what a resolving job waits for, such as "needs you: …" (contract 8). Empty otherwise.
	Note string `json:"note,omitempty"`
	// Resolved: this attempt already swapped in a media address the browser found, so a second
	// failure of that kind fails the job instead of resolving again. Retry clears it.
	Resolved bool `json:"resolved,omitempty"`

	CreatedAt  time.Time `json:"createdAt"`
	StartedAt  time.Time `json:"startedAt,omitzero"`
	FinishedAt time.Time `json:"finishedAt,omitzero"`
}

// Stream is where a stream job keeps its pieces, and which choice they belong to.
type Stream struct {
	Kind  string `json:"kind"`  // "hls" or "dash"
	Parts string `json:"parts"` // the folder of piece files: "<name>.parts", next to where the final file goes
	// Plan is the ID of the variant and pieces chosen (stream.Plan.ID). When the stream is read
	// again after a restart and gives another ID, the pieces on disk are deleted, not mixed in.
	Plan string `json:"plan"`
}

// Pieces is how far a stream job is.
type Pieces struct {
	Done  int `json:"done"`
	Total int `json:"total"`
}

// BatchRecord is one submitted list, as saved in batches/<id>.json.
type BatchRecord struct {
	ID        string        `json:"id"`
	Name      string        `json:"name,omitempty"`
	CreatedAt time.Time     `json:"createdAt"`
	Settings  BatchSettings `json:"settings"`
	JobIDs    []string      `json:"jobIds"`
	// IncludesCredentials: the list carried cookies or Authorization. They are kept in the
	// encrypted secret store, never in these files.
	IncludesCredentials bool `json:"includesCredentials,omitempty"`
}

// Store is the data folder. It is safe for concurrent use.
type Store struct {
	dir string
	mu  sync.Mutex // one write at a time, so two saves of one record land in the order they were made
}

// DirEnv overrides the data folder for every hubdl process (engine, CLI, relay), so tests and
// side-by-side setups don't touch the real one.
const DirEnv = "HUBDL_DIR"

// DefaultDir is %HUBDL_DIR% if set, else %LOCALAPPDATA%\HubDownload.
func DefaultDir() (string, error) {
	if dir := os.Getenv(DirEnv); dir != "" {
		return filepath.Abs(dir)
	}
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		var err error
		if base, err = os.UserCacheDir(); err != nil {
			return "", err
		}
	}
	return filepath.Join(base, "HubDownload"), nil
}

// Open prepares dir (tests pass a temp folder) and deletes temp files a crash left behind. Only
// one engine runs at a time (single instance), so no other writer can own those temp files.
func Open(dir string) (*Store, error) {
	for _, sub := range []string{"jobs", "batches", "secrets"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return nil, err
		}
	}
	for _, pattern := range []string{"*.tmp", "jobs/*.tmp", "batches/*.tmp", "secrets/*.tmp"} {
		leftovers, _ := filepath.Glob(filepath.Join(dir, pattern))
		for _, p := range leftovers {
			os.Remove(p)
		}
	}
	return &Store{dir: dir}, nil
}

// Dir is the data folder.
func (s *Store) Dir() string { return s.dir }

// NewID returns a new job or batch id: the UTC time, then 6 random hex digits
// ("20261104-093000-a1b2c3"). Sorting ids sorts by creation time.
func NewID() string {
	b := make([]byte, 3)
	rand.Read(b)
	return time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

// idRE accepts exactly what NewID makes. Ids arrive in API paths (DELETE /jobs/{id}), so this is
// what stops "../settings" or a Windows device name like "con" from becoming a file path.
var idRE = regexp.MustCompile(`^\d{8}-\d{6}-[0-9a-f]{6}$`)

func validID(id string) bool { return idRE.MatchString(id) }

func (s *Store) path(kind, id string) (string, error) {
	if !validID(id) {
		return "", fmt.Errorf("invalid id %q", id)
	}
	return filepath.Join(s.dir, kind, id+".json"), nil
}

// SaveJob writes a job record. It refuses records that hold credentials.
func (s *Store) SaveJob(j JobRecord) error {
	if listformat.HasCredentials(j.Item) {
		return fmt.Errorf("job %s: refusing to write credentials (Cookie, Authorization or cookies) to disk unencrypted", j.ID)
	}
	return s.save("jobs", j.ID, j)
}

// LoadJob reads one job record.
func (s *Store) LoadJob(id string) (JobRecord, error) { return load[JobRecord](s, "jobs", id) }

// Jobs returns every job, oldest first. An unreadable file is reported in the error, and the
// other jobs are still returned.
func (s *Store) Jobs() ([]JobRecord, error) { return loadAll[JobRecord](s, "jobs") }

// DeleteJob forgets a job. Its downloaded file is not touched.
func (s *Store) DeleteJob(id string) error { return s.remove("jobs", id) }

// SaveBatch writes a batch record. Its settings were validated when the batch was created.
func (s *Store) SaveBatch(b BatchRecord) error { return s.save("batches", b.ID, b) }

// LoadBatch reads one batch record.
func (s *Store) LoadBatch(id string) (BatchRecord, error) { return load[BatchRecord](s, "batches", id) }

// Batches returns every batch, oldest first, like Jobs.
func (s *Store) Batches() ([]BatchRecord, error) { return loadAll[BatchRecord](s, "batches") }

// DeleteBatch forgets a batch record (not its jobs, not its files).
func (s *Store) DeleteBatch(id string) error { return s.remove("batches", id) }

func (s *Store) save(kind, id string, v any) error {
	path, err := s.path(kind, id)
	if err != nil {
		return err
	}
	return s.writeJSON(path, v)
}

func load[T any](s *Store, kind, id string) (T, error) {
	var v T
	path, err := s.path(kind, id)
	if err == nil {
		err = readJSON(path, &v)
	}
	return v, err
}

func loadAll[T any](s *Store, kind string) ([]T, error) {
	entries, err := os.ReadDir(filepath.Join(s.dir, kind)) // sorted by name, so by id, so by age
	if err != nil {
		return nil, err
	}
	var out []T
	var errs []error
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !validID(id) {
			continue
		}
		var v T
		if err := readJSON(filepath.Join(s.dir, kind, e.Name()), &v); err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, v)
	}
	return out, errors.Join(errs...)
}

func (s *Store) remove(kind, id string) error {
	path, err := s.path(kind, id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(path); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s %s: %w", strings.TrimSuffix(kind, "s"), id, ErrNotFound)
	} else if err != nil {
		return err
	}
	return nil
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w", filepath.Base(path), ErrNotFound)
	}
	if err == nil {
		err = json.Unmarshal(data, v)
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return nil
}

// writeJSON replaces path with v as indented JSON, atomically:
//  1. write a temp file in the same folder (a rename can't move a file across drives);
//  2. Sync it, so its bytes are on disk before the rename makes it the real file. Otherwise a
//     power cut could leave a renamed but still empty file;
//  3. rename it over path, waiting for readers that have the file open.
func (s *Store) writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return s.writeBytes(path, append(data, '\n'))
}

// writeBytes is writeJSON's atomic write, for data that is already encoded.
func (s *Store) writeBytes(path string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("save %s: %w", path, err)
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("save %s: %w", path, err)
	}
	return nil
}

// rename retries while Windows refuses to replace a file that another handle has open (a reader,
// an antivirus scan, the search indexer). That shows up as "Access is denied", and it passes.
func rename(from, to string) error {
	delay := 10 * time.Millisecond
	for attempt := 1; ; attempt++ {
		err := os.Rename(from, to)
		if err == nil || !errors.Is(err, fs.ErrPermission) || attempt == 7 {
			return err
		}
		time.Sleep(delay) // 10, 20, 40… ms: about 0.6 s in all
		delay *= 2
	}
}
