// SPDX-License-Identifier: GPL-3.0-or-later

package stream

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

// encrypt is what an HLS packager does: AES-128-CBC with PKCS#7 padding.
func encrypt(key, iv, data []byte) []byte {
	pad := aes.BlockSize - len(data)%aes.BlockSize
	padded := append(bytes.Clone(data), bytes.Repeat([]byte{byte(pad)}, pad)...)
	block, _ := aes.NewCipher(key)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)
	return out
}

var (
	key1 = []byte("0123456789abcdef")
	key2 = []byte("fedcba9876543210")
)

func TestDecrypt(t *testing.T) {
	iv := []byte("IV-sixteen-bytes")
	for _, n := range []int{1, 15, 16, 17, 188 * 100} { // every padding length, and a TS-sized piece
		clear := bytes.Repeat([]byte{0x47, 1, 2, 3}, n)[:n]
		got, err := Decrypt(key1, iv, encrypt(key1, iv, clear))
		if err != nil || !bytes.Equal(got, clear) {
			t.Fatalf("%d bytes: %v", n, err)
		}
	}
	enc := encrypt(key1, iv, []byte("some video bytes"))
	if _, err := Decrypt(key2, iv, enc); err == nil {
		t.Error("the wrong key decrypted without an error")
	}
	if _, err := Decrypt(key1, iv, enc[:len(enc)-1]); err == nil {
		t.Error("a piece that isn't whole blocks decrypted")
	}
	if _, err := Decrypt(key1, iv, nil); err == nil {
		t.Error("an empty piece decrypted")
	}
}

// RFC 8216 5.2: without an IV attribute, the IV is the media sequence number, big-endian, 16 bytes.
func TestIV(t *testing.T) {
	want := []byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x01, 0x02}
	if got := IV(Piece{Sequence: 0x0102, Key: &Key{Method: "AES-128"}}); !bytes.Equal(got, want) {
		t.Errorf("IV from the sequence = %x, want %x", got, want)
	}
	given := []byte("IV-sixteen-bytes")
	if got := IV(Piece{Sequence: 7, Key: &Key{IV: given}}); !bytes.Equal(got, given) {
		t.Errorf("IV from the playlist = %x", got)
	}
}

// A key is fetched once per URI however many pieces ask at once, and must be 16 bytes; a data:
// URI needs no fetch.
func TestKeys(t *testing.T) {
	var fetched atomic.Int32
	k := &Keys{Fetch: func(_ context.Context, uri string) ([]byte, error) {
		fetched.Add(1)
		switch uri {
		case "https://k/1":
			return key1, nil
		case "https://k/short":
			return []byte("<html>"), nil
		}
		return nil, errors.New("server answered 403 Forbidden")
	}}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if key, err := k.Get(context.Background(), "https://k/1"); err != nil || !bytes.Equal(key, key1) {
				t.Errorf("Get = %q, %v", key, err)
			}
		})
	}
	wg.Wait()
	if n := fetched.Load(); n != 1 {
		t.Errorf("the key was fetched %d times; once is enough", n)
	}
	if _, err := k.Get(context.Background(), "https://k/short"); err == nil || err.Error() != "k: the key is 6 bytes, not 16 (a login page?)" {
		t.Errorf("a 6-byte key: %v", err)
	}
	if _, err := k.Get(context.Background(), "https://k/locked"); err == nil {
		t.Error("a refused key gave no error")
	}
	before := fetched.Load()
	data := "data:text/plain;base64," + base64.StdEncoding.EncodeToString(key2)
	if key, err := k.Get(context.Background(), data); err != nil || !bytes.Equal(key, key2) || fetched.Load() != before {
		t.Errorf("data: key = %q, %v (fetched %d more)", key, err, fetched.Load()-before)
	}
}

// encryptedPlan is three pieces: the first two under key 1 with the playlist's IV, the third under
// key 2 with the sequence number as its IV; plus their clear bytes.
func encryptedPlan() (*Plan, map[string][]byte, [][]byte) {
	iv := []byte("IV-sixteen-bytes")
	clear := [][]byte{bytes.Repeat([]byte("one "), 100), bytes.Repeat([]byte("two "), 99), bytes.Repeat([]byte("three "), 50)}
	k1, k2 := &Key{Method: "AES-128", URI: "https://keys/1", IV: iv}, &Key{Method: "AES-128", URI: "https://keys/2"}
	pieces := []Piece{
		{URI: "https://cdn/a.ts", Length: -1, Sequence: 10, Key: k1},
		{URI: "https://cdn/b.ts", Length: -1, Sequence: 11, Key: k1},
		{URI: "https://cdn/c.ts", Length: -1, Sequence: 12, Key: k2},
	}
	served := map[string][]byte{
		"https://cdn/a.ts": encrypt(key1, iv, clear[0]),
		"https://cdn/b.ts": encrypt(key1, iv, clear[1]),
		"https://cdn/c.ts": encrypt(key2, IV(pieces[2]), clear[2]),
	}
	return &Plan{Kind: "hls", Tracks: []PlanTrack{{Name: "video", Pieces: pieces}}}, served, clear
}

