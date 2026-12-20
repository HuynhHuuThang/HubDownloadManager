// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// api.json holds the token, so its DACL allows the current user and no one else, and doesn't
// inherit the folder's (P = protected). Admins and SYSTEM can still take ownership; nothing
// stops them on Windows.
func TestAPIFileIsUserOnly(t *testing.T) {
	dir := t.TempDir()
	startRun(t, dir, 0).listening(t)

	sd, err := windows.GetNamedSecurityInfo(filepath.Join(dir, InfoFile), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	want := "D:P(A;;FA;;;" + user.User.Sid.String() + ")"
	if got := sd.String(); got != want {
		t.Fatalf("api.json DACL = %s, want %s", got, want)
	}
}

// The lock is per open handle, so a second lock in the same process fails like one in another
// process would.
func TestLockIsExclusive(t *testing.T) {
	dir := t.TempDir()
	unlock, err := lockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockDir(dir); err != ErrAlreadyRunning {
		t.Fatalf("second lock: %v, want ErrAlreadyRunning", err)
	}
	unlock()
	unlock2, err := lockDir(dir)
	if err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
	unlock2()
}
