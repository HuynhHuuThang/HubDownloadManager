// SPDX-License-Identifier: GPL-3.0-or-later

package client

import (
	"errors"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// The design's decision table (docs/design/engine_lifetime.md, "Decision" step 2).
func TestCreationFlags(t *testing.T) {
	plain := uint32(windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP)
	for _, tc := range []struct {
		name string
		job  jobInfo
		want uint32
		err  error
	}{
		{"no job", jobInfo{}, plain, nil},
		{"job without kill-on-close", jobInfo{inJob: true}, plain, nil},
		{"kill-on-close, breakaway allowed", jobInfo{inJob: true, killOnClose: true, breakawayOK: true}, plain | windows.CREATE_BREAKAWAY_FROM_JOB, nil},
		{"kill-on-close, silent breakaway", jobInfo{inJob: true, killOnClose: true, silentBreakaway: true}, plain, nil},
		{"kill-on-close, no breakaway", jobInfo{inJob: true, killOnClose: true}, 0, ErrKillJob},
	} {
		got, err := creationFlags(tc.job)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%s: flags %#x, %v; want %#x, %v", tc.name, got, err, tc.want, tc.err)
		}
	}
}

// Reading the job works where the tests run (go test may or may not put us in a job).
func TestCurrentJobReads(t *testing.T) {
	j, err := currentJob()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("in a job: %v, kill on close: %v, breakaway: %v", j.inJob, j.killOnClose, j.breakawayOK)
}

// The engine is started detached, in a new process group, with no stdin or stdout and its
// stderr in the log, from the data folder.
func TestEngineCommand(t *testing.T) {
	dir := t.TempDir()
	log, err := os.CreateTemp(dir, "log")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd, err := engineCommand(`C:\hubdl.exe`, dir, log)
	if err != nil {
		t.Fatal(err)
	}
	want := uint32(windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP)
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.CreationFlags&want != want || !cmd.SysProcAttr.HideWindow {
		t.Fatalf("SysProcAttr = %+v", cmd.SysProcAttr)
	}
	if cmd.Dir != dir || cmd.Stdin != nil || cmd.Stdout != nil || cmd.Stderr != log || strings.Join(cmd.Args[1:], " ") != "serve" {
		t.Fatalf("cmd = %+v", cmd)
	}
}
