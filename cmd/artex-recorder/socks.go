// SOCKS5 relay for the recorder sidecar (#946). With the sidecar on, the
// egress proxy serves only the recorder (record-or-deny), so the worker's
// ALL_PROXY leg must come through here too. Each CONNECT is forwarded to the
// egress proxy's SOCKS5 listener — which keeps enforcing scope and writes its
// own egress.jsonl row — and logged to socks.jsonl. V1 relays this leg without
// recording bodies (the #946 proposal keeps SOCKS5 out of content capture).
package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"sync"
	"time"
)

type socksAudit struct {
	mu sync.Mutex
	f  *os.File
}

func newSocksAudit(path string) (*socksAudit, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	return &socksAudit{f: f}, nil
}

func (a *socksAudit) write(taskID, target, decision, errMsg string) {
	line, _ := json.Marshal(map[string]string{
		"ts":       time.Now().UTC().Format(time.RFC3339Nano),
		"task_id":  taskID,
		"type":     "socks_connect",
		"target":   target,
		"decision": decision,
		"error":    errMsg,
	})
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, err := a.f.Write(append(line, '\n')); err != nil {
		log.Printf("[recorder] socks audit write: %v", err)
	}
}

// serveRecorderSocks listens for SOCKS5 CONNECT requests and chains each one
// through the egress proxy's SOCKS5 listener at upstream.
func serveRecorderSocks(listen, upstream, auditPath, taskID string) error {
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	audit, err := newSocksAudit(auditPath)
	if err != nil {
		_ = ln.Close()
		return err
	}
	log.Printf("[recorder] socks5 listen=%s upstream=%s audit=%s", listen, upstream, auditPath)
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		go handleSocksConn(c, upstream, audit, taskID)
	}
}

func handleSocksConn(c net.Conn, upstream string, audit *socksAudit, taskID string) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	br := bufio.NewReader(c)

	// Greeting: VER NMETHODS METHODS...
	ver, err := br.ReadByte()
	if err != nil || ver != 0x05 {
		return
	}
	n, err := br.ReadByte()
	if err != nil {
		return
	}
	if _, err := io.CopyN(io.Discard, br, int64(n)); err != nil {
		return
	}
	if _, err := c.Write([]byte{0x05, 0x00}); err != nil {
		return
	}

	// Request: VER CMD RSV ATYP ADDR PORT — captured verbatim for replay.
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(br, hdr); err != nil || hdr[0] != 0x05 {
		return
	}
	var addrRaw []byte
	switch hdr[3] {
	case 0x01: // IPv4
		b := make([]byte, 4)
		if _, err := io.ReadFull(br, b); err != nil {
			return
		}
		addrRaw = b
	case 0x04: // IPv6
		b := make([]byte, 16)
		if _, err := io.ReadFull(br, b); err != nil {
			return
		}
		addrRaw = b
	case 0x03: // domain
		l, err := br.ReadByte()
		if err != nil {
			return
		}
		b := make([]byte, int(l))
		if _, err := io.ReadFull(br, b); err != nil {
			return
		}
		addrRaw = append([]byte{l}, b...)
	default:
		return
	}
	portRaw := make([]byte, 2)
	if _, err := io.ReadFull(br, portRaw); err != nil {
		return
	}
	target := socksTarget(hdr[3], addrRaw, portRaw)
	if hdr[1] != 0x01 { // CONNECT only
		replySocks(c, 0x07)
		audit.write(taskID, target, "deny", "command not supported")
		return
	}

	up, err := net.DialTimeout("tcp", upstream, 5*time.Second)
	if err != nil {
		replySocks(c, 0x05)
		audit.write(taskID, target, "error", "upstream unreachable: "+err.Error())
		return
	}
	defer up.Close()
	_ = up.SetDeadline(time.Now().Add(15 * time.Second))
	if _, err := up.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		replySocks(c, 0x05)
		audit.write(taskID, target, "error", "upstream handshake: "+err.Error())
		return
	}
	upReply := make([]byte, 2)
	if _, err := io.ReadFull(up, upReply); err != nil || upReply[0] != 0x05 || upReply[1] != 0x00 {
		replySocks(c, 0x05)
		audit.write(taskID, target, "error", "upstream rejected handshake")
		return
	}
	req := append(append(append([]byte{}, hdr...), addrRaw...), portRaw...)
	if _, err := up.Write(req); err != nil {
		replySocks(c, 0x05)
		audit.write(taskID, target, "error", "upstream request: "+err.Error())
		return
	}
	// Upstream reply: VER REP RSV ATYP BND.ADDR BND.PORT
	ur := make([]byte, 4)
	if _, err := io.ReadFull(up, ur); err != nil || ur[0] != 0x05 {
		replySocks(c, 0x05)
		audit.write(taskID, target, "error", "upstream reply: "+err.Error())
		return
	}
	var skip int
	switch ur[3] {
	case 0x01:
		skip = 4
	case 0x04:
		skip = 16
	case 0x03:
		lb := make([]byte, 1)
		if _, err := io.ReadFull(up, lb); err != nil {
			return
		}
		skip = int(lb[0])
	default:
		return
	}
	if _, err := io.CopyN(io.Discard, up, int64(skip+2)); err != nil {
		return
	}
	if ur[1] != 0x00 {
		replySocks(c, ur[1])
		audit.write(taskID, target, "deny", fmt.Sprintf("egress reply code 0x%02x", ur[1]))
		return
	}
	if _, err := c.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}
	audit.write(taskID, target, "allow", "")
	_ = c.SetDeadline(time.Time{})
	_ = up.SetDeadline(time.Time{})

	// Half-close both directions like a TCP relay should: without CloseWrite
	// each side waits for the other's EOF, the egress proxy never finishes its
	// relay, and its socks5 audit row never lands (#946 chain stall).
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(up, br)
		if tc, ok := up.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(c, up)
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	wg.Wait()
}

func replySocks(c net.Conn, code byte) {
	_, _ = c.Write([]byte{0x05, code, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
}

func socksTarget(atyp byte, addrRaw, portRaw []byte) string {
	port := binary.BigEndian.Uint16(portRaw)
	switch atyp {
	case 0x01:
		return fmt.Sprintf("%s:%d", net.IP(addrRaw), port)
	case 0x04:
		return fmt.Sprintf("[%s]:%d", net.IP(addrRaw), port)
	case 0x03:
		return fmt.Sprintf("%s:%d", string(addrRaw[1:]), port)
	}
	return ""
}
