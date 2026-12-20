// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"bytes"
	"encoding/csv"
	"os"
	"strings"
	"testing"

	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/store"
	"github.com/HuynhHuuThang/HubDownloadManager/src/desktop/internal/testserver"
)

type reportReply struct {
	Batch struct {
		ID string `json:"id"`
	} `json:"batch"`
	Rows []struct {
		JobID      string         `json:"jobId"`
		URL        string         `json:"url"`
		File       string         `json:"file"`
		State      store.JobState `json:"state"`
		Bytes      int64          `json:"bytes"`
		Size       int64          `json:"size"`
		Duration   *float64       `json:"durationSeconds"`
		HTTPStatus int            `json:"httpStatus"`
		Attempts   int            `json:"attempts"`
		Requests   int            `json:"requests"`
		Steals     int            `json:"steals"`
		Error      string         `json:"error"`
	} `json:"rows"`
}

// A finished batch of one good file and one 404: one row per item, in list order.
func (e *env) reportBatch() (added, []byte) {
	e.t.Helper()
	content := testserver.Bytes(256 * 1024)
	good := e.srv.Handle("/good.bin", &testserver.File{Content: content})
	b := e.addBatch(map[string]any{"list": listOf(good, e.srv.URL+"/missing.bin"), "settings": map[string]any{"minPartSize": 65536}})
	e.wait("the batch finishes", func() bool { s, _ := e.sched.Batch(b.BatchID); return s.Finished })
	return b, content
}

// T12: the report has one row per item with contract 4's columns, plus requests and steals.
func TestReportJSON(t *testing.T) {
	e := newEnv(t, 2)
	b, content := e.reportBatch()
	w := e.do("GET", "/v1/batches/"+b.BatchID+"/report", nil)
	expectStatus(t, w, 200)
	r := decode[reportReply](t, w)
	if r.Batch.ID != b.BatchID || len(r.Rows) != 2 {
		t.Fatalf("report for %s with %d rows", r.Batch.ID, len(r.Rows))
	}
	ok, missing := r.Rows[0], r.Rows[1]
	if ok.JobID != b.JobIDs[0] || ok.State != store.StateDone || ok.Bytes != int64(len(content)) || ok.Size != int64(len(content)) ||
		ok.Duration == nil || *ok.Duration < 0 || ok.Attempts != 1 || ok.Error != "" || !strings.HasSuffix(ok.File, "good.bin") {
		t.Fatalf("good row %+v", ok)
	}
	if want := len(e.srv.Requests("/good.bin")); ok.Requests != want || ok.Requests < 2 {
		t.Fatalf("good row counts %d requests, the server saw %d", ok.Requests, want)
	}
	if missing.State != store.StateFailed || missing.HTTPStatus != 404 || missing.Error == "" || missing.Requests != 1 || missing.File != "" {
		t.Fatalf("missing row %+v", missing)
	}
	if e.do("GET", "/v1/batches/"+b.BatchID+"/report?format=json", nil).Body.String() == "" {
		t.Fatal("format=json is empty")
	}
}

