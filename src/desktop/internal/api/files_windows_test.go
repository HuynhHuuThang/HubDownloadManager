// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"
)

// The struct must be laid out as Windows expects, or the call reads garbage.
func TestFileOpStructLayout(t *testing.T) {
	var op shFileOpStruct
	if unsafe.Sizeof(op) != 56 || unsafe.Offsetof(op.from) != 16 || unsafe.Offsetof(op.flags) != 32 || unsafe.Offsetof(op.aborted) != 36 || unsafe.Offsetof(op.progressTitle) != 48 {
		t.Fatalf("size %d, from %d, flags %d, aborted %d, title %d", unsafe.Sizeof(op), unsafe.Offsetof(op.from), unsafe.Offsetof(op.flags), unsafe.Offsetof(op.aborted), unsafe.Offsetof(op.progressTitle))
	}
}

// The real Recycle Bin takes one small file, and only that one. Opt-in (HUBDL_TEST_BIN=1), because it
// leaves that file in the bin of whoever runs the tests.
func TestMoveToRecycleBin(t *testing.T) {
	if err := moveToRecycleBin(`\\server\share\a.txt`); err == nil || !strings.Contains(err.Error(), "no Recycle Bin") {
		t.Fatalf("a network path: %v", err)
	}
	if os.Getenv("HUBDL_TEST_BIN") == "" {
		t.Skip("set HUBDL_TEST_BIN=1 to move a small file to this machine's Recycle Bin")
	}
	dir := t.TempDir()
	path, neighbour := filepath.Join(dir, "hubdl test ả.txt"), filepath.Join(dir, "stays.txt")
	for _, p := range []string{path, neighbour} {
		if err := os.WriteFile(p, []byte("made by HubDownload's tests"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := moveToRecycleBin(path); err != nil {
		t.Skipf("this machine's temp folder has no Recycle Bin: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the file is still there: %v", err)
	}
	if _, err := os.Stat(neighbour); err != nil {
		t.Fatalf("another file went too: %v", err)
	}
}
