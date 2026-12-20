// SPDX-License-Identifier: GPL-3.0-or-later

package client

import (
	"errors"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ErrKillJob: this process is in a job object that kills every process in it when it closes,
// and the job doesn't let children break away. An engine started from here would die with us.
var ErrKillJob = errors.New("this program runs in a Windows job that would stop the engine when it exits; " +
	"start the engine yourself with `hubdl serve` in another window")

// x/sys has no IsProcessInJob, so it is loaded like the T2 spike did. NewLazySystemDLL only
// looks in System32, never next to the program.
var procIsProcessInJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")

type jobInfo struct {
	inJob, killOnClose, breakawayOK, silentBreakaway bool
}

// currentJob reads the job this process is in, as the T2 spike did. Chrome 156 runs native hosts
// outside any job; this is the defensive check the design asks for.
func currentJob() (jobInfo, error) {
	var j jobInfo
	var in int32 // a Win32 BOOL
	if r, _, err := procIsProcessInJob.Call(uintptr(windows.CurrentProcess()), 0, uintptr(unsafe.Pointer(&in))); r == 0 {
		return j, err
	}
	if j.inJob = in != 0; !j.inJob {
		return j, nil
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	// Handle 0 means "the job this process is in".
	if err := windows.QueryInformationJobObject(0, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil); err != nil {
		return j, err
	}
	flags := info.BasicLimitInformation.LimitFlags
	j.killOnClose = flags&windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE != 0
	j.breakawayOK = flags&windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK != 0
	j.silentBreakaway = flags&windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK != 0
	return j, nil
}

// creationFlags follows the design's decision table:
//   - no job, no kill-on-close, or children leave the job by themselves: a plain detached start;
//   - kill-on-close with breakaway allowed: also CREATE_BREAKAWAY_FROM_JOB;
//   - kill-on-close without it: don't start (ErrKillJob).
func creationFlags(j jobInfo) (uint32, error) {
	flags := uint32(windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP)
	switch {
	case !j.inJob || !j.killOnClose || j.silentBreakaway:
		return flags, nil
	case j.breakawayOK:
		return flags | windows.CREATE_BREAKAWAY_FROM_JOB, nil
	default:
		return 0, ErrKillJob
	}
}

func detach(cmd *exec.Cmd) error {
	j, err := currentJob()
	if err != nil {
		j = jobInfo{} // can't tell: try the plain start, which works outside a job
	}
	flags, err := creationFlags(j)
	if err != nil {
		return err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags, HideWindow: true}
	return nil
}

// detachWindowed is detach for a program with windows (the desktop app): the same flags, without
// HideWindow, which would hide the first window it shows.
func detachWindowed(cmd *exec.Cmd) error {
	if err := detach(cmd); err != nil {
		return err
	}
	cmd.SysProcAttr.HideWindow = false
	return nil
}
