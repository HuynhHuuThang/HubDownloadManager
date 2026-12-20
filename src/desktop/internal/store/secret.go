// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
)

// Secret is the part of a list item that may never be written in plain text (spec contract 1):
// its Cookie and Authorization headers and its cookies. It is kept in secrets/<job id>.bin,
// encrypted with DPAPI for the current Windows user, and read only when the job runs.
type Secret struct {
	Headers map[string]string   `json:"headers,omitempty"` // "Cookie", "Authorization"
	Cookies []listformat.Cookie `json:"cookies,omitempty"`
}

func (s Secret) Empty() bool { return len(s.Headers) == 0 && len(s.Cookies) == 0 }

// isCredential names the headers that are secrets. Names are compared without case, as
// listformat.HasCredentials does.
func isCredential(name string) bool {
	return strings.EqualFold(name, "Cookie") || strings.EqualFold(name, "Authorization")
}

// SplitCredentials returns it without its credentials, and the credentials themselves. it is not
// changed.
func SplitCredentials(it listformat.Item) (listformat.Item, Secret) {
	var sec Secret
	clean := it
	clean.Headers = maps.Clone(it.Headers)
	for name, value := range it.Headers {
		if isCredential(name) {
			delete(clean.Headers, name)
			if value != "" {
				if sec.Headers == nil {
					sec.Headers = map[string]string{}
				}
				// Canonical, so the scheduler finds it; a list can't carry both spellings (headers
				// are case-insensitive in listformat).
				if strings.EqualFold(name, "Cookie") {
					sec.Headers["Cookie"] = value
				} else {
					sec.Headers["Authorization"] = value
				}
			}
		}
	}
	if len(clean.Headers) == 0 {
		clean.Headers = nil
	}
	sec.Cookies, clean.Cookies = slices.Clone(it.Cookies), nil
	return clean, sec
}

// CookieHeader is the Cookie header the secret gives: the list's Cookie header, then its cookies
// that haven't expired. The cookies were captured for this item's URL, so their domain and path
// aren't checked again.
func (s Secret) CookieHeader(now time.Time) string {
	var parts []string
	if c := s.Headers["Cookie"]; c != "" {
		parts = append(parts, c)
	}
	for _, c := range s.Cookies {
		if c.Expires.IsZero() || c.Expires.After(now) {
			parts = append(parts, c.Name+"="+c.Value)
		}
	}
	return strings.Join(parts, "; ")
}

// errNoDPAPI: credentials are only stored where DPAPI exists.
var errNoDPAPI = errors.New("lists with credentials need Windows: they are stored encrypted with DPAPI")

// secretEntropy ties the encrypted blobs to HubDownload: another program running as the same
// user can still decrypt them (that's DPAPI's model), but only if it knows this value.
var secretEntropy = []byte("HubDownload job secret v1")

func (s *Store) secretPath(jobID string) (string, error) {
	if !validID(jobID) {
		return "", fmt.Errorf("invalid id %q", jobID)
	}
	return filepath.Join(s.dir, "secrets", jobID+".bin"), nil
}

// SaveSecret encrypts sec for the current Windows user and writes it for the job.
func (s *Store) SaveSecret(jobID string, sec Secret) error {
	path, err := s.secretPath(jobID)
	if err != nil {
		return err
	}
	plain, err := json.Marshal(sec)
	if err != nil {
		return err
	}
	sealed, err := protect(plain, secretEntropy)
	clear(plain)
	if err != nil {
		return fmt.Errorf("encrypt the credentials of job %s: %w", jobID, err)
	}
	return s.writeBytes(path, sealed)
}

// LoadSecret reads and decrypts a job's secret. ErrNotFound if it has none.
func (s *Store) LoadSecret(jobID string) (Secret, error) {
	var sec Secret
	path, err := s.secretPath(jobID)
	if err != nil {
		return sec, err
	}
	sealed, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return sec, fmt.Errorf("secret of job %s: %w", jobID, ErrNotFound)
	}
	if err != nil {
		return sec, err
	}
	plain, err := unprotect(sealed, secretEntropy)
	if err != nil {
		return sec, fmt.Errorf("decrypt the credentials of job %s: %w", jobID, err)
	}
	defer clear(plain)
	if err := json.Unmarshal(plain, &sec); err != nil {
		return sec, fmt.Errorf("the credentials of job %s: %w", jobID, err)
	}
	return sec, nil
}

// DeleteSecret removes a job's secret; a job without one is fine.
func (s *Store) DeleteSecret(jobID string) error {
	path, err := s.secretPath(jobID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
