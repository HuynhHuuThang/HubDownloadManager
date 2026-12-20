// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// openWithWindows opens path with the program Windows has for its type. The path is passed as the
// file itself, never as part of a command line.
func openWithWindows(path string) error {
	file, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	dir, err := windows.UTF16PtrFromString(filepath.Dir(path))
	if err != nil {
		return err
	}
	err = windows.ShellExecute(0, nil, file, nil, dir, windows.SW_SHOWNORMAL)
	if errors.Is(err, windows.ERROR_NO_ASSOCIATION) {
		return errors.New("Windows has no program for this type of file")
	}
	return err
}

var shFileOperation = windows.NewLazySystemDLL("shell32.dll").NewProc("SHFileOperationW")

// shFileOpStruct is Windows' SHFILEOPSTRUCTW on 64-bit Windows, the only one HubDownload is built for.
type shFileOpStruct struct {
	hwnd          uintptr
	operation     uint32
	from          *uint16 // paths, each ended by a zero, and one more zero after the last
	to            *uint16
	flags         uint16
	aborted       int32
	nameMappings  uintptr
	progressTitle *uint16
}

const (
	foDelete          = 3
	fofSilent         = 0x0004
	fofNoConfirmation = 0x0010
	fofAllowUndo      = 0x0040 // to the Recycle Bin
	fofNoErrorUI      = 0x0400
	fofWantNukeWarn   = 0x4000 // Windows asks when the bin can't take the file (it is too big for it)
)

// moveToRecycleBin moves path to the Recycle Bin. Drives without one (USB sticks, network drives) are
// refused: there, Windows would delete the file for good without a word.
func moveToRecycleBin(path string) error {
	volume := filepath.VolumeName(path)
	root, err := windows.UTF16PtrFromString(volume + `\`)
	if err != nil {
		return err
	}
	if len(volume) != 2 || windows.GetDriveType(root) != windows.DRIVE_FIXED { // "C:", not \\server\share
		return fmt.Errorf("%s has no Recycle Bin; delete the file in Explorer", volume)
	}
	from, err := windows.UTF16FromString(path) // ends with one zero
	if err != nil {
		return err
	}
	from = append(from, 0)
	op := shFileOpStruct{operation: foDelete, from: &from[0], flags: fofAllowUndo | fofNoConfirmation | fofSilent | fofNoErrorUI | fofWantNukeWarn}
	code, _, _ := shFileOperation.Call(uintptr(unsafe.Pointer(&op)))
	runtime.KeepAlive(from)
	if op.aborted != 0 {
		return errors.New("it was canceled")
	}
	if code != 0 {
		if code == 0x20 || code == 0x5 || code == 0x78 { // ERROR_SHARING_VIOLATION, ERROR_ACCESS_DENIED, DE_ACCESSDENIEDSRC
			return errors.New("Windows refused: the file may be open in a program")
		}
		return fmt.Errorf("Windows answered error 0x%X", code)
	}
	if _, err := os.Lstat(path); err == nil {
		return errors.New("the file is still there; it may be open in a program")
	}
	return nil
}
