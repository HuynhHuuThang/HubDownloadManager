// SPDX-License-Identifier: GPL-3.0-or-later

package stream

// AES-128 HLS (RFC 8216 section 5.2; spec v2 contract 9): each piece is encrypted with AES-128 in CBC
// mode with PKCS#7 padding. The key is a 16-byte file at the key's URI, fetched the way the
// browser's player fetches it; the IV is the playlist's, or else the piece's media sequence number.
//
// Keys live in memory only: never in a file, a job record or a log. An encrypted piece downloads to
// "<piece>.enc" and is decrypted into the piece file once it is complete, so a piece file on disk is
// always clear, and a restart can tell a decrypted piece from one still to decrypt.

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
)

// Keys fetches AES-128 keys, once per URI, and keeps them in memory for one run of a job.
type Keys struct {
	// Fetch reads the key's bytes from its URI, with the item's headers and cookies. Its errors
	// name the key's host (download.Fetch does), never the URL, which may carry a token.
	Fetch func(ctx context.Context, uri string) ([]byte, error)

	mu   sync.Mutex
	keys map[string]*keyEntry
}

type keyEntry struct {
	once sync.Once
	key  []byte
	err  error
}

// Get returns the key at uri, fetching it the first time any piece asks.
func (k *Keys) Get(ctx context.Context, uri string) ([]byte, error) {
	k.mu.Lock()
	if k.keys == nil {
		k.keys = map[string]*keyEntry{}
	}
	e, ok := k.keys[uri]
	if !ok {
		e = &keyEntry{}
		k.keys[uri] = e
	}
	k.mu.Unlock()
	e.once.Do(func() {
		var key []byte
		var err error
		if strings.HasPrefix(uri, "data:") {
			key, err = dataURI(uri)
		} else {
			key, err = k.Fetch(ctx, uri)
		}
		switch {
		case err != nil:
			e.err = err
		case len(key) != aes.BlockSize:
			e.err = fmt.Errorf("%s: the key is %d bytes, not 16 (a login page?)", hostOf(uri), len(key))
		default:
			e.key = key
		}
	})
	return e.key, e.err
}

// dataURI reads a key given in the playlist itself: data:[type][;base64],bytes.
func dataURI(uri string) ([]byte, error) {
	meta, data, ok := strings.Cut(strings.TrimPrefix(uri, "data:"), ",")
	if !ok {
		return nil, errors.New("a data: key URI without a comma")
	}
	if strings.HasSuffix(meta, ";base64") {
		return base64.StdEncoding.DecodeString(data)
	}
	s, err := url.PathUnescape(data)
	return []byte(s), err
}

// IV is a piece's initialization vector: the playlist's, or else its media sequence number as a
// 16-byte big-endian number.
func IV(p Piece) []byte {
	if p.Key != nil && len(p.Key.IV) == aes.BlockSize {
		return p.Key.IV
	}
	iv := make([]byte, aes.BlockSize)
	binary.BigEndian.PutUint64(iv[8:], uint64(p.Sequence))
	return iv
}

// Decrypt decrypts one AES-128 piece and removes its padding.
func Decrypt(key, iv, data []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("an encrypted piece of %d bytes, not a whole number of 16-byte blocks", len(data))
	}
	out := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, data)
	pad := int(out[len(out)-1])
	if pad < 1 || pad > aes.BlockSize || !bytes.Equal(out[len(out)-pad:], bytes.Repeat([]byte{byte(pad)}, pad)) {
		return nil, errors.New("the piece doesn't decrypt with its key (wrong key or IV?)")
	}
	return out[:len(out)-pad], nil
}

// decryptFile decrypts the downloaded piece enc into path, through path + ".tmp", and removes enc.
func decryptFile(enc, path string, key, iv []byte) error {
	data, err := os.ReadFile(enc)
	if err != nil {
		return err
	}
	clear, err := Decrypt(key, iv, data)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", clear, 0o644); err != nil {
		return err
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return err
	}
	return os.Remove(enc)
}
