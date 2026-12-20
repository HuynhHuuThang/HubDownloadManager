// SPDX-License-Identifier: GPL-3.0-or-later

package listformat

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/filenames"
)

// find returns the first problem at item/field, or nil.
func find(ps []Problem, item int, field string) *Problem {
	for i := range ps {
		if ps[i].Item == item && ps[i].Field == field {
			return &ps[i]
		}
	}
	return nil
}

// mustParse fails the test on any error-level problem.
func mustParse(t *testing.T, src string) (*List, []Problem) {
	t.Helper()
	l, ps := Parse([]byte(src))
	if l == nil || HasErrors(ps) {
		t.Fatalf("Parse failed: %v", ps)
	}
	return l, ps
}

func TestMinimalListIsValid(t *testing.T) {
	l, ps := mustParse(t, `{"items":[{"url":"https://a.test/v.mp4"}]}`)
	if len(ps) != 0 {
		t.Fatalf("want no problems, got %v", ps)
	}
	if l.Format != Format || l.Version != Version {
		t.Errorf("defaults not applied: format=%q version=%d", l.Format, l.Version)
	}
	if len(l.Items) != 1 || l.Items[0].URL != "https://a.test/v.mp4" {
		t.Errorf("items = %+v", l.Items)
	}
}

func TestUnknownFieldsAreIgnored(t *testing.T) {
	_, ps := mustParse(t, `{"future":1,"items":[{"url":"https://a.test/v.mp4","rating":5}]}`)
	if len(ps) != 0 {
		t.Fatalf("want no problems, got %v", ps)
	}
}

func TestByteOrderMarkIsAccepted(t *testing.T) {
	// Notepad on Windows saves UTF-8 with a BOM.
	mustParse(t, "\ufeff"+`{"items":[{"url":"https://a.test/v.mp4"}]}`)
}

func TestFullListAppliesDefaults(t *testing.T) {
	l, _ := mustParse(t, `{
	  "format": "hubdownload.list", "version": 1,
	  "defaults": {"folder": "site-test", "headers": {"referer": "https://example.com/", "User-Agent": "UA-default"}},
	  "items": [
	    {"url": "https://cdn.example.com/1.mp4", "headers": {"Referer": "https://example.com/videos/1"},
	     "fileName": "clip-1.mp4", "size": 100, "expect": {"size": 100, "sha256": "ABCDEF0123456789abcdef0123456789ABCDEF0123456789abcdef0123456789"},
	     "expiresAt": "2026-11-03T15:58:12Z"},
	    {"url": "https://cdn.example.com/2.mp4", "folder": "batch-b"}
	  ]}`)
	a, b := l.Items[0], l.Items[1]
	if a.Folder != "site-test" || b.Folder != "batch-b" {
		t.Errorf("folders = %q, %q; an item's own folder replaces the default", a.Folder, b.Folder)
	}
	if a.Headers["Referer"] != "https://example.com/videos/1" || a.Headers["User-Agent"] != "UA-default" {
		t.Errorf("item 0 headers = %v; item values win, defaults fill the rest", a.Headers)
	}
	if b.Headers["Referer"] != "https://example.com/" {
		t.Errorf("item 1 headers = %v; header names are case-insensitive", b.Headers)
	}
	if a.Expect.SHA256 != strings.ToLower(a.Expect.SHA256) {
		t.Errorf("sha256 not lowercased: %s", a.Expect.SHA256)
	}
	if !a.ExpiresAt.Equal(time.Date(2026, 11, 3, 15, 58, 12, 0, time.UTC)) {
		t.Errorf("expiresAt = %v", a.ExpiresAt)
	}
	if l.Defaults.Folder != "" || l.Defaults.Headers != nil {
		t.Errorf("Parse should resolve defaults into items and clear them, got %+v", l.Defaults)
	}
}

func TestBadURLsAreRejectedWithTheirIndex(t *testing.T) {
	l, ps := Parse([]byte(`{"items":[
	  {"url":"blob:https://a.test/1234"},
	  {"url":"data:video/mp4;base64,AAAA"},
	  {"url":"ftp://a.test/v.mp4"},
	  {"url":"/relative/v.mp4"},
	  {"title":"no url"},
	  {"url":"https:///no-host"},
	  {"url":"https://a.test/ok.mp4"}
	]}`))
	if l != nil {
		t.Fatal("a list with errors must not be returned")
	}
	for i := 0; i <= 5; i++ {
		p := find(ps, i, "url")
		if p == nil || p.Severity != Error {
			t.Errorf("items[%d].url: want an error, got %v", i, ps)
		}
	}
	if find(ps, 6, "url") != nil {
		t.Errorf("items[6] is valid but has a problem: %v", ps)
	}
}

