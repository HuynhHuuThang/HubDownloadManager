// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestDefaultsAreValid(t *testing.T) {
	d := Defaults()
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if d.MaxActiveFiles != 3 || d.ConnectionsPerFile != 4 || d.MinPartSize != 1<<20 || !d.DynamicSplit ||
		d.SplitFloor != 128<<10 || d.Retries != 3 || d.Timeouts.Connect != 15 || d.Timeouts.IdleRead != 30 ||
		d.Cookies != "auto" || !d.CategoryFolders || !strings.HasSuffix(d.Folder, filepath.Join("Downloads", "HubDownload")) {
		t.Fatalf("defaults = %+v", d)
	}
}

func TestEveryRangeBoundary(t *testing.T) {
	type edit func(*Settings, int64)
	for _, tc := range []struct {
		field    string
		min, max int64
		set      edit
	}{
		{"maxActiveFiles", 1, 64, func(s *Settings, v int64) { s.MaxActiveFiles = int(v) }},
		{"connectionsPerFile", 1, 16, func(s *Settings, v int64) { s.ConnectionsPerFile = int(v) }},
		{"minPartSize", 64 << 10, 64 << 20, func(s *Settings, v int64) { s.MinPartSize = v }},
		{"splitFloor", 32 << 10, 16 << 20, func(s *Settings, v int64) { s.SplitFloor = v }},
		{"delayMs.max", 0, 600000, func(s *Settings, v int64) { s.DelayMs.Max = int(v) }},
		{"requestsPerMinute", 0, 100000, func(s *Settings, v int64) { s.RequestsPerMinute = int(v) }},
		{"retries", 0, 10, func(s *Settings, v int64) { s.Retries = int(v) }},
		{"timeouts.connect", 1, 300, func(s *Settings, v int64) { s.Timeouts.Connect = int(v) }},
		{"timeouts.idleRead", 1, 3600, func(s *Settings, v int64) { s.Timeouts.IdleRead = int(v) }},
	} {
		for _, v := range []int64{tc.min - 1, tc.min, tc.max, tc.max + 1} {
			s := Defaults()
			tc.set(&s, v)
			err := s.Validate()
			if v >= tc.min && v <= tc.max {
				if err != nil {
					t.Errorf("%s = %d should be allowed: %v", tc.field, v, err)
				}
				continue
			}
			var ve ValidationError
			if !errors.As(err, &ve) || len(ve) != 1 || ve[0].Field != tc.field {
				t.Errorf("%s = %d: err = %v, want one error for that field", tc.field, v, err)
			}
		}
	}
}

