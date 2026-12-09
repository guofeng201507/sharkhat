// Command artex-recorder is the per-task recorder sidecar (#946). It sits
// between the sandbox worker and the task egress proxy:
//
//	worker ──HTTP(S)_PROXY──▶ artex-rec-<id> ──CONNECT/URI──▶ artex-egress-<id> ──▶ target
//
// It MITMs HTTP(S) with a per-task CA, appends one JSON line per exchange to
// APPEND_PATH, and forwards everything through ARTEX_RECORDER_UPSTREAM (the
// egress proxy). It records, never routes: the egress proxy stays the policy
// enforcement point and the only upstream this process may use.
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lqqyt2423/go-mitmproxy/cert"
	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

// maxBody matches the panel ingest cap: bodies are truncated to it so one
// large download cannot fill the task volume.
const maxBody = 256 << 10

type exchange struct {
	TS              string            `json:"ts"`
	TaskID          string            `json:"task_id,omitempty"`
	Method          string            `json:"method"`
	URL             string            `json:"url"`
	Status          int               `json:"status"`
	ContentType     string            `json:"content_type,omitempty"`
	RespLen         int               `json:"resp_len"`
	RequestHeaders  map[string]string `json:"requestHeaders"`
	RequestBody     string            `json:"requestBody"`
	ResponseHeaders map[string]string `json:"responseHeaders"`
	ResponseBody    string            `json:"responseBody"`
}

// sink appends every completed exchange as one JSON line. One writer goroutine
// per flow would need ordering; the addon callbacks are serialized per flow but
// may run concurrently across flows, so a mutex guards the file.
type sink struct {
	*mproxy.BaseAddon
	taskID string
	mu     sync.Mutex
	out    *os.File
}

func (s *sink) Response(f *mproxy.Flow) {
	if f.Request == nil || f.Request.URL == nil {
		return
	}
	rec := exchange{
		TS:             time.Now().UTC().Format(time.RFC3339Nano),
		TaskID:         s.taskID,
		Method:         f.Request.Method,
		URL:            f.Request.URL.String(),
		RequestHeaders: flatten(f.Request.Header),
		RequestBody:    clip(f.Request.Body),
	}
	if f.Response != nil {
		rec.Status = f.Response.StatusCode
		rec.ResponseHeaders = flatten(f.Response.Header)
		rec.ContentType = f.Response.Header.Get("Content-Type")
		rec.RespLen = len(f.Response.Body)
		rec.ResponseBody = clip(f.Response.Body)
	}
	line, err := json.Marshal(rec)
	if err != nil {
		log.Printf("[recorder] marshal exchange %s: %v", rec.URL, err)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.out.Write(append(line, '\n')); err != nil {
		log.Printf("[recorder] append exchange %s: %v", rec.URL, err)
	}
}

func flatten(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	for k, vs := range h {
		out[strings.ToLower(k)] = strings.Join(vs, ", ")
	}
	return out
}

func clip(b []byte) string {
	if len(b) > maxBody {
		b = b[:maxBody]
	}
	return string(b)
}

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func main() {
	listen := envOr("ARTEX_RECORDER_LISTEN", ":3128")
	upstream := strings.TrimSpace(os.Getenv("ARTEX_RECORDER_UPSTREAM"))
	caDir := envOr("ARTEX_RECORDER_CA_DIR", "/ca")
	outPath := envOr("ARTEX_RECORDER_OUT", "/out/recorder.jsonl")
	taskID := os.Getenv("ARTEX_TASK_ID")
	if upstream == "" {
		log.Fatal("[recorder] ARTEX_RECORDER_UPSTREAM is required")
	}
	if err := os.MkdirAll(caDir, 0o700); err != nil {
		log.Fatalf("[recorder] create CA dir: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o775); err != nil {
		log.Fatalf("[recorder] create output dir: %v", err)
	}
	ca, err := cert.NewSelfSignCA(caDir)
	if err != nil {
		log.Fatalf("[recorder] load CA: %v", err)
	}
	out, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		log.Fatalf("[recorder] open output: %v", err)
	}
	p, err := mproxy.NewProxy(&mproxy.Options{
		Addr:        listen,
		SslInsecure: true,
		NewCaFunc:   func() (cert.CA, error) { return ca, nil },
		Upstream:    upstream,
	})
	if err != nil {
		log.Fatalf("[recorder] create proxy: %v", err)
	}
	p.AddAddon(&sink{BaseAddon: &mproxy.BaseAddon{}, taskID: taskID, out: out})
	log.Printf("[recorder] task=%s listen=%s upstream=%s out=%s", taskID, listen, upstream, outPath)

	// The worker's SOCKS5 leg (ALL_PROXY) is relayed here and audited, so the
	// egress proxy can serve the recorder alone (record-or-deny, #946).
	if socksListen := strings.TrimSpace(os.Getenv("ARTEX_RECORDER_SOCKS_LISTEN")); socksListen != "" {
		if socksUpstream := strings.TrimSpace(os.Getenv("ARTEX_RECORDER_SOCKS_UPSTREAM")); socksUpstream != "" {
			socksOut := envOr("ARTEX_RECORDER_SOCKS_OUT", filepath.Join(filepath.Dir(outPath), "socks.jsonl"))
			go func() {
				if err := serveRecorderSocks(socksListen, socksUpstream, socksOut, taskID); err != nil {
					log.Printf("[recorder] socks5 listener stopped: %v", err)
				}
			}()
		}
	}

	if err := p.Start(); err != nil {
		log.Fatalf("[recorder] serve: %v", err)
	}
}