func TestSignedURLsAreKeptByteForByte(t *testing.T) {
	// Re-encoding a URL would break S3/CloudFront signatures.
	const u = "https://b.test/v.mp4?X-Amz-Signature=ab%2Fcd&Expires=1&a=%7E"
	l, _ := mustParse(t, `{"items":[{"url":" `+u+` "}]}`)
	if l.Items[0].URL != u {
		t.Errorf("url = %q, want %q", l.Items[0].URL, u)
	}
}

func TestFolderRules(t *testing.T) {
	cases := []struct {
		in, want string
		severity Severity // -1 = no problem
	}{
		{"batch-a", "batch-a", -1},
		{`a//b\./c`, "a/b/c", -1},
		{"batch:a/sub*", "batch_a/sub_", Warning},
		{"con/x", "_con/x", Warning},
		{"trailing. /x", "trailing/x", Warning},
		{"../x", "", Error},
		{"a/../../b", "", Error},
		{"/abs", "", Error},
		{`\abs`, "", Error},
		{`C:\x`, "", Error},
		{"C:x", "", Error},
		{`\\server\share`, "", Error},
		{"a/.../b", "", Error}, // "..." trims to nothing
	}
	for _, c := range cases {
		src, _ := json.Marshal(map[string]any{"items": []map[string]string{{"url": "https://a.test/v", "folder": c.in}}})
		l, ps := Parse(src)
		p := find(ps, 0, "folder")
		switch {
		case c.severity == -1 && p != nil:
			t.Errorf("folder %q: unexpected problem %v", c.in, p)
		case c.severity != -1 && (p == nil || p.Severity != c.severity):
			t.Errorf("folder %q: want severity %v, got %v", c.in, c.severity, ps)
		}
		if c.severity != Error && l != nil && l.Items[0].Folder != c.want {
			t.Errorf("folder %q: got %q, want %q", c.in, l.Items[0].Folder, c.want)
		}
	}
}

func TestFileNameRules(t *testing.T) {
	cases := []struct {
		in, want string
		severity Severity
	}{
		{"clip-001.mp4", "clip-001.mp4", -1},
		{"a?b*.mp4", "a_b_.mp4", Warning},
		{"C:clip.mp4", "C_clip.mp4", Warning},
		{"con.mp4", "_con.mp4", Warning},
		{"LPT1", "_LPT1", Warning},
		{"clip. ", "clip", Warning},
		{"tab\there.mp4", "tab_here.mp4", Warning},
		{"../a.mp4", "", Error},
		{"a/b.mp4", "", Error},
		{`a\b.mp4`, "", Error},
		{"..", "", Error},
		{"...", "", Error},
		{strings.Repeat("x", 300) + ".mp4", strings.Repeat("x", filenames.MaxBytes-4) + ".mp4", Warning},
	}
	for _, c := range cases {
		src, _ := json.Marshal(map[string]any{"items": []map[string]string{{"url": "https://a.test/v", "fileName": c.in}}})
		l, ps := Parse(src)
		p := find(ps, 0, "fileName")
		switch {
		case c.severity == -1 && p != nil:
			t.Errorf("fileName %q: unexpected problem %v", c.in, p)
		case c.severity != -1 && (p == nil || p.Severity != c.severity):
			t.Errorf("fileName %q: want severity %v, got %v", c.in, c.severity, ps)
		}
		if c.severity != Error && l != nil && l.Items[0].FileName != c.want {
			t.Errorf("fileName %q: got %q, want %q", c.in, l.Items[0].FileName, c.want)
		}
	}
}

func TestLongNamesAreCutOnRuneBoundaries(t *testing.T) {
	name := strings.Repeat("é", 150) + ".mp4" // 2 bytes per rune
	src, _ := json.Marshal(map[string]any{"items": []map[string]string{{"url": "https://a.test/v", "fileName": name}}})
	l, _ := mustParse(t, string(src))
	got := l.Items[0].FileName
	if len(got) > filenames.MaxBytes || !strings.HasSuffix(got, ".mp4") || strings.ContainsRune(got, '\uFFFD') {
		t.Errorf("bad cut: %d bytes, %q", len(got), got)
	}
}

