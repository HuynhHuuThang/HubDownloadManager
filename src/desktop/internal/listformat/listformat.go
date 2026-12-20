// SPDX-License-Identifier: GPL-3.0-or-later

// Package listformat reads, checks and writes HubDownload's JSON list format
// (contract 1 in docs/spec/v1.md). Everything in a list is untrusted: Parse
// validates and sanitizes it and reports every problem, not just the first.
package listformat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	Format  = "hubdownload.list"
	Version = 1
)

type List struct {
	Format              string    `json:"format"`
	Version             int       `json:"version"`
	CreatedAt           time.Time `json:"createdAt,omitzero"`
	IncludesCredentials bool      `json:"includesCredentials"`
	Defaults            Defaults  `json:"defaults,omitzero"`
	Items               []Item    `json:"items"`
}

// Defaults fill in fields that an item leaves empty.
type Defaults struct {
	Folder  string            `json:"folder,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

type Item struct {
	URL         string            `json:"url"`
	Page        string            `json:"page,omitempty"`
	Title       string            `json:"title,omitempty"`
	FileName    string            `json:"fileName,omitempty"`
	Folder      string            `json:"folder,omitempty"` // relative, "/" separated
	ContentType string            `json:"contentType,omitempty"`
	Size        int64             `json:"size,omitempty"`
	CapturedAt  time.Time         `json:"capturedAt,omitzero"`
	ExpiresAt   time.Time         `json:"expiresAt,omitzero"`
	Headers     map[string]string `json:"headers,omitempty"` // canonical names, e.g. "User-Agent"
	Cookies     []Cookie          `json:"cookies,omitempty"`
	Expect      *Expect           `json:"expect,omitempty"`
}

type Cookie struct {
	Name     string    `json:"name"`
	Value    string    `json:"value"`
	Domain   string    `json:"domain,omitempty"`
	Path     string    `json:"path,omitempty"`
	Expires  time.Time `json:"expires,omitzero"`
	Secure   bool      `json:"secure,omitempty"`
	HTTPOnly bool      `json:"httpOnly,omitempty"`
}

// Expect is what the finished file must match, or the job fails.
type Expect struct {
	Size   int64  `json:"size,omitempty"`
	SHA256 string `json:"sha256,omitempty"` // lowercase hex
	// Duration, in seconds, is for stream jobs: the joined file must be within 1 s of it (spec v2
	// contract 9).
	Duration float64 `json:"duration,omitempty"`
}

type Severity int

const (
	Error   Severity = iota // the list is rejected
	Warning                 // the list loads; something was changed or looks wrong
)

func (s Severity) String() string {
	if s == Warning {
		return "warning"
	}
	return "error"
}

func (s Severity) MarshalText() ([]byte, error) { return []byte(s.String()), nil }

// UnmarshalText reads what MarshalText writes, so API clients can decode problems.
func (s *Severity) UnmarshalText(text []byte) error {
	switch string(text) {
	case "error":
		*s = Error
	case "warning":
		*s = Warning
	default:
		return fmt.Errorf("unknown severity %q", text)
	}
	return nil
}

// Problem is one finding. Item is the index in "items", or -1 for the list itself.
type Problem struct {
	Item     int      `json:"item"`
	Field    string   `json:"field"`
	Severity Severity `json:"severity"`
	Message  string   `json:"message"`
}

// String renders "error   items[3].url: message"; the padding lines up errors and warnings.
func (p Problem) String() string {
	where := p.Field
	if p.Item >= 0 {
		where = fmt.Sprintf("items[%d]", p.Item)
		if p.Field != "" {
			where += "." + p.Field
		}
	}
	if where == "" {
		where = "list"
	}
	return fmt.Sprintf("%-7s %s: %s", p.Severity, where, p.Message)
}

func HasErrors(ps []Problem) bool {
	return slices.ContainsFunc(ps, func(p Problem) bool { return p.Severity == Error })
}

// managedHeaders are set by the downloader itself; a list must not override them.
var managedHeaders = map[string]bool{
	"Host": true, "Connection": true, "Content-Length": true, "Range": true, "If-Range": true,
	"Accept-Encoding": true, "Transfer-Encoding": true, "Te": true, "Upgrade": true,
	"Keep-Alive": true, "Proxy-Connection": true,
}

var (
	tokenRE  = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$") // RFC 9110 token
	sha256RE = regexp.MustCompile("^[0-9a-f]{64}$")
)

// checker collects problems while Parse walks the list.
type checker struct{ problems []Problem }

func (c *checker) add(sev Severity, item int, field, format string, args ...any) {
	c.problems = append(c.problems, Problem{Item: item, Field: field, Severity: sev, Message: fmt.Sprintf(format, args...)})
}

// Parse reads a list, applies defaults and sanitizes every item. It resolves Defaults into
// each item, so callers never need to look at Defaults. If any problem is an Error, the
// returned list is nil; warnings come back with a usable list.
func Parse(data []byte) (*List, []Problem) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}) // Notepad's UTF-8 byte order mark
	var raw struct {
		Format              string            `json:"format"`
		Version             int               `json:"version"`
		CreatedAt           time.Time         `json:"createdAt"`
		IncludesCredentials bool              `json:"includesCredentials"`
		Defaults            Defaults          `json:"defaults"`
		Items               []json.RawMessage `json:"items"` // decoded one by one, so one bad item can't hide the others
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		field, msg := describeJSONError(data, err)
		return nil, []Problem{{Item: -1, Field: field, Severity: Error, Message: msg}}
	}

	var c checker
	if raw.Format != "" && raw.Format != Format {
		c.add(Error, -1, "format", "is %q, want %q", raw.Format, Format)
	}
	if raw.Version < 0 || raw.Version > Version {
		c.add(Error, -1, "version", "is %d; this hubdl reads version %d", raw.Version, Version)
	}
	if len(raw.Items) == 0 {
		c.add(Error, -1, "items", "the list has no items")
	}
	defFolder := c.folder(-1, "defaults.folder", raw.Defaults.Folder)
	defHeaders := c.headers(-1, "defaults.headers", raw.Defaults.Headers)

	l := &List{Format: Format, Version: Version, CreatedAt: raw.CreatedAt, IncludesCredentials: raw.IncludesCredentials}
	firstSeen := map[string]int{}
	withCredentials := 0
	for i, data := range raw.Items {
		var it Item
		if err := json.Unmarshal(data, &it); err != nil {
			field, msg := describeJSONError(data, err)
			c.add(Error, i, field, "%s", msg)
			continue
		}
		it = c.item(i, it, defFolder, defHeaders)
		if first, dup := firstSeen[it.URL]; dup && it.URL != "" {
			c.add(Warning, i, "url", "same URL as items[%d]", first)
		} else {
			firstSeen[it.URL] = i
		}
		if HasCredentials(it) {
			withCredentials++
		}
		l.Items = append(l.Items, it)
	}
	if withCredentials > 0 {
		if !raw.IncludesCredentials {
			c.add(Warning, -1, "includesCredentials", "is false, but %d items hold Cookie, Authorization or cookies; "+
				"they are kept and will be stored encrypted", withCredentials)
		}
		l.IncludesCredentials = true
	}

	if HasErrors(c.problems) {
		return nil, c.problems
	}
	return l, c.problems
}

// item checks one decoded item and returns it sanitized, with defaults applied.
func (c *checker) item(i int, it Item, defFolder string, defHeaders map[string]string) Item {
	it.URL = strings.TrimSpace(it.URL)
	if msg := checkURL(it.URL); msg != "" {
		c.add(Error, i, "url", "%s", msg)
	}
	if it.Page != "" {
		if msg := checkURL(strings.TrimSpace(it.Page)); msg != "" {
			c.add(Warning, i, "page", "%s; ignored", msg)
			it.Page = ""
		}
	}

	if name, changed, err := cleanFileName(it.FileName); err != nil {
		c.add(Error, i, "fileName", "%q %v", it.FileName, err)
	} else {
		if changed {
			c.add(Warning, i, "fileName", "changed %q to %q for Windows", it.FileName, name)
		}
		it.FileName = name
	}
	if it.Folder == "" {
		it.Folder = defFolder
	} else {
		it.Folder = c.folder(i, "folder", it.Folder)
	}

	own := c.headers(i, "headers", it.Headers)
	merged := maps.Clone(defHeaders)
	if merged == nil && len(own) > 0 {
		merged = map[string]string{}
	}
	maps.Copy(merged, own) // the item's own values win
	it.Headers = merged

	for j, ck := range it.Cookies {
		if ck.Name == "" || strings.ContainsAny(ck.Name, "=;, \t\r\n") {
			c.add(Error, i, fmt.Sprintf("cookies[%d].name", j), "%q is not a valid cookie name", ck.Name)
		}
		if strings.ContainsAny(ck.Value, ";\r\n\x00") {
			c.add(Error, i, fmt.Sprintf("cookies[%d].value", j), "must not contain ';', CR, LF or NUL")
		}
	}

	if it.Size < 0 {
		c.add(Error, i, "size", "must not be negative")
	}
	if it.Expect != nil {
		if it.Expect.Size < 0 {
			c.add(Error, i, "expect.size", "must not be negative")
		}
		it.Expect.SHA256 = strings.ToLower(strings.TrimSpace(it.Expect.SHA256))
		if it.Expect.SHA256 != "" && !sha256RE.MatchString(it.Expect.SHA256) {
			c.add(Error, i, "expect.sha256", "must be 64 hex characters")
		}
		if it.Expect.Duration < 0 {
			c.add(Error, i, "expect.duration", "must not be negative")
		}
	}
	return it
}

func (c *checker) folder(i int, field, s string) string {
	clean, changed, err := cleanFolder(s)
	if err != nil {
		c.add(Error, i, field, "%q %v", s, err)
		return ""
	}
	if changed {
		c.add(Warning, i, field, "changed %q to %q for Windows", s, clean)
	}
	return clean
}

// headers returns h with canonical names, minus the headers hubdl manages itself.
func (c *checker) headers(i int, field string, h map[string]string) map[string]string {
	if len(h) == 0 {
		return nil
	}
	out := make(map[string]string, len(h))
	for _, name := range slices.Sorted(maps.Keys(h)) { // sorted, so problems come out in a stable order
		value := h[name]
		canon := http.CanonicalHeaderKey(name)
		switch {
		case !tokenRE.MatchString(name):
			c.add(Error, i, field+"."+name, "is not a valid header name")
		case strings.ContainsAny(value, "\r\n\x00"):
			c.add(Error, i, field+"."+canon, "value must not contain CR, LF or NUL")
		case managedHeaders[canon]:
			c.add(Warning, i, field+"."+canon, "is set by hubdl itself; ignored")
		default:
			out[canon] = value
		}
	}
	return out
}

// checkURL returns "" for an absolute http(s) URL, or what is wrong with it.
func checkURL(s string) string {
	if s == "" {
		return "is required"
	}
	u, err := url.Parse(s)
	if err != nil {
		return "is not a valid URL"
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	case "":
		return "must be an absolute http or https URL"
	default:
		return fmt.Sprintf("scheme %q is not allowed; use http or https", u.Scheme)
	}
	if u.Host == "" {
		return "has no host"
	}
	return ""
}

// HasCredentials reports whether an item carries a cookie or an Authorization header. Header names
// are compared without case, so a record built by hand can't slip one past the check.
func HasCredentials(it Item) bool {
	if len(it.Cookies) > 0 {
		return true
	}
	for name, value := range it.Headers {
		if value != "" && (strings.EqualFold(name, "Cookie") || strings.EqualFold(name, "Authorization")) {
			return true
		}
	}
	return false
}

// describeJSONError turns encoding/json errors into a field name and a message a person can act on.
func describeJSONError(data []byte, err error) (field, msg string) {
	var syn *json.SyntaxError
	var typ *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syn):
		line, col := lineCol(data, syn.Offset)
		return "", fmt.Sprintf("not valid JSON at line %d, column %d: %v", line, col, syn)
	case errors.As(err, &typ) && typ.Field == "":
		return "", fmt.Sprintf("must be a JSON object, not %s", typ.Value)
	case errors.As(err, &typ):
		return typ.Field, fmt.Sprintf("want %s, got %s", jsonKind(typ.Type), typ.Value)
	default: // e.g. a time that isn't RFC 3339
		return "", err.Error()
	}
}

// jsonKind names a Go type the way a JSON file writer thinks of it.
func jsonKind(t reflect.Type) string {
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return "a number"
	case reflect.Bool:
		return "true or false"
	case reflect.Slice, reflect.Array:
		return "an array"
	case reflect.Struct, reflect.Map:
		return "an object"
	default:
		return "a string"
	}
}

// lineCol converts a byte offset into a 1-based line and column.
func lineCol(data []byte, offset int64) (line, col int) {
	before := data[:min(int(offset), len(data))]
	line = bytes.Count(before, []byte("\n")) + 1
	col = len(before) - bytes.LastIndexByte(before, '\n')
	return line, col
}

// Export writes l as a list file. Without withCredentials it strips Cookie and Authorization
// headers and cookies. It never modifies l. The extension's lib/listformat.js follows the same rules,
// byte for byte: both are checked against tests/fixtures/lists/exported*.json (T20).
func Export(l *List, withCredentials bool, now time.Time) ([]byte, error) {
	out := List{
		Format:    Format,
		Version:   Version,
		CreatedAt: now.UTC(),
		Defaults:  Defaults{Folder: l.Defaults.Folder, Headers: exportHeaders(l.Defaults.Headers, withCredentials)},
		Items:     make([]Item, len(l.Items)),
	}
	// Parse applies the defaults to every item, so a credential there is every item's (T20).
	out.IncludesCredentials = HasCredentials(Item{Headers: out.Defaults.Headers})
	for i, it := range l.Items {
		it.Headers = exportHeaders(it.Headers, withCredentials)
		if withCredentials {
			it.Cookies = slices.Clone(it.Cookies)
		} else {
			it.Cookies = nil
		}
		out.Items[i] = it
		out.IncludesCredentials = out.IncludesCredentials || HasCredentials(it)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // a list is read by people: a URL keeps its "&", not "&"
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil { // Encode ends with a newline
		return nil, fmt.Errorf("export list: %w", err)
	}
	return buf.Bytes(), nil
}

func exportHeaders(h map[string]string, withCredentials bool) map[string]string {
	out := maps.Clone(h)
	if !withCredentials {
		maps.DeleteFunc(out, func(name, _ string) bool {
			return strings.EqualFold(name, "Cookie") || strings.EqualFold(name, "Authorization")
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
