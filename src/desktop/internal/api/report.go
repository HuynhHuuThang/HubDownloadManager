// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"encoding/csv"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
)

// reportRow is one item of a batch report (contract 4, plus requests and steals).
type reportRow struct {
	JobID      string         `json:"jobId"`
	URL        string         `json:"url"`
	Page       string         `json:"page"` // the item's page: after a resolve, the address that was opened (contract 8)
	File       string         `json:"file"` // the file's path; empty until a name is chosen
	State      store.JobState `json:"state"`
	Bytes      int64          `json:"bytes"`           // received
	Size       int64          `json:"size"`            // -1 when unknown
	Duration   *float64       `json:"durationSeconds"` // first start to finish; null while unfinished
	HTTPStatus int            `json:"httpStatus"`
	Attempts   int            `json:"attempts"`
	Requests   int            `json:"requests"` // every request the job sent, over all attempts
	Steals     int            `json:"steals"`
	Error      string         `json:"error"`
	TLS        string         `json:"tls"` // the batch's: verified, custom CA or NOT VERIFIED
}

var csvHeader = []string{"job_id", "url", "page", "file", "state", "bytes", "size", "duration_s", "http_status", "attempts", "requests", "steals", "error", "tls"}

// report is GET /batches/{id}/report?format=json|csv: one row per item, in list order. A batch
// that is still running gets what is known so far.
func (s *Server) report(w http.ResponseWriter, r *http.Request) {
	format := r.URL.Query().Get("format")
	if format != "" && format != "json" && format != "csv" {
		writeError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("unknown format %q; use json or csv", format), nil)
		return
	}
	id := r.PathValue("id")
	sum, err := s.sched.Batch(id)
	if err != nil {
		fail(w, err)
		return
	}
	rows := []reportRow{}
	for _, j := range s.sched.Jobs(id) {
		row := reportRow{
			JobID: j.ID, URL: j.Item.URL, Page: j.Item.Page, File: j.Path, State: j.State, Bytes: j.Received, Size: j.Size,
			HTTPStatus: j.HTTPStatus, Attempts: j.Attempts, Requests: j.Requests, Steals: j.Steals, Error: j.Error,
			TLS: sum.TLS,
		}
		if !j.StartedAt.IsZero() && !j.FinishedAt.IsZero() {
			d := math.Round(j.FinishedAt.Sub(j.StartedAt).Seconds()*1000) / 1000
			row.Duration = &d
		}
		rows = append(rows, row)
	}

	if format != "csv" {
		writeJSON(w, http.StatusOK, map[string]any{"batch": sum, "generatedAt": time.Now().UTC(), "rows": rows})
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/csv; charset=utf-8")
	h.Set("Content-Disposition", `attachment; filename="hubdl-report-`+id+`.csv"`) // ids are [0-9a-f-] only
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	// Excel reads a CSV as the ANSI code page unless it starts with a UTF-8 byte order mark, and
	// expects CRLF line ends.
	w.Write([]byte("\xEF\xBB\xBF"))
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	cw.Write(csvHeader)
	for _, row := range rows {
		duration := ""
		if row.Duration != nil {
			duration = strconv.FormatFloat(*row.Duration, 'f', 3, 64)
		}
		status := ""
		if row.HTTPStatus != 0 {
			status = strconv.Itoa(row.HTTPStatus)
		}
		cw.Write([]string{
			row.JobID, csvText(row.URL), csvText(row.Page), csvText(row.File), string(row.State), strconv.FormatInt(row.Bytes, 10),
			strconv.FormatInt(row.Size, 10), duration, status, strconv.Itoa(row.Attempts), strconv.Itoa(row.Requests),
			strconv.Itoa(row.Steals), csvText(row.Error), row.TLS,
		})
	}
	cw.Flush()
}

// csvText keeps text from running as a formula when the CSV is opened in a spreadsheet (CSV
// injection). File names and error messages can come from a server; a cell starting with = + - @
// tab or CR gets a leading apostrophe, which Excel shows as plain text.
func csvText(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}
