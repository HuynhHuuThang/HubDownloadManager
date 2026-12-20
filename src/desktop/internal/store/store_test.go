// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func sampleJob(id string) JobRecord {
	at := time.Date(2026, 11, 4, 9, 30, 0, 0, time.UTC)
	return JobRecord{
		ID: id, BatchID: "20261104-093000-b47c11",
		Item: listformat.Item{
			URL: "https://cdn.example.com/v/clip.mp4?sig=a%2Fb", Page: "https://example.com/watch/1",
			FileName: "clip.mp4", Folder: "course/week 1", ContentType: "video/mp4",
			Headers: map[string]string{"Referer": "https://example.com/watch/1", "User-Agent": "Mozilla/5.0"},
			Expect:  &listformat.Expect{Size: 12047950},
		},
		State: StateDownloading, Path: `C:\Users\me\Downloads\HubDownload\course\week 1\clip.mp4`,
		Size: 12047950, Validator: `"abc123"`, Received: 5_000_000,
		Segments: []Segment{{Start: 0, Written: 3_000_000, End: 6_023_974}, {Start: 6_023_975, Written: 8_023_975, End: 12_047_949}},
		Attempts: 1, CreatedAt: at, StartedAt: at.Add(time.Second),
	}
}

func TestOpenCreatesTheLayoutAndRemovesLeftovers(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "jobs"), 0o755); err != nil {
		t.Fatal(err)
	}
	// What a crash between the temp write and the rename leaves behind.
	write(t, filepath.Join(dir, "settings.json.123.tmp"), `{"maxActi`)
	write(t, filepath.Join(dir, "jobs", "20261104-093000-aaaaaa.json.456.tmp"), `{"id":`)

	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"jobs", "batches"} {
		if fi, err := os.Stat(filepath.Join(dir, sub)); err != nil || !fi.IsDir() {
			t.Errorf("%s: %v", sub, err)
		}
	}
	for _, p := range tempFiles(t, dir) {
		t.Errorf("leftover temp file not removed: %s", p)
	}
}

func TestJobRoundTrip(t *testing.T) {
	s := open(t)
	want := sampleJob("20261104-093000-a1b2c3")
	if err := s.SaveJob(want); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadJob(want.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip changed the record:\n got %+v\nwant %+v", got, want)
	}
}

