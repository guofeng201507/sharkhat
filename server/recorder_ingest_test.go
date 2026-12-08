package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/traffic"
)

// TestRecorderIngest tails a recorder JSONL file into the traffic store: the
// first pass ingests what exists, a second pass only the appended line, and a
// third (offset persisted beside the file) re-ingests nothing.
func TestRecorderIngest(t *testing.T) {
	dataDir := t.TempDir()
	recDir := filepath.Join(dataDir, "egress-audit", "t1", "rec")
	if err := os.MkdirAll(recDir, 0o775); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(recDir, "recorder.jsonl")
	line := func(u string) string {
		return `{"ts":"2026-12-08T00:00:00Z","task_id":"t1","method":"GET","url":"` + u + `","status":200,` +
			`"requestHeaders":{"host":"example.com"},"requestBody":"",` +
			`"responseHeaders":{"content-type":"text/html"},"responseBody":"ok"}` + "\n"
	}
	if err := os.WriteFile(path, []byte(line("https://example.com/a")), 0o644); err != nil {
		t.Fatal(err)
	}

	tr, err := traffic.Open(filepath.Join(dataDir, "store"), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tr.Close() })

	ingestRecorderOnce(dataDir, tr)
	if n, err := tr.Count(); err != nil || n != 1 {
		t.Fatalf("after first pass count=%d err=%v, want 1", n, err)
	}

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(line("https://example.com/b")); err != nil {
		t.Fatal(err)
	}
	f.Close()
	ingestRecorderOnce(dataDir, tr)
	if n, _ := tr.Count(); n != 2 {
		t.Fatalf("after append count=%d, want 2", n)
	}

	// The recorder's task_id survives the ingest: the Traffic list can filter
	// worker-recorded exchanges by task.
	rows, total, err := tr.Page(traffic.PageQuery{TaskID: "t1", RespMin: -1, RespMax: -1}, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(rows) != 2 || rows[0].TaskID != "t1" {
		t.Fatalf("task filter = total %d rows %+v, want both exchanges attributed to t1", total, rows)
	}

	ingestRecorderOnce(dataDir, tr)
	if n, _ := tr.Count(); n != 2 {
		t.Fatalf("repeat pass re-ingested: count=%d, want 2", n)
	}
}
