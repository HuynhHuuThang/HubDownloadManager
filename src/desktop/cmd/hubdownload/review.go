// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/listformat"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/logbook"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// The Review log window's calls (spec v2 contract 11 and 12, T37): v1's review page, on the
// engine's log. Files are picked with the app's own dialogs, so the page never touches the disk.

// logID is what a log entry's id looks like (logbook.ID: 16 hex digits).
var logID = regexp.MustCompile(`^[0-9a-f]{16}$`)

// maxImport caps a list file read for Import. A list of thousands of items is far below it.
const maxImport = 64 << 20

func checkLogIDs(ids []string) error {
	if len(ids) == 0 {
		return errors.New("nothing selected")
	}
	for _, id := range ids {
		if !logID.MatchString(id) {
			return fmt.Errorf("%q isn't a log entry's id", id)
		}
	}
	return nil
}

// Log is the review log, in the order it was logged.
func (a *App) Log() ([]logbook.Entry, error) {
	var out []logbook.Entry
	err := a.link.use(func(c *client.Client) (err error) {
		out, err = c.Log()
		return err
	})
	if out == nil {
		out = []logbook.Entry{}
	}
	return out, err
}

// EditLog saves one box of an entry: field "fileName" or "folder"; "" clears it.
func (a *App) EditLog(id, field, value string) (logbook.Entry, error) {
	if !logID.MatchString(id) {
		return logbook.Entry{}, errors.New("not a log entry's id")
	}
	if field != "fileName" && field != "folder" {
		return logbook.Entry{}, fmt.Errorf("%q can't be edited", field)
	}
	var out logbook.Entry
	err := a.link.use(func(c *client.Client) (err error) {
		out, err = c.EditLog(id, map[string]string{field: value})
		return err
	})
	return out, withProblems(err)
}

// DeleteLog deletes the entries ids, and says how many went (one already gone isn't an error).
func (a *App) DeleteLog(ids []string) (int, error) {
	if err := checkLogIDs(ids); err != nil {
		return 0, err
	}
	n := 0
	err := a.link.use(func(c *client.Client) error {
		n = 0
		for _, id := range ids {
			err := c.DeleteLog(id)
			var ae *client.APIError
			if errors.As(err, &ae) && ae.Code == "not_found" {
				continue
			}
			if err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

// ClearLog empties the log.
func (a *App) ClearLog() error {
	return a.link.use(func(c *client.Client) error { return c.ClearLog() })
}

// Imported is what Import did: canceled, refused (the list's problems), or added.
type Imported struct {
	File     string               `json:"file"` // the file's name, for the message
	Canceled bool                 `json:"canceled"`
	Refused  string               `json:"refused,omitempty"` // why the engine refused the list
	Problems []listformat.Problem `json:"problems"`          // every error and warning, by item
	client.ImportReply
}

// ImportLog asks for a list file and adds its items to the log. Its tokens stay in the engine's
// memory, and its cookies are left out (Chrome gives them when downloading).
func (a *App) ImportLog() (Imported, error) {
	if a.openPath == nil {
		return Imported{}, errors.New("opening files isn't possible yet")
	}
	path, err := a.openPath("HubDownload list", "*.json")
	if err != nil || path == "" {
		return Imported{Canceled: err == nil, Problems: []listformat.Problem{}}, err
	}
	out := Imported{File: filepath.Base(path), Problems: []listformat.Problem{}}
	fi, err := os.Stat(path)
	if err != nil {
		return out, err
	}
	if fi.Size() > maxImport {
		return out, fmt.Errorf("%s is %d MB; a list can be at most %d MB", out.File, fi.Size()>>20, maxImport>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return out, err
	}
	err = a.link.use(func(c *client.Client) (err error) {
		out.ImportReply, err = c.ImportLog(data)
		return err
	})
	var ae *client.APIError
	if errors.As(err, &ae) && ae.Code == "invalid_list" {
		out.Refused, out.Problems = ae.Message, append(out.Problems, ae.Problems()...)
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Problems = append(out.Problems, out.Warnings...)
	return out, nil
}

// Exported is what Export did.
type Exported struct {
	Path      string   `json:"path"` // "" when canceled
	Count     int      `json:"count"`
	Recapture []string `json:"recapture"` // ids exported without their token: nobody has it any more
}

// ExportLog asks where to save, then saves the entries ids as a list file. Without
// withCredentials it holds no cookie and no token; with it, the tokens and Chrome's cookies.
func (a *App) ExportLog(ids []string, withCredentials bool) (Exported, error) {
	out := Exported{Recapture: []string{}}
	if err := checkLogIDs(ids); err != nil {
		return out, err
	}
	if a.savePath == nil {
		return out, errors.New("saving isn't possible yet")
	}
	name := "hubdownload-list-" + time.Now().Format("20060102-1504")
	if withCredentials {
		name += "-with-credentials"
	}
	path, err := a.savePath(name+".json", "HubDownload list", "*.json")
	if err != nil || path == "" {
		return out, err
	}
	if filepath.Ext(path) == "" {
		path += ".json"
	}
	var reply client.ExportReply
	if err := a.link.use(func(c *client.Client) (err error) {
		reply, err = c.ExportLog(ids, withCredentials)
		return err
	}); err != nil {
		return out, err
	}
	if err := os.WriteFile(path, []byte(reply.Text), 0o600); err != nil {
		return out, fmt.Errorf("save the list: %w", err)
	}
	out.Path, out.Count = path, reply.Count
	if reply.Recapture != nil {
		out.Recapture = reply.Recapture
	}
	return out, nil
}

// Downloaded is the batch Download selected made.
type Downloaded struct {
	BatchID   string               `json:"batchId"`
	Files     int                  `json:"files"`
	Recapture []string             `json:"recapture"` // ids downloading without their token
	Warnings  []listformat.Problem `json:"warnings"`
}

// DownloadLog makes a batch of the entries ids, with the dialog's settings (only for this batch).
func (a *App) DownloadLog(ids []string, settings map[string]any, name string) (Downloaded, error) {
	out := Downloaded{Recapture: []string{}, Warnings: []listformat.Problem{}}
	if err := checkLogIDs(ids); err != nil {
		return out, err
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return out, err
	}
	var reply client.LogDownloadReply
	err = a.link.use(func(c *client.Client) (err error) {
		reply, err = c.DownloadLog(ids, raw, name)
		return err
	})
	if err != nil {
		return out, withProblems(err)
	}
	out.BatchID, out.Files = reply.BatchID, len(reply.JobIDs)
	if reply.Recapture != nil {
		out.Recapture = reply.Recapture
	}
	if reply.Warnings != nil {
		out.Warnings = reply.Warnings
	}
	return out, nil
}

// Settings is the engine's defaults, which the download dialog starts from.
func (a *App) Settings() (store.Settings, error) {
	var out store.Settings
	err := a.link.use(func(c *client.Client) (err error) {
		out, err = c.Settings()
		return err
	})
	return out, err
}

// withProblems puts the problems of an engine refusal into its message, so the page can show
// them as they are: "1 error in the settings: settings.folder: …".
func withProblems(err error) error {
	var ae *client.APIError
	if !errors.As(err, &ae) {
		return err
	}
	var parts []string
	for _, p := range ae.Problems() {
		where := p.Field
		if p.Item >= 0 {
			where = fmt.Sprintf("items[%d].%s", p.Item, p.Field)
		}
		parts = append(parts, strings.TrimPrefix(where+": ", ": ")+p.Message)
	}
	if len(parts) == 0 {
		return err
	}
	return errors.New(ae.Message + ": " + strings.Join(parts, "; "))
}