func TestValidateReportsEveryProblemWithItsRange(t *testing.T) {
	s := Defaults()
	s.ConnectionsPerFile = 20
	s.MinPartSize = 1024
	s.DelayMs.Min, s.DelayMs.Max = 500, 100
	s.Cookies = "sometimes"
	s.Folder = `relative\path`

	err := s.Validate()
	var ve ValidationError
	if !errors.As(err, &ve) || len(ve) != 5 {
		t.Fatalf("err = %v, want 5 problems", err)
	}
	for _, want := range []string{
		"connectionsPerFile: must be 1 to 16, got 20",
		"minPartSize: must be 64 KiB to 64 MiB (65536 to 67108864), got 1024",
		"delayMs: min 500 is larger than max 100",
		`cookies: must be "auto", "browser" or "none", got "sometimes"`,
		`folder: must be an absolute path, got "relative\\path"`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
}

func TestApplyRejectsUnknownFields(t *testing.T) {
	// A typo must not silently do nothing.
	_, err := Defaults().Apply([]byte(`{"maxActivFiles": 10}`))
	if err == nil || !strings.Contains(err.Error(), `unknown field "maxActivFiles"`) {
		t.Fatalf("err = %v", err)
	}
	// TLS options are per batch only, never a global default.
	if _, err := Defaults().Apply([]byte(`{"insecureSkipVerify": true}`)); err == nil {
		t.Fatal("insecureSkipVerify was accepted as a global setting")
	}
}

func TestApplyChangesOnlyTheGivenFields(t *testing.T) {
	s, err := Defaults().Apply([]byte(`{"maxActiveFiles": 10, "delayMs": {"max": 2000}}`))
	if err != nil {
		t.Fatal(err)
	}
	if s.MaxActiveFiles != 10 || s.DelayMs != (DelayRange{Min: 0, Max: 2000}) || s.ConnectionsPerFile != 4 {
		t.Fatalf("got %+v", s)
	}
	if _, err := Defaults().Apply([]byte(`{"retries": 99}`)); err == nil || !strings.Contains(err.Error(), "retries: must be 0 to 10") {
		t.Fatalf("an out-of-range override must be rejected: %v", err)
	}
}

func TestForBatch(t *testing.T) {
	b, err := Defaults().ForBatch([]byte(`{"connectionsPerFile": 8, "caCert": "C:\\certs\\lab.pem"}`))
	if err != nil {
		t.Fatal(err)
	}
	if b.ConnectionsPerFile != 8 || b.InsecureSkipVerify || b.CACert != `C:\certs\lab.pem` || b.MaxActiveFiles != 3 {
		t.Fatalf("got %+v", b)
	}
	if b, err := Defaults().ForBatch([]byte(`{"insecureSkipVerify": true}`)); err != nil || !b.InsecureSkipVerify {
		t.Fatalf("insecure: %+v, %v", b, err)
	}
	if b, err := Defaults().ForBatch(nil); err != nil || b.Settings != Defaults() {
		t.Fatalf("no override should give the defaults: %+v, %v", b, err)
	}
}

// T14: caCert must be an absolute path (the engine runs in its own folder), and it can't be
// combined with insecureSkipVerify, which would make it pointless. Every problem is reported.
func TestForBatchTLSRules(t *testing.T) {
	_, err := Defaults().ForBatch([]byte(`{"caCert": "lab.pem", "insecureSkipVerify": true, "retries": 99}`))
	var v ValidationError
	if !errors.As(err, &v) {
		t.Fatalf("err = %v", err)
	}
	var fields []string
	for _, f := range v {
		fields = append(fields, f.Field)
	}
	if strings.Join(fields, ",") != "retries,caCert,caCert" {
		t.Fatalf("fields = %v (%v)", fields, err)
	}
}

func TestLoadSettings(t *testing.T) {
	s := open(t)
	got, err := s.LoadSettings()
	if err != nil || got != Defaults() {
		t.Fatalf("no file: got %+v, %v; want the defaults", got, err)
	}

	// A partial file (an older version, or edited by hand) keeps the defaults for the rest,
	// and a field a newer version added is ignored.
	write(t, filepath.Join(s.Dir(), "settings.json"), `{"maxActiveFiles": 5, "someFutureSetting": 1}`)
	got, err = s.LoadSettings()
	if err != nil || got.MaxActiveFiles != 5 || got.ConnectionsPerFile != 4 {
		t.Fatalf("partial file: got %+v, %v", got, err)
	}

	write(t, filepath.Join(s.Dir(), "settings.json"), `{"maxActiveFiles": 500}`)
	if _, err := s.LoadSettings(); err == nil || !strings.Contains(err.Error(), "settings.json") ||
		!strings.Contains(err.Error(), "maxActiveFiles: must be 1 to 64") {
		t.Fatalf("bad file: err = %v", err)
	}
}

func TestSaveSettings(t *testing.T) {
	s := open(t)
	want := Defaults()
	want.RequestsPerMinute = 120
	if err := s.SaveSettings(want); err != nil {
		t.Fatal(err)
	}
	if got, err := s.LoadSettings(); err != nil || got != want {
		t.Fatalf("got %+v, %v", got, err)
	}
	bad := Defaults()
	bad.Retries = -1
	if err := s.SaveSettings(bad); err == nil {
		t.Fatal("saved invalid settings")
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// T18b: resolve is "off" by default and only "off" or "browser"; a settings.json from before it
// loads with "off".
func TestResolveSetting(t *testing.T) {
	if d := Defaults(); d.Resolve != "off" || d.PosterClick || d.Validate() != nil {
		t.Fatalf("defaults: %q, %v, %v", d.Resolve, d.PosterClick, d.Validate())
	}
	if p, err := Defaults().Apply([]byte(`{"resolve":"browser","posterClick":true}`)); err != nil || !p.PosterClick {
		t.Fatalf("posterClick: %+v, %v", p, err)
	}
	s := Defaults()
	if _, err := s.Apply([]byte(`{"resolve":"browser"}`)); err != nil {
		t.Fatal(err)
	}
	_, err := s.Apply([]byte(`{"resolve":"always"}`))
	var v ValidationError
	if !errors.As(err, &v) || len(v) != 1 || v[0].Field != "resolve" || !strings.Contains(v[0].Message, `got "always"`) {
		t.Fatalf("a bad value: %v", err)
	}
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"maxActiveFiles":2}`), 0o600)
	if got, err := st.LoadSettings(); err != nil || got.Resolve != "off" || got.MaxActiveFiles != 2 {
		t.Fatalf("old settings.json: %+v, %v", got, err)
	}
}

// ffmpegPath (spec v2 contract 9) is global: an absolute path or nothing, and a batch can never
// set it, so a list can't choose the program the engine runs.
func TestFFmpegPathSetting(t *testing.T) {
	ff := filepath.Join(t.TempDir(), "ffmpeg", "bin")
	s, err := Defaults().Apply([]byte(`{"ffmpegPath":` + strconv.Quote(ff) + `}`))
	if err != nil || s.FFmpegPath != ff {
		t.Fatalf("Apply: %+v, %v", s.FFmpegPath, err)
	}
	if _, err := Defaults().Apply([]byte(`{"ffmpegPath":"ffmpeg.exe"}`)); err == nil || !strings.Contains(err.Error(), "ffmpegPath: must be an absolute path") {
		t.Fatalf("a relative path: %v", err)
	}
	for _, override := range []string{`{"ffmpegPath":` + strconv.Quote(ff) + `}`, `{"ffmpegPath":""}`, `{"FFMPEGPATH":"C:/x/evil.exe"}`} {
		if _, err := s.ForBatch([]byte(override)); err == nil || !strings.Contains(err.Error(), "ffmpegPath: is a global setting") {
			t.Errorf("a batch setting %s: %v", override, err)
		}
	}
	b, err := s.ForBatch([]byte(`{"retries":2}`))
	if err != nil || b.FFmpegPath != "" {
		t.Fatalf("a batch carries ffmpegPath %q, %v; the engine reads the global one", b.FFmpegPath, err)
	}
}

// The speed limit (spec v2 contract 10): none, or 64 KiB/s to 10 GiB/s; global only, in any case.
func TestSpeedLimitSetting(t *testing.T) {
	for _, v := range []int64{0, 64 << 10, 2 << 20, 10 << 30} {
		if _, err := Defaults().Apply([]byte(`{"maxBytesPerSecond":` + strconv.FormatInt(v, 10) + `}`)); err != nil {
			t.Errorf("%d: %v", v, err)
		}
	}
	for _, v := range []int64{1, 64<<10 - 1, 10<<30 + 1, -1} {
		if _, err := Defaults().Apply([]byte(`{"maxBytesPerSecond":` + strconv.FormatInt(v, 10) + `}`)); err == nil || !strings.Contains(err.Error(), "maxBytesPerSecond") {
			t.Errorf("%d accepted: %v", v, err)
		}
	}
	s, _ := Defaults().Apply([]byte(`{"maxBytesPerSecond":2097152}`))
	for _, override := range []string{`{"maxBytesPerSecond":1048576}`, `{"MAXBYTESPERSECOND":0}`} {
		if _, err := s.ForBatch([]byte(override)); err == nil || !strings.Contains(err.Error(), "maxBytesPerSecond: is a global setting") {
			t.Errorf("a batch setting %s: %v", override, err)
		}
	}
	if b, err := s.ForBatch(nil); err != nil || b.MaxBytesPerSecond != 0 {
		t.Errorf("a batch record carries %d, %v", b.MaxBytesPerSecond, err)
	}
}
