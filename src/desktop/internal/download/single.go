// SPDX-License-Identifier: GPL-3.0-or-later

package download

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
)

const copyBuffer = 64 * 1024

// single writes the whole file into f over one connection, for servers where parts can't be used,
// and returns how many bytes it wrote.
//   - After a 200 probe it streams that same response, so the server sees one request.
//   - After a 416 (empty file) or a 206 without a total, it asks once without Range.
//
// Without Range there is nothing to resume from, so a dropped connection fails the job, and a
// retry starts it over.
//
// live, when set, hears the bytes written every progressEvery.
func (d *Downloader) single(ctx context.Context, url string, header http.Header, lim Limiter, p *probeResult, f *os.File,
	live func(received int64, steals int)) (int64, error) {
	body := p.body
	p.body = nil
	if body == nil {
		if _, err := pace(ctx, lim); err != nil {
			return 0, err
		}
		resp, err := d.send(ctx, url, header, "")
		if err != nil {
			return 0, err
		}
		if err := statusError(resp, http.StatusOK); err != nil {
			discard(resp.Body)
			return 0, err
		}
		body = resp.Body
	}
	defer body.Close()

	w := &countingWriter{w: f}
	if live != nil {
		stop := every(d.progressEvery, func() { live(w.n.Load(), 0) })
		defer stop()
	}
	n, err := io.CopyBuffer(w, body, make([]byte, copyBuffer))
	if err != nil {
		return n, fmt.Errorf("after %d bytes: %w", n, err)
	}
	return n, nil
}