func TestDefaultsFolderErrorsAreListLevel(t *testing.T) {
	_, ps := Parse([]byte(`{"defaults":{"folder":"../escape"},"items":[{"url":"https://a.test/v"}]}`))
	if p := find(ps, -1, "defaults.folder"); p == nil || p.Severity != Error {
		t.Fatalf("want a list-level error, got %v", ps)
	}
}

func TestHeaderRules(t *testing.T) {
	l, ps := Parse([]byte(`{"items":[{"url":"https://a.test/v","headers":{"Range":"bytes=0-","accept-encoding":"gzip","X-Ok":"1"}}]}`))
	if l == nil {
		t.Fatalf("managed headers are warnings, not errors: %v", ps)
	}
	if p := find(ps, 0, "headers.Range"); p == nil || p.Severity != Warning {
		t.Errorf("want a warning for Range, got %v", ps)
	}
	if _, ok := l.Items[0].Headers["Accept-Encoding"]; ok {
		t.Error("Accept-Encoding should be dropped: hubdl sets it")
	}
	if l.Items[0].Headers["X-Ok"] != "1" {
		t.Errorf("headers = %v", l.Items[0].Headers)
	}

	_, ps = Parse([]byte(`{"items":[{"url":"https://a.test/v","headers":{"Bad Name":"1","X-Inject":"a\r\nHost: evil"}}]}`))
	if p := find(ps, 0, "headers.Bad Name"); p == nil || p.Severity != Error {
		t.Errorf("want an error for an invalid header name, got %v", ps)
	}
	if p := find(ps, 0, "headers.X-Inject"); p == nil || p.Severity != Error {
		t.Errorf("want an error for CR/LF in a value, got %v", ps)
	}
}

func TestCredentialsAreFlagged(t *testing.T) {
	l, ps := mustParse(t, `{"items":[
	  {"url":"https://a.test/1","headers":{"cookie":"sid=1"}},
	  {"url":"https://a.test/2","cookies":[{"name":"sid","value":"2","domain":"a.test"}]},
	  {"url":"https://a.test/3","headers":{"Authorization":"Bearer x"}}
	]}`)
	if !l.IncludesCredentials {
		t.Error("IncludesCredentials should be true after import")
	}
	p := find(ps, -1, "includesCredentials")
	if p == nil || p.Severity != Warning || !strings.Contains(p.Message, "3 items") {
		t.Errorf("want one list-level warning naming 3 items, got %v", ps)
	}

	_, ps = mustParse(t, `{"includesCredentials":true,"items":[{"url":"https://a.test/1","headers":{"Cookie":"sid=1"}}]}`)
	if len(ps) != 0 {
		t.Errorf("declared credentials need no warning, got %v", ps)
	}
}

func TestCookieRules(t *testing.T) {
	_, ps := Parse([]byte(`{"items":[{"url":"https://a.test/v","cookies":[{"name":"","value":"1"},{"name":"a","value":"x; b=2"}]}]}`))
	if p := find(ps, 0, "cookies[0].name"); p == nil || p.Severity != Error {
		t.Errorf("want an error for an empty name, got %v", ps)
	}
	if p := find(ps, 0, "cookies[1].value"); p == nil || p.Severity != Error {
		t.Errorf("want an error for ';' in a value, got %v", ps)
	}
}

func TestNumbersAndHashes(t *testing.T) {
	_, ps := Parse([]byte(`{"items":[
	  {"url":"https://a.test/1","size":-1},
	  {"url":"https://a.test/2","expect":{"sha256":"nothex"}},
	  {"url":"https://a.test/3","expect":{"size":-5}},
	  {"url":"https://a.test/4.m3u8","expect":{"duration":-2}}
	]}`))
	for i, field := range []string{"size", "expect.sha256", "expect.size", "expect.duration"} {
		if p := find(ps, i, field); p == nil || p.Severity != Error {
			t.Errorf("items[%d].%s: want an error, got %v", i, field, ps)
		}
	}
}

func TestWrongJSONTypesAreReportedPerItem(t *testing.T) {
	_, ps := Parse([]byte(`{"items":[{"url":5},{"url":"https://a.test/v","size":"big"},"just a string",{"url":"https://a.test/ok"}]}`))
	if p := find(ps, 0, "url"); p == nil || p.Severity != Error {
		t.Errorf("items[0].url: got %v", ps)
	}
	if p := find(ps, 1, "size"); p == nil || p.Severity != Error {
		t.Errorf("items[1].size: got %v", ps)
	}
	if p := find(ps, 2, ""); p == nil || !strings.Contains(p.Message, "object") {
		t.Errorf("items[2]: got %v", ps)
	}
	if len(ps) != 3 {
		t.Errorf("want exactly 3 problems, got %v", ps)
	}
}

