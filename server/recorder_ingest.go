package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/sandbox"
	"github.com/Autumn-27/artex/traffic"
)

// RecorderIngestEnabled reports whether the per-task recorder sidecar's
// output is ingested into the traffic store (#946). It reads the same switch
// the runner reads, so panel and runner agree on whether the sidecar exists.
func RecorderIngestEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(sandbox.EnvRecorderEnabled))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// StartRecorderIngest tails the per-task recorder JSONL files written by the
// artex-rec-<id> sidecar into the central traffic store, so worker shell
// traffic (curl, wget, python-requests) shows up on the Traffic page like
// panel traffic. The recorder writes under the audit dir — the one directory
// the worker never mounts — so a task cannot rewrite its own record.
//
// Each file's byte offset persists beside it (.ingest-offset), so a panel
// restart neither re-ingests old exchanges nor skips ones written while the
// panel was down.
func StartRecorderIngest(ctx context.Context, dataDir string, tr *traffic.Traffic) {
	if tr == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				ingestRecorderOnce(dataDir, tr)
			}
		}
	}()
}

// ingestRecorderOnce ingests every recorder file's unprocessed tail.
func ingestRecorderOnce(dataDir string, tr *traffic.Traffic) {
	matches, err := filepath.Glob(filepath.Join(dataDir, "egress-audit", "*", "rec", "recorder.jsonl"))
	if err != nil {
		return
	}
	for _, path := range matches {
		ingestRecorderFile(path, tr)
	}
}

func ingestRecorderFile(path string, tr *traffic.Traffic) {
	offset := readIngestOffset(path)
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return
		}
	}
	r := bufio.NewReaderSize(f, 1<<20)
	consumed := offset
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			consumed += int64(len(line))
			var e traffic.ExternalExchange
			if json.Unmarshal(line, &e) == nil && e.URL != "" {
				if rerr := tr.RecordExternal(e); rerr != nil {
					slog.Warn("[traffic] ingest recorder exchange failed", "file", path, "err", rerr)
				}
			}
		}
		if err != nil {
			break
		}
	}
	if consumed != offset {
		writeIngestOffset(path, consumed)
	}
}

// The offset file lives next to recorder.jsonl in the task's audit dir, which
// the worker never mounts. A malformed or missing file means "start at 0".
func readIngestOffset(recorderPath string) int64 {
	data, err := os.ReadFile(ingestOffsetPath(recorderPath))
	if err != nil {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func writeIngestOffset(recorderPath string, n int64) {
	tmp := ingestOffsetPath(recorderPath) + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.FormatInt(n, 10)+"\n"), 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, ingestOffsetPath(recorderPath))
}

func ingestOffsetPath(recorderPath string) string {
	return filepath.Join(filepath.Dir(recorderPath), ".ingest-offset")
}