func TestJobsAndDelete(t *testing.T) {
	s := open(t)
	ids := []string{"20261104-093002-cccccc", "20261104-093000-aaaaaa", "20261104-093001-bbbbbb"}
	for _, id := range ids {
		if err := s.SaveJob(sampleJob(id)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteJob(ids[0]); err != nil {
		t.Fatal(err)
	}
	jobs, err := s.Jobs()
	if err != nil || len(jobs) != 2 || jobs[0].ID != ids[1] || jobs[1].ID != ids[2] {
		t.Fatalf("jobs = %v, %v; want the two left, oldest first", jobs, err)
	}
	if _, err := s.LoadJob(ids[0]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted job: err = %v, want ErrNotFound", err)
	}
	if err := s.DeleteJob(ids[0]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: err = %v, want ErrNotFound", err)
	}
}

func TestACorruptJobFileDoesNotHideTheOthers(t *testing.T) {
	s := open(t)
	if err := s.SaveJob(sampleJob("20261104-093000-aaaaaa")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(s.Dir(), "jobs", "20261104-093001-bbbbbb.json"), `{"id": "20261104-0930`)

	jobs, err := s.Jobs()
	if len(jobs) != 1 || err == nil || !strings.Contains(err.Error(), "20261104-093001-bbbbbb.json") {
		t.Fatalf("jobs = %d, err = %v; want the good one plus an error naming the bad file", len(jobs), err)
	}
}

func TestJobsNeverHoldCredentials(t *testing.T) {
	s := open(t)
	for name, change := range map[string]func(*JobRecord){
		"Cookie header":           func(j *JobRecord) { j.Item.Headers["Cookie"] = "session=secret" },
		"lowercase cookie header": func(j *JobRecord) { j.Item.Headers["cookie"] = "session=secret" },
		"Authorization header":    func(j *JobRecord) { j.Item.Headers["Authorization"] = "Bearer secret" },
		"cookies list":            func(j *JobRecord) { j.Item.Cookies = []listformat.Cookie{{Name: "session", Value: "secret"}} },
	} {
		j := sampleJob("20261104-093000-a1b2c3")
		change(&j)
		if err := s.SaveJob(j); err == nil || !strings.Contains(err.Error(), "credentials") {
			t.Errorf("%s: err = %v, want a refusal", name, err)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(s.Dir(), "jobs")); len(entries) != 0 {
		t.Fatalf("%d files written; secrets must never reach the disk unencrypted", len(entries))
	}
}

func TestIDsArePathSafe(t *testing.T) {
	s := open(t)
	for _, id := range []string{"", "../settings", `..\..\x`, "a/b", "con", "20261104-093000-A1B2C3", "20261104-093000-a1b2c3.json"} {
		if _, err := s.LoadJob(id); err == nil || !strings.Contains(err.Error(), "invalid id") {
			t.Errorf("LoadJob(%q): err = %v", id, err)
		}
		if err := s.DeleteBatch(id); err == nil || !strings.Contains(err.Error(), "invalid id") {
			t.Errorf("DeleteBatch(%q): err = %v", id, err)
		}
	}
	for range 100 {
		if id := NewID(); !validID(id) {
			t.Fatalf("NewID() = %q is not valid", id)
		}
	}
}

func TestBatchRoundTrip(t *testing.T) {
	s := open(t)
	settings, err := Defaults().ForBatch([]byte(`{"connectionsPerFile": 8, "insecureSkipVerify": true}`))
	if err != nil {
		t.Fatal(err)
	}
	want := BatchRecord{
		ID: "20261104-093000-b47c11", Name: "week 1", Settings: settings,
		JobIDs:    []string{"20261104-093000-aaaaaa", "20261104-093000-bbbbbb"},
		CreatedAt: time.Date(2026, 11, 4, 9, 30, 0, 0, time.UTC), IncludesCredentials: true,
	}
	if err := s.SaveBatch(want); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadBatch(want.ID)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v\nwant %+v", got, err, want)
	}
	batches, err := s.Batches()
	if err != nil || len(batches) != 1 {
		t.Fatalf("batches = %v, %v", batches, err)
	}
}

// A reader that holds the file open makes Windows refuse the rename ("Access is denied").
// The write waits for the reader instead of failing.
func TestWriteWaitsForAReader(t *testing.T) {
	s := open(t)
	if err := s.SaveSettings(Defaults()); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(filepath.Join(s.Dir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(150*time.Millisecond, func() { reader.Close() })

	changed := Defaults()
	changed.Retries = 7
	if err := s.SaveSettings(changed); err != nil {
		t.Fatalf("save while a reader had the file open: %v", err)
	}
	if got, _ := s.LoadSettings(); got.Retries != 7 {
		t.Fatalf("retries = %d after the save", got.Retries)
	}
}

func TestWriteGivesUpOnAFileLockedForGood(t *testing.T) {
	s := open(t)
	if err := s.SaveSettings(Defaults()); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(filepath.Join(s.Dir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	if err := s.SaveSettings(Defaults()); err == nil || !strings.Contains(err.Error(), "settings.json") {
		t.Fatalf("err = %v, want a failure naming the file", err)
	}
	if temps := tempFiles(t, s.Dir()); len(temps) != 0 {
		t.Fatalf("the failed write left %v behind", temps)
	}
}

// The writer process is killed at random moments while it rewrites a 1 MiB record in a loop.
// Afterwards the record must always be a complete version: never empty, never half written.
func TestKilledWriterNeverLeavesAHalfWrittenFile(t *testing.T) {
	const id = "20261104-093000-c0ffee"
	interrupted := 0
	for round := range 15 {
		dir := t.TempDir()
		cmd := exec.Command(os.Args[0], "-test.run=^TestCrashWriterHelper$")
		cmd.Env = append(os.Environ(), "HUBDL_STORE_CRASH_DIR="+dir)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		// Wait for the first complete version, then kill at a random point of a later write.
		target := filepath.Join(dir, "batches", id+".json")
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
			if _, err := os.Stat(target); err == nil {
				break
			}
			if time.Now().After(deadline) {
				cmd.Process.Kill()
				t.Fatal("the writer never wrote its first version")
			}
		}
		// Aim for the dangerous moment: a temp file exists, so a write is in progress. Kill within
		// a few milliseconds of seeing it, which lands in the write, the Sync or the rename.
		// (Killing at a random time misses it when building the JSON is slow, as under -race.)
		for deadline := time.Now().Add(10 * time.Second); len(tempFiles(t, dir)) == 0; time.Sleep(100 * time.Microsecond) {
			if time.Now().After(deadline) {
				cmd.Process.Kill()
				t.Fatal("the writer never started a second write")
			}
		}
		time.Sleep(time.Duration(rand.IntN(2000)) * time.Microsecond)
		cmd.Process.Kill()
		cmd.Wait()

		if len(tempFiles(t, dir)) > 0 {
			interrupted++ // killed between the temp write and the rename: the case under test
		}
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		b, err := s.LoadBatch(id)
		if err != nil {
			t.Fatalf("round %d: the record is damaged: %v", round, err)
		}
		if n, _, ok := strings.Cut(b.Name, " "); !ok || len(b.Name) != len(n)+1+1<<20 {
			t.Fatalf("round %d: the name has %d bytes, want a complete version", round, len(b.Name))
		}
	}
	t.Logf("%d of 15 kills landed in the middle of a write", interrupted)
	if interrupted == 0 {
		t.Fatal("no kill landed mid-write, so this run proved nothing; run it again")
	}
}

// TestCrashWriterHelper is the process TestKilledWriterNeverLeavesAHalfWrittenFile kills.
func TestCrashWriterHelper(t *testing.T) {
	dir := os.Getenv("HUBDL_STORE_CRASH_DIR")
	if dir == "" {
		t.Skip("only runs as the child of TestKilledWriterNeverLeavesAHalfWrittenFile")
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	padding := strings.Repeat("x", 1<<20)
	for i := 0; ; i++ {
		if err := s.SaveBatch(BatchRecord{ID: "20261104-093000-c0ffee", Name: fmt.Sprint(i) + " " + padding}); err != nil {
			t.Fatal(err)
		}
	}
}

func tempFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	for _, pattern := range []string{"*.tmp", "*/*.tmp"} {
		m, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, m...)
	}
	return out
}
