// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"encoding/json"
	"testing"
)

// T24: a body that starts with a UTF-8 byte order mark (what Windows PowerShell 5.1's Set-Content -Encoding utf8
// writes) is read like any other, for POST /batches and PUT /settings alike.
func TestBodiesMayStartWithAByteOrderMark(t *testing.T) {
	e := newEnv(t, 1)
	bom := "\uFEFF"
	expectStatus(t, e.do("PUT", "/v1/settings", bom+`{"retries": 5}`), 200)
	if got := e.sched.Settings().Retries; got != 5 {
		t.Fatalf("retries %d", got)
	}
	w := e.do("POST", "/v1/batches", bom+`{"list": {"items": [{"url": "https://a.example/v.mp4"}]}, "settings": {"folder": `+quoted(e.folder)+`}}`)
	expectStatus(t, w, 201)
	expectStatus(t, e.do("PUT", "/v1/settings", bom+bom+`{"retries": 4}`), 400) // one mark, not any number of them
}

func quoted(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