// servedGetter writes the served (encrypted) bytes of a piece to path, like download.Piece.
type servedGetter struct {
	served map[string][]byte
	calls  atomic.Int32
}

func (g *servedGetter) get(_ context.Context, p Piece, path string, onBytes func(int64)) (int, error) {
	g.calls.Add(1)
	onBytes(int64(len(g.served[p.URI])))
	return 1, os.WriteFile(path, g.served[p.URI], 0o644)
}

func keysFrom(fetched *atomic.Int32) *Keys {
	return &Keys{Fetch: func(_ context.Context, uri string) ([]byte, error) {
		fetched.Add(1)
		return map[string][]byte{"https://keys/1": key1, "https://keys/2": key2}[uri], nil
	}}
}

// An encrypted stream's piece files come out clear, with rotating keys and both kinds of IV; the
// encrypted downloads are removed; each key is fetched once.
func TestJobDecryptsPieces(t *testing.T) {
	p, served, clear := encryptedPlan()
	var fetched atomic.Int32
	g := &servedGetter{served: served}
	j := &Job{Plan: p, Dir: t.TempDir(), Get: g.get, Keys: keysFrom(&fetched)}
	if err := j.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i, f := range j.Files()[0] {
		got, err := os.ReadFile(f)
		if err != nil || !bytes.Equal(got, clear[i]) {
			t.Fatalf("piece %d: %v (or not the clear bytes)", i, err)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(j.Dir, "*.enc*")); len(left) != 0 {
		t.Errorf("encrypted files left: %v", left)
	}
	if n := fetched.Load(); n != 2 {
		t.Errorf("keys fetched %d times, want once each of 2", n)
	}
}

// After a restart, a piece whose encrypted download was complete is decrypted, not fetched again;
// a decrypted piece counts as done even though it is shorter than its byte range.
func TestJobDecryptsWhatAnEarlierRunLeft(t *testing.T) {
	p, served, clear := encryptedPlan()
	p.Tracks[0].Pieces[1].Length, p.Tracks[0].Pieces[1].Offset = int64(len(served["https://cdn/b.ts"])), 0
	dir := t.TempDir()
	var fetched atomic.Int32
	j := &Job{Plan: p, Dir: dir, Get: (&servedGetter{served: served}).get, Keys: keysFrom(&fetched)}
	files := j.Files()[0]
	os.WriteFile(files[0]+".enc", served["https://cdn/a.ts"], 0o644) // downloaded, not yet decrypted
	os.WriteFile(files[1], clear[1], 0o644)                          // decrypted already
	g := &servedGetter{served: served}
	j.Get = g.get
	if err := j.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := g.calls.Load(); n != 1 {
		t.Errorf("%d pieces downloaded; only piece 3 was missing", n)
	}
	for i, f := range files {
		if got, _ := os.ReadFile(f); !bytes.Equal(got, clear[i]) {
			t.Errorf("piece %d isn't the clear bytes", i)
		}
	}
}

// A key that can't be had fails the job, and says so.
func TestJobWithoutTheKey(t *testing.T) {
	p, served, _ := encryptedPlan()
	j := &Job{Plan: p, Dir: t.TempDir(), Get: (&servedGetter{served: served}).get, Keys: &Keys{
		Fetch: func(context.Context, string) ([]byte, error) { return nil, errors.New("server answered 403 Forbidden") },
	}}
	err := j.Run(context.Background()) // download.Fetch's errors start with the host; this fake's don't
	if err == nil || err.Error() != "video piece 1 of 3 (cdn): the AES-128 key: server answered 403 Forbidden" &&
		err.Error() != "video piece 2 of 3 (cdn): the AES-128 key: server answered 403 Forbidden" {
		t.Fatalf("err = %v", err)
	}
	j2 := &Job{Plan: p, Dir: t.TempDir(), Get: (&servedGetter{served: served}).get}
	if err := j2.Run(context.Background()); err == nil {
		t.Fatal("encrypted pieces without Keys")
	}
}
