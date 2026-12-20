// SPDX-License-Identifier: GPL-3.0-or-later

// Package bridge is the engine's side of Chrome: the native messaging framing, the relay that
// `hubdl native-host` runs (spec assumption 3), and the host registration of `hubdl install`.
package bridge

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// Chrome's limits (developer.chrome.com, "Native messaging"): a message from the host may be at
// most 1 MB, and one to the host at most 4 GB. We accept far less: the largest thing the
// extension sends is a list, and the engine takes at most 32 MiB of body.
const (
	MaxOut = 1 << 20
	MaxIn  = 64 << 20
)

// ErrTooLarge: a message over the limit. ReadMessage skips the message, so the stream stays usable.
var ErrTooLarge = errors.New("native message too large")

// ReadMessage reads one message: a 32-bit length in native byte order, then that many bytes of
// UTF-8 JSON. io.EOF means Chrome closed the pipe between two messages; anything else that cuts a
// message short is an error.
func ReadMessage(r io.Reader, limit int) ([]byte, error) {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		if err == io.EOF {
			return nil, io.EOF
		}
		return nil, fmt.Errorf("native message length: %w", err)
	}
	size := int64(binary.NativeEndian.Uint32(head[:]))
	if size > int64(limit) {
		if _, err := io.CopyN(io.Discard, r, size); err != nil {
			return nil, fmt.Errorf("skipping a native message of %d bytes: %w", size, err)
		}
		return nil, fmt.Errorf("%w: %d bytes, at most %d", ErrTooLarge, size, limit)
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(r, body); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return nil, fmt.Errorf("native message body: %w", err)
	}
	return body, nil
}

// Writer writes messages to Chrome. It is safe for concurrent use: the relay answers requests and
// forwards events from several goroutines, and each message must reach the pipe whole.
type Writer struct {
	mu sync.Mutex
	w  io.Writer
}

func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

// Write sends one message, which must already be JSON. Header and body go out in one write.
func (w *Writer) Write(msg []byte) error {
	if len(msg) > MaxOut {
		return fmt.Errorf("%w: %d bytes, Chrome takes at most %d", ErrTooLarge, len(msg), MaxOut)
	}
	buf := binary.NativeEndian.AppendUint32(make([]byte, 0, 4+len(msg)), uint32(len(msg)))
	buf = append(buf, msg...)
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err := w.w.Write(buf)
	return err
}

// Send sends v as JSON.
func (w *Writer) Send(v any) error {
	msg, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return w.Write(msg)
}
