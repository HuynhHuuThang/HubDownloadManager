// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package bridge

import "errors"

// ChromeRegistry: v1 targets Windows only (spec Tech Stack). Elsewhere Chrome reads manifests
// from a folder instead of the registry, which install doesn't do yet.
func ChromeRegistry() Registry { return unsupported{} }

type unsupported struct{}

var errUnsupported = errors.New("hubdl install registers the relay in the Windows registry; on this system, put the manifest in Chrome's NativeMessagingHosts folder by hand")

func (unsupported) Set(string, string) error         { return errUnsupported }
func (unsupported) Get(string) (string, bool, error) { return "", false, errUnsupported }
func (unsupported) Delete(string) (bool, error)      { return false, errUnsupported }
func (unsupported) Where(name string) string         { return "NativeMessagingHosts/" + name + ".json" }
