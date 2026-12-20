// SPDX-License-Identifier: GPL-3.0-or-later

package bridge

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
)

// frame builds what Chrome sends: a 32-bit length in native byte order, then the bytes.
func frame(body string) []byte {
	out := binary.NativeEndian.AppendUint32(nil, uint32(len(body)))
	return append(out, body...)
}

func TestMessagesRoundTripUpTo1MB(t *testing.T) {
	big := `{"pad":"` + strings.Repeat("x", MaxOut-len(`{"pad":""}`)) + `"}` // exactly 1 MiB
	for _, body := range []string{`{}`, `{"type":"hello","id":1}`, `"héllo ✓"`, big} {
		var pipe bytes.Buffer
		w := NewWriter(&pipe)
		if err := w.Write([]byte(body)); err != nil {
			t.Fatalf("write %d bytes: %v", len(body), err)
		}
		if got := binary.NativeEndian.Uint32(pipe.Bytes()); got != uint32(len(body)) {
			t.Fatalf("length prefix %d, want %d", got, len(body))
		}
		got, err := ReadMessage(&pipe, MaxIn)
		if err != nil || string(got) != body {
			t.Fatalf("read back %d bytes (%v), want the %d written", len(got), err, len(body))
		}
		if _, err := ReadMessage(&pipe, MaxIn); err != io.EOF {
			t.Fatalf("after the last message: %v, want io.EOF", err)
		}
	}
}

// Chrome drops the connection when a host sends more than 1 MB, so the writer refuses first.
func TestWriterRefusesOver1MB(t *testing.T) {
	var pipe bytes.Buffer
	w := NewWriter(&pipe)
	body := `"` + strings.Repeat("x", MaxOut-1) + `"`
	if err := w.Write([]byte(body)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("1 MiB + 1: %v, want ErrTooLarge", err)
	}
	if pipe.Len() != 0 {
		t.Fatalf("%d bytes reached Chrome", pipe.Len())
	}
	if err := w.Send(map[string]string{"pad": strings.Repeat("y", MaxOut)}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Send of a big value: %v, want ErrTooLarge", err)
	}
}

func TestReadMessageErrors(t *testing.T) {
	// A message over the limit is skipped, so the next one still reads.
	in := bytes.NewReader(append(frame(`{"a":"`+strings.Repeat("z", 100)+`"}`), frame(`{"next":1}`)...))
	if _, err := ReadMessage(in, 50); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the limit: %v, want ErrTooLarge", err)
	}
	if got, err := ReadMessage(in, 50); err != nil || string(got) != `{"next":1}` {
		t.Fatalf("after skipping: %q, %v", got, err)
	}

	for name, data := range map[string][]byte{
		"half a length": {3, 0},
		"short body":    frame(`{"cut":true}`)[:8],
		"length only":   frame(`{"cut":true}`)[:4], // no body byte at all: still not a clean close
	} {
		if _, err := ReadMessage(bytes.NewReader(data), MaxIn); err == nil || err == io.EOF {
			t.Errorf("%s: %v, want an error other than io.EOF", name, err)
		}
	}
	if _, err := ReadMessage(bytes.NewReader(nil), MaxIn); err != io.EOF {
		t.Fatalf("closed pipe: %v, want io.EOF", err)
	}
}

// Messages written at the same time come out whole, never interleaved.
func TestWriterIsSafeForConcurrentUse(t *testing.T) {
	var pipe bytes.Buffer
	w := NewWriter(&pipe)
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.Send(map[string]any{"i": i, "pad": strings.Repeat("p", 10000)})
		}()
	}
	wg.Wait()
	seen := map[int]bool{}
	for {
		msg, err := ReadMessage(&pipe, MaxIn)
		if err == io.EOF {
			break
		}
		var m struct{ I int }
		if err != nil || json.Unmarshal(msg, &m) != nil {
			t.Fatalf("message %d broken: %v", len(seen), err)
		}
		seen[m.I] = true
	}
	if len(seen) != 50 {
		t.Fatalf("%d messages, want 50", len(seen))
	}
}
