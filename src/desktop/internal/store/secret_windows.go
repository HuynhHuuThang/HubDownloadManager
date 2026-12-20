// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// protect encrypts data with DPAPI (CryptProtectData) for the current Windows user: only a
// program running as this user, on this machine, can decrypt it. No UI is ever shown.
func protect(data, entropy []byte) ([]byte, error) {
	return dpapi(data, entropy, true)
}

func unprotect(data, entropy []byte) ([]byte, error) {
	return dpapi(data, entropy, false)
}

func dpapi(data, entropy []byte, seal bool) ([]byte, error) {
	if len(data) == 0 {
		data = []byte{0} // DPAPI wants at least one byte; callers never pass none
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	ent := windows.DataBlob{Size: uint32(len(entropy)), Data: &entropy[0]}
	var out windows.DataBlob
	var err error
	if seal {
		err = windows.CryptProtectData(&in, nil, &ent, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, &ent, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	result := make([]byte, out.Size)
	copy(result, unsafe.Slice(out.Data, out.Size))
	clear(unsafe.Slice(out.Data, out.Size)) // the decrypted copy DPAPI made
	return result, nil
}
