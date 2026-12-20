// SPDX-License-Identifier: GPL-3.0-or-later

//go:build unix

package api

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// Windows is the only target for v1; this keeps the package building elsewhere.

func lockDir(dir string) (unlock func(), err error) {
	f, err := os.OpenFile(filepath.Join(dir, "engine.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrAlreadyRunning
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}

func createPrivate(dir, base string) (*os.File, error) {
	name, err := tempFileName(dir, base)
	if err != nil {
		return nil, err
	}
	return os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
}