func TestListLevelErrors(t *testing.T) {
	cases := map[string]string{
		`{"items":[`:   "",      // broken JSON
		`[1,2]`:        "",      // not an object
		`{}`:           "items", // no items
		`{"items":[]}`: "items", // empty
		`{"format":"other","items":[{"url":"https://a.test/v"}]}`: "format",
		`{"version":2,"items":[{"url":"https://a.test/v"}]}`:      "version",
	}
	for src, field := range cases {
		l, ps := Parse([]byte(src))
		if l != nil {
			t.Errorf("%s: want no list", src)
		}
		if p := find(ps, -1, field); p == nil || p.Severity != Error {
			t.Errorf("%s: want a list-level error on %q, got %v", src, field, ps)
		}
	}
}

func TestSyntaxErrorsSayWhere(t *testing.T) {
	_, ps := Parse([]byte("{\n  \"items\": [\n    {\"url\": \"https://a.test/v\",}\n  ]\n}"))
	if len(ps) != 1 || !strings.Contains(ps[0].Message, "line 3") {
		t.Fatalf("want the line number, got %v", ps)
	}
}

func TestDuplicateURLsAreWarnings(t *testing.T) {
	_, ps := mustParse(t, `{"items":[{"url":"https://a.test/v"},{"url":"https://a.test/w"},{"url":"https://a.test/v"}]}`)
	p := find(ps, 2, "url")
	if p == nil || p.Severity != Warning || !strings.Contains(p.Message, "items[0]") {
		t.Errorf("want a duplicate warning pointing at items[0], got %v", ps)
	}
}

func TestBadPageIsDroppedWithWarning(t *testing.T) {
	l, ps := mustParse(t, `{"items":[{"url":"https://a.test/v","page":"javascript:alert(1)"}]}`)
	if p := find(ps, 0, "page"); p == nil || p.Severity != Warning {
		t.Errorf("want a warning, got %v", ps)
	}
	if l.Items[0].Page != "" {
		t.Errorf("page should be cleared, got %q", l.Items[0].Page)
	}
}

func TestProblemString(t *testing.T) {
	got := Problem{Item: 3, Field: "url", Severity: Error, Message: "boom"}.String()
	if got != "error   items[3].url: boom" {
		t.Errorf("got %q", got)
	}
	got = Problem{Item: -1, Field: "version", Severity: Warning, Message: "hm"}.String()
	if got != "warning version: hm" {
		t.Errorf("got %q", got)
	}
}

const credList = `{"includesCredentials":true,"items":[
  {"url":"https://a.test/1","headers":{"Cookie":"sid=1","Referer":"https://a.test/","Authorization":"Bearer x"},
   "cookies":[{"name":"sid","value":"1"}]}
]}`

func TestExportStripsCredentialsByDefault(t *testing.T) {
	l, _ := mustParse(t, credList)
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	out, err := Export(l, false, now)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, secret := range []string{"Cookie", "Authorization", "sid", "Bearer"} {
		if strings.Contains(s, secret) {
			t.Errorf("export without opt-in contains %q:\n%s", secret, s)
		}
	}
	if !strings.Contains(s, `"Referer"`) || !strings.Contains(s, `"includesCredentials": false`) ||
		!strings.Contains(s, `"createdAt": "2026-11-03T12:00:00Z"`) {
		t.Errorf("export is missing expected fields:\n%s", s)
	}
	if l.Items[0].Headers["Cookie"] != "sid=1" {
		t.Error("Export must not modify the list it was given")
	}
}

func TestExportWithOptInKeepsCredentials(t *testing.T) {
	l, _ := mustParse(t, credList)
	out, err := Export(l, true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	back, ps := Parse(out)
	if back == nil || len(ps) != 0 {
		t.Fatalf("exported list does not re-parse cleanly: %v", ps)
	}
	h := back.Items[0].Headers
	if !back.IncludesCredentials || h["Cookie"] != "sid=1" || h["Authorization"] != "Bearer x" || len(back.Items[0].Cookies) != 1 {
		t.Errorf("credentials lost: %+v", back.Items[0])
	}
}

// The example lists shipped in tests/fixtures/lists/ must stay true to their names.
func TestShippedExamples(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "..", "tests", "fixtures", "lists")
	for name, wantOK := range map[string]bool{"minimal.json": true, "example.json": true, "broken.json": false} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		l, ps := Parse(data)
		if (l != nil) != wantOK {
			t.Errorf("%s: valid=%v, want %v; problems: %v", name, l != nil, wantOK, ps)
		}
	}
}

