package sandbox

import (
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"
)

// ClientAllowList restricts which peer addresses may use the egress proxy
// (HTTP and SOCKS5 listeners alike). The runner writes the recorder sidecar's
// task-network address to the file when it comes up, so with the #946 sidecar
// on the proxy serves the recorder and nothing else — the worker cannot skip
// recording by dialing egress directly (record-or-deny).
//
// Semantics: a missing, unreadable, or empty file denies every client. The
// runner writes the file before the worker starts, and the recorder opens no
// connections before it is written, so the deny window touches nobody. The
// file is re-read whenever its mtime or size changes, so a recorder restart
// with a new address takes effect without restarting the proxy.
type ClientAllowList struct {
	path string

	mu    sync.Mutex
	mtime time.Time
	size  int64
	ips   map[netip.Addr]struct{}
}

// NewClientAllowList returns a list backed by path. path is the in-container
// file the runner writes (the audit dir mount).
func NewClientAllowList(path string) *ClientAllowList {
	return &ClientAllowList{path: path}
}

// Allow reports whether remote ("ip:port") may use the proxy.
func (l *ClientAllowList) Allow(remote string) bool {
	host := remote
	if h, _, err := net.SplitHostPort(remote); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return false
	}
	addr = addr.Unmap()

	l.mu.Lock()
	defer l.mu.Unlock()
	if st, err := os.Stat(l.path); err == nil {
		if !st.ModTime().Equal(l.mtime) || st.Size() != l.size {
			l.ips = readAllowFile(l.path)
			l.mtime, l.size = st.ModTime(), st.Size()
		}
	} else {
		l.ips = nil
	}
	_, ok := l.ips[addr]
	return ok
}

func readAllowFile(path string) map[netip.Addr]struct{} {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	out := make(map[netip.Addr]struct{})
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if addr, err := netip.ParseAddr(line); err == nil {
			out[addr.Unmap()] = struct{}{}
		}
	}
	return out
}
