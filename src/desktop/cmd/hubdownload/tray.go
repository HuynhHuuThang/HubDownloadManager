// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"
	"fmt"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/client"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// The tray (spec v2 contract 12, T38): a tooltip with the downloads and their speed, and Pause all
// / Resume all in its menu.

// speedText is a speed as the window's status line writes sizes (lib/review.js formatSize):
// "3.4 MB/s", "512 KB/s", "1.2 GB/s".
func speedText(bytesPerSecond int64) string {
	if bytesPerSecond <= 0 {
		return "0 KB/s"
	}
	mb := float64(bytesPerSecond) / (1024 * 1024)
	switch {
	case mb >= 1024:
		return fmt.Sprintf("%.1f GB/s", mb/1024)
	case mb >= 1:
		return fmt.Sprintf("%.1f MB/s", mb)
	default:
		return fmt.Sprintf("%d KB/s", (bytesPerSecond+1023)/1024)
	}
}

// tooltip is the tray icon's tooltip: "HubDownload: 2 downloading, 3.4 MB/s, limited to 2.0 MB/s".
func tooltip(s Status, speed int64) string {
	if !s.Connected {
		return "HubDownload: engine not connected"
	}
	text := "HubDownload: nothing downloading"
	if s.Active > 0 {
		text = fmt.Sprintf("HubDownload: %d downloading, %s", s.Active, speedText(speed))
	}
	if s.SpeedLimit > 0 {
		text += ", limited to " + speedText(s.SpeedLimit)
	}
	return text
}

// PauseAll pauses every batch that isn't finished, and says how many it paused.
func (l *link) PauseAll() (int, error) { return l.everyBatch("pause") }

// ResumeAll resumes every batch that has paused downloads, and says how many it resumed.
func (l *link) ResumeAll() (int, error) { return l.everyBatch("resume") }

func (l *link) everyBatch(action string) (int, error) {
	n := 0
	err := l.use(func(c *client.Client) error {
		batches, err := c.Batches()
		if err != nil {
			return err
		}
		n = 0
		var errs []error
		for _, b := range batches {
			if action == "pause" && b.Finished || action == "resume" && b.Counts[store.StatePaused] == 0 {
				continue
			}
			var ae *client.APIError
			if err := c.Action("batch", b.ID, action); errors.As(err, &ae) {
				errs = append(errs, err) // that batch went, or can't: the others still go
				continue
			} else if err != nil {
				return err
			}
			n++
		}
		return errors.Join(errs...)
	})
	return n, err
}
