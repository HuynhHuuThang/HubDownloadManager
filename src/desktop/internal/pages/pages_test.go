// SPDX-License-Identifier: GPL-3.0-or-later

package pages

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	idA = "abcdefghijklmnopabcdefghijklmnop"
	idB = "ponmlkjihgfedcbaponmlkjihgfedcba"
)

func TestDefaultsWithoutFiles(t *testing.T) {
	b, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, saved := b.Settings()
	if saved || s.SettleS != SettleDefault || s.Allowed == nil || len(s.Allowed) != 0 {
		t.Fatalf("got %+v saved=%v", s, saved)
	}
	if a := b.Activity(); len(a) != 0 {
		t.Fatalf("activity %v", a)
	}
}

func TestChangeSavesAndReloads(t *testing.T) {
	dir := t.TempDir()
	b, _ := Open(dir)
	got, err := b.Change([]byte(`{"allowed":["` + idA + `","` + idB + `","` + idA + `"],"settleS":7}`))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Allowed, []string{idA, idB}) || got.SettleS != 7 {
		t.Fatalf("got %+v", got)
	}
	// Only the field named changes.
	got, err = b.Change([]byte(`{"settleS":0}`))
	if err != nil || len(got.Allowed) != 2 || got.SettleS != 0 {
		t.Fatalf("got %+v, %v", got, err)
	}
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, saved := again.Settings()
	if !saved || !slices.Equal(s.Allowed, []string{idA, idB}) || s.SettleS != 0 {
		t.Fatalf("reloaded %+v saved=%v", s, saved)
	}
	// null clears the list.
	if got, err := again.Change([]byte(`{"allowed":null}`)); err != nil || got.Allowed == nil || len(got.Allowed) != 0 {
		t.Fatalf("null: %+v, %v", got, err)
	}
}

func TestChangeRefusesBadValuesAndKeepsTheOld(t *testing.T) {
	b, _ := Open(t.TempDir())
	b.Change([]byte(`{"allowed":["` + idA + `"]}`))
	for body, want := range map[string]string{
		`{"allowed":["nope"],"settleS":61}`: `allowed: line 1: "nope" isn't an extension ID`,
		`{"settleS":-1}`:                    "settleS: must be 0 to 60",
		`{"settle":3}`:                      "unknown field",
		`{"allowed":"` + idA + `"}`:         "cannot unmarshal",
		`{} {}`:                             "extra data",
	} {
		_, err := b.Change([]byte(body))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", body, err, want)
		}
	}
	var v ValidationError
	_, err := b.Change([]byte(`{"allowed":["x","` + idB + `","ABCDEFGHIJKLMNOPABCDEFGHIJKLMNOP"],"settleS":99}`))
	if !errors.As(err, &v) || len(v) != 3 || v[0].Field != "allowed" || !strings.Contains(v[1].Message, "line 3") || v[2].Field != "settleS" {
		t.Fatalf("every problem named: %#v", err)
	}
	s, _ := b.Settings()
	if !slices.Equal(s.Allowed, []string{idA}) || s.SettleS != SettleDefault {
		t.Fatalf("changed after a refusal: %+v", s)
	}
	many := make([]string, MaxAllowed+1)
	for i := range many {
		many[i] = `"` + idA + `"`
	}
	if _, err := b.Change([]byte(`{"allowed":[` + strings.Join(many, ",") + `]}`)); err == nil {
		t.Fatal("more than MaxAllowed accepted")
	}
}

func TestOpenReportsABadSettingsFileAndAnswersNoController(t *testing.T) {
	for _, content := range []string{"{", `{"allowed":["bad","` + idA + `"],"settleS":2}`} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, SettingsFile), []byte(content), 0o600)
		b, err := Open(dir)
		if err == nil || b == nil {
			t.Fatalf("%s: err %v, book %v", content, err, b)
		}
		s, saved := b.Settings()
		if len(s.Allowed) != 0 || !saved {
			t.Errorf("%s: %+v saved=%v", content, s, saved)
		}
		if _, err := b.Change([]byte(`{"allowed":["` + idA + `"]}`)); err != nil {
			t.Errorf("%s: saving over it: %v", content, err)
		}
	}
}

func TestActivityKeepsTheLastLines(t *testing.T) {
	dir := t.TempDir()
	b, _ := Open(dir)
	for i := range MaxActivity + 5 {
		if err := b.Add([]Note{{At: int64(i + 1), Dir: "in", Type: "hello"}}); err != nil {
			t.Fatal(err)
		}
	}
	got := b.Activity()
	if len(got) != MaxActivity || got[0].At != 6 || got[len(got)-1].At != MaxActivity+5 {
		t.Fatalf("kept %d, first %d", len(got), got[0].At)
	}
	again, _ := Open(dir)
	if len(again.Activity()) != MaxActivity {
		t.Fatal("activity not saved")
	}
	if err := again.Clear(); err != nil || len(again.Activity()) != 0 {
		t.Fatalf("clear: %v", err)
	}
	third, _ := Open(dir)
	if len(third.Activity()) != 0 {
		t.Fatal("clear not saved")
	}
}

func TestAddChecksAndCaps(t *testing.T) {
	b, _ := Open(t.TempDir())
	if err := b.Add([]Note{{At: 1, Dir: "in"}, {At: 2, Dir: "sideways"}}); err == nil {
		t.Fatal("a bad direction was kept")
	}
	if err := b.Add([]Note{{Dir: "out"}}); err == nil {
		t.Fatal("a note without a time was kept")
	}
	if len(b.Activity()) != 0 {
		t.Fatal("a refused batch kept some notes")
	}
	long := strings.Repeat("é", 300) // 600 bytes
	if err := b.Add([]Note{{At: 1, Dir: "out", Text: long}}); err != nil {
		t.Fatal(err)
	}
	text := b.Activity()[0].Text
	if len(text) > maxText || !strings.HasPrefix(long, text) {
		t.Fatalf("text %d bytes", len(text))
	}
}

func TestReadNotes(t *testing.T) {
	one, err := ReadNotes([]byte(` {"at":5,"dir":"in","type":"go"} `))
	if err != nil || len(one) != 1 || one[0].Type != "go" {
		t.Fatalf("one: %v %v", one, err)
	}
	two, err := ReadNotes([]byte(`[{"at":5,"dir":"in"},{"at":6,"dir":"out"}]`))
	if err != nil || len(two) != 2 {
		t.Fatalf("two: %v %v", two, err)
	}
	if _, err := ReadNotes([]byte(`nope`)); err == nil {
		t.Fatal("not JSON accepted")
	}
}

func TestReceiverIDsComeFromTheRelayManifest(t *testing.T) {
	dir := t.TempDir()
	b, _ := Open(dir)
	if ids := b.ReceiverIDs(); ids == nil || len(ids) != 0 {
		t.Fatalf("not installed: %v", ids)
	}
	os.WriteFile(filepath.Join(dir, RelayManifest), []byte(`{"allowed_origins":["chrome-extension://`+idA+`/","chrome-extension://bad/","chrome-extension://`+idA+`/","chrome-extension://`+idB+`/"]}`), 0o600)
	if ids := b.ReceiverIDs(); !slices.Equal(ids, []string{idA, idB}) {
		t.Fatalf("ids %v", ids)
	}
}