// T12: the CSV opens in Excel: a UTF-8 byte order mark (so non-ASCII names show right), CRLF
// line ends, a header row, and one row per item.
func TestReportCSV(t *testing.T) {
	e := newEnv(t, 2)
	b, _ := e.reportBatch()
	w := e.do("GET", "/v1/batches/"+b.BatchID+"/report?format=csv", nil)
	expectStatus(t, w, 200)
	if ct := w.Header().Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cd := w.Header().Get("Content-Disposition"); cd != `attachment; filename="hubdl-report-`+b.BatchID+`.csv"` {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	body := w.Body.Bytes()
	if !bytes.HasPrefix(body, []byte("\xEF\xBB\xBF")) {
		t.Fatal("no UTF-8 byte order mark")
	}
	if bytes.Count(body, []byte("\r\n")) != 3 || bytes.Count(body, []byte("\n")) != 3 {
		t.Fatalf("want 3 CRLF lines:\n%q", body)
	}
	rows, err := csv.NewReader(bytes.NewReader(body[3:])).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	header := strings.Join(rows[0], ",")
	if header != "job_id,url,page,file,state,bytes,size,duration_s,http_status,attempts,requests,steals,error,tls" {
		t.Fatalf("header %s", header)
	}
	if len(rows) != 3 || rows[1][4] != "done" || rows[2][4] != "failed" || rows[2][8] != "404" || rows[1][10] == "" {
		t.Fatalf("rows %q", rows)
	}
}

// Text a server chose (a file name, an error) must not run as an Excel formula.
func TestCSVCellsCantBeFormulas(t *testing.T) {
	for in, want := range map[string]string{
		"=HYPERLINK(\"x\")": "'=HYPERLINK(\"x\")", "+1": "'+1", "-1": "'-1", "@SUM(1)": "'@SUM(1)",
		"\tx": "'\tx", "\rx": "'\rx", "ok.mp4": "ok.mp4", "": "", "C:\\a=b": "C:\\a=b",
	} {
		if got := csvText(in); got != want {
			t.Errorf("csvText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReportErrors(t *testing.T) {
	e := newEnv(t, 1)
	b := e.addBatch(map[string]any{"list": listOf(e.slow("/a.bin"))})
	expectError(t, e.do("GET", "/v1/batches/"+b.BatchID+"/report?format=xml", nil), 400, "invalid_request")
	expectError(t, e.do("GET", "/v1/batches/20260101-000000-abcdef/report", nil), 404, "not_found")
	expectError(t, e.do("POST", "/v1/batches/"+b.BatchID+"/report", nil), 405, "method_not_allowed")
	// A batch still running has a report too: what is known so far.
	w := e.do("GET", "/v1/batches/"+b.BatchID+"/report", nil)
	expectStatus(t, w, 200)
	if r := decode[reportReply](t, w); len(r.Rows) != 1 || r.Rows[0].Duration != nil {
		t.Fatalf("running report %+v", r.Rows)
	}
}

// T14: an insecure batch's report carries the mark: in the summary and on every row (the CSV has
// no other place a spreadsheet would show it).
func TestReportMarksTLSNotVerified(t *testing.T) {
	e := newEnv(t, 1)
	srv := testserver.NewTLS()
	defer srv.Close()
	b := e.addBatch(map[string]any{"list": listOf(srv.Handle("/a.bin", &testserver.File{Content: testserver.Bytes(4096)})),
		"settings": map[string]any{"insecureSkipVerify": true}})
	e.wait("the batch finishes", func() bool { s, _ := e.sched.Batch(b.BatchID); return s.Finished })

	w := e.do("GET", "/v1/batches/"+b.BatchID+"/report", nil)
	expectStatus(t, w, 200)
	if !strings.Contains(w.Body.String(), `"tls":"NOT VERIFIED"`) || strings.Count(w.Body.String(), "NOT VERIFIED") != 2 {
		t.Fatalf("JSON report: %s", w.Body.String())
	}
	w = e.do("GET", "/v1/batches/"+b.BatchID+"/report?format=csv", nil)
	rows, err := csv.NewReader(bytes.NewReader(w.Body.Bytes()[3:])).ReadAll()
	if err != nil || rows[0][len(rows[0])-1] != "tls" || rows[1][len(rows[1])-1] != "NOT VERIFIED" || rows[1][4] != "done" {
		t.Fatalf("CSV %q, %v", rows, err)
	}
}

// The caCert file is checked when the batch is added, so a wrong path fails at once instead of
// on every job.
func TestAddBatchChecksTheCACert(t *testing.T) {
	e := newEnv(t, 1)
	notPEM := t.TempDir() + `\note.txt`
	os.WriteFile(notPEM, []byte("hello"), 0o644)
	for _, path := range []string{t.TempDir() + `\missing.pem`, notPEM} {
		w := e.do("POST", "/v1/batches", map[string]any{"list": listOf("https://a.test/x.mp4"), "settings": map[string]any{"caCert": path}})
		er := expectError(t, w, 400, "invalid_settings")
		if len(er.Error.Details) != 1 || !strings.Contains(string(er.Error.Details[0]), `"field":"settings.caCert"`) {
			t.Fatalf("details %s", er.Error.Details)
		}
	}
}
