// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package store

// v1 is Windows only (spec Tech Stack). Without DPAPI, credentials are refused rather than
// stored some weaker way.
func protect(data, entropy []byte) ([]byte, error)   { return nil, errNoDPAPI }
func unprotect(data, entropy []byte) ([]byte, error) { return nil, errNoDPAPI }
