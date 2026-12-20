// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
)

func TestSplitCredentials(t *testing.T) {
	it := listformat.Item{
		URL: "https://cdn.example/v.mp4",
		Headers: map[string]string{"Referer": "https://example/", "Cookie": "sid=abc", "Authorization": "Bearer xyz",
			"User-Agent": "UA"},
		Cookies: []listformat.Cookie{{Name: "theme", Value: "dark"}},
	}
	clean, sec := SplitCredentials(it)
	if listformat.HasCredentials(clean) {
		t.Fatalf("the clean item still holds credentials: %+v", clean)
	}
	if clean.Headers["Referer"] != "https://example/" || clean.Headers["User-Agent"] != "UA" || clean.URL != it.URL {
		t.Fatalf("the clean item lost other fields: %+v", clean)
	}
	if sec.Empty() || sec.Headers["Cookie"] != "sid=abc" || sec.Headers["Authorization"] != "Bearer xyz" || len(sec.Cookies) != 1 {
		t.Fatalf("secret %+v", sec)
	}
	if it.Headers["Cookie"] != "sid=abc" {
		t.Fatal("SplitCredentials changed the item it was given")
	}
	if _, sec := SplitCredentials(listformat.Item{URL: "https://x/", Headers: map[string]string{"Referer": "r"}}); !sec.Empty() {
		t.Fatalf("an item without credentials gave %+v", sec)
	}
	// Header names are matched without case, as HasCredentials does.
	if clean, sec := SplitCredentials(listformat.Item{Headers: map[string]string{"cookie": "a=1"}}); listformat.HasCredentials(clean) || sec.Empty() {
		t.Fatalf("lowercase cookie header: %+v %+v", clean, sec)
	}
}

func TestCookieHeader(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	sec := Secret{
		Headers: map[string]string{"Cookie": "sid=abc; lang=en"},
		Cookies: []listformat.Cookie{
			{Name: "theme", Value: "dark"},
			{Name: "old", Value: "gone", Expires: now.Add(-time.Minute)},
			{Name: "fresh", Value: "yes", Expires: now.Add(time.Hour)},
		},
	}
	if got := sec.CookieHeader(now); got != "sid=abc; lang=en; theme=dark; fresh=yes" {
		t.Fatalf("CookieHeader = %q", got)
	}
	if got := (Secret{}).CookieHeader(now); got != "" {
		t.Fatalf("empty secret: %q", got)
	}
}

// Acceptance (T16): the stored secret is unreadable without DPAPI; the file holds no cookie text.
func TestSecretsAreEncrypted(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("DPAPI is Windows only")
	}
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := NewID()
	sec := Secret{Headers: map[string]string{"Cookie": "session=TOPSECRET-COOKIE", "Authorization": "Bearer TOPSECRET-TOKEN"},
		Cookies: []listformat.Cookie{{Name: "c", Value: "TOPSECRET-JAR"}}}
	if err := st.SaveSecret(id, sec); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(st.Dir(), "secrets", id+".bin"))
	if err != nil {
		t.Fatal(err)
	}
	for _, plain := range []string{"TOPSECRET", "session", "Bearer", `"headers"`} {
		if bytes.Contains(data, []byte(plain)) || bytes.Contains(data, utf16(plain)) {
			t.Fatalf("the secret file holds %q in plain text", plain)
		}
	}
	got, err := st.LoadSecret(id)
	if err != nil || got.Headers["Cookie"] != sec.Headers["Cookie"] || got.Cookies[0].Value != "TOPSECRET-JAR" {
		t.Fatalf("LoadSecret = %+v, %v", got, err)
	}

	// A file changed on disk doesn't decrypt.
	data[len(data)/2] ^= 0xff
	os.WriteFile(filepath.Join(st.Dir(), "secrets", id+".bin"), data, 0o600)
	if _, err := st.LoadSecret(id); err == nil {
		t.Fatal("a damaged secret decrypted")
	}

	if err := st.DeleteSecret(id); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LoadSecret(id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after DeleteSecret: %v, want ErrNotFound", err)
	}
	if err := st.DeleteSecret(id); err != nil {
		t.Fatalf("deleting a missing secret: %v", err)
	}
	if err := st.SaveSecret("../evil", sec); err == nil {
		t.Fatal("an invalid id was accepted")
	}
}

func utf16(s string) []byte {
	var out []byte
	for _, r := range s {
		out = append(out, byte(r), 0)
	}
	return out
}

// Open makes the secrets folder and deletes temp files a crash left there.
func TestOpenCleansSecretTemps(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "secrets"), 0o700)
	leftover := filepath.Join(dir, "secrets", "x.bin.123.tmp")
	os.WriteFile(leftover, []byte("half"), 0o600)
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Fatalf("temp file left: %v", err)
	}
	if fi, err := os.Stat(filepath.Join(dir, "secrets")); err != nil || !fi.IsDir() {
		t.Fatalf("secrets folder: %v", err)
	}
}