func TestSeverityRoundTrips(t *testing.T) {
	for _, s := range []Severity{Error, Warning} {
		text, _ := s.MarshalText()
		var back Severity = -1
		if err := back.UnmarshalText(text); err != nil || back != s {
			t.Fatalf("%v: got %v, %v", s, back, err)
		}
	}
	var s Severity
	if err := s.UnmarshalText([]byte("fatal")); err == nil {
		t.Fatal("an unknown severity decoded")
	}
}

// T20: Export and the extension's lib/listformat.js write the same bytes for the same list, with and without
// credentials (src/extensions/media_sniffer/tests/list_format.test.js checks the same files), and what they write passes Parse,
// which is what hubdl validate runs, with no problem at all. HUBDL_UPDATE_GOLDEN=1 rewrites the files.
func TestExportMatchesTheSharedFixtures(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "..", "tests", "fixtures", "lists")
	src, err := os.ReadFile(filepath.Join(dir, "export_source.json"))
	if err != nil {
		t.Fatal(err)
	}
	var l List
	if err := json.Unmarshal(src, &l); err != nil { // as the list stands, not as Parse would clean it
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 7, 10, 30, 0, 0, time.UTC)
	for file, withCredentials := range map[string]bool{"exported.json": false, "exported_credentials.json": true} {
		got, err := Export(&l, withCredentials, now)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, file)
		if os.Getenv("HUBDL_UPDATE_GOLDEN") == "1" {
			if err := os.WriteFile(path, got, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")) // a Windows checkout may add CRs
		if !bytes.Equal(got, want) {
			t.Fatalf("%s: Export wrote\n%s\nwant\n%s", file, got, want)
		}
		parsed, problems := Parse(want)
		if len(problems) != 0 || parsed == nil {
			t.Fatalf("%s: validate found %v", file, problems)
		}
		secret := bytes.Contains(want, []byte("secret"))
		if parsed.IncludesCredentials != withCredentials || secret != withCredentials {
			t.Fatalf("%s: includesCredentials %v, holds a secret %v", file, parsed.IncludesCredentials, secret)
		}
	}
}

// T20: a credential that is only in the defaults still makes the export say it holds credentials, and a
// URL keeps its "&".
func TestExportCountsCredentialsInTheDefaults(t *testing.T) {
	l := &List{Defaults: Defaults{Headers: map[string]string{"Cookie": "sid=1"}}, Items: []Item{{URL: "https://a.example/v.mp4?a=1&b=2"}}}
	out, err := Export(l, true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	parsed, problems := Parse(out)
	if len(problems) != 0 || parsed == nil || !parsed.IncludesCredentials {
		t.Fatalf("problems %v:\n%s", problems, out)
	}
	if !bytes.Contains(out, []byte(`"https://a.example/v.mp4?a=1&b=2"`)) {
		t.Fatalf("the URL was escaped:\n%s", out)
	}
}

// T22: the extension's import (lib/listformat.js parseList) finds the same problems as Parse, hubdl validate's
// check: the same item, field and severity, for every fixture below. Go writes them to
// tests/fixtures/lists/problems.json (HUBDL_UPDATE_GOLDEN=1); src/extensions/media_sniffer/tests/list_format.test.js checks against it.
// The messages may be worded apart; where a problem is found must not.
func TestProblemsMatchTheSharedFixtures(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "..", "tests", "fixtures", "lists")
	type where struct {
		Item     int    `json:"item"`
		Field    string `json:"field"`
		Severity string `json:"severity"`
	}
	got := map[string][]where{}
	for _, name := range []string{"broken.json", "odd.json", "types.json", "truncated.json", "minimal.json", "example.json", "export_source.json", "wrong_format.json"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		_, problems := Parse(data)
		list := []where{}
		for _, p := range problems {
			list = append(list, where{p.Item, p.Field, p.Severity.String()})
		}
		got[name] = list
	}
	out, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	out = append(out, '\n')
	path := filepath.Join(dir, "problems.json")
	if os.Getenv("HUBDL_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, out, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))) {
		t.Fatalf("Parse found\n%s\nwant\n%s", out, want)
	}
}
