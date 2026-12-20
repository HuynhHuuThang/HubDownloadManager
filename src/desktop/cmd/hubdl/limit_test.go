// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// `hubdl limit` shows and sets the speed limit for everything (spec v2 contract 14), in MiB/s, and
// the engine keeps it in settings.json.
func TestLimitCommand(t *testing.T) {
	h := newHome(t)
	for _, c := range []struct {
		args       []string
		code       int
		out, inErr string
	}{
		{[]string{"limit"}, 0, "speed limit: off", ""},
		{[]string{"limit", "2"}, 0, "speed limit: 2.0 MiB/s for everything", ""},
		{[]string{"limit"}, 0, "speed limit: 2.0 MiB/s for everything", ""},
		{[]string{"limit", "0.5"}, 0, "speed limit: 512.0 KiB/s for everything", ""},
		{[]string{"limit", "0.01"}, 1, "", "the limit is 0.0625 (64 KiB/s) to 10240 MiB/s, or off"},
		{[]string{"limit", "fast"}, 2, "", `"fast": give MiB per second`},
		{[]string{"limit", "1", "2"}, 2, "", "usage: hubdl limit"},
	} {
		code, out, errOut := h.hubdl(c.args...)
		if code != c.code || !strings.Contains(out, c.out) || !strings.Contains(errOut, c.inErr) {
			t.Errorf("hubdl %v: %d\n%s\n%s", c.args, code, out, errOut)
		}
	}
	var saved store.Settings
	data, _ := os.ReadFile(filepath.Join(h.dir, "settings.json"))
	if json.Unmarshal(data, &saved); saved.MaxBytesPerSecond != 512<<10 {
		t.Errorf("settings.json has maxBytesPerSecond %d, want %d", saved.MaxBytesPerSecond, 512<<10)
	}
	if code, out, _ := h.hubdl("limit", "off"); code != 0 || !strings.Contains(out, "speed limit: off") {
		t.Errorf("limit off: %d %s", code, out)
	}
}
