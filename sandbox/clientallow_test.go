package sandbox

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestClientAllowList covers the record-or-deny allowlist: a missing file
// denies everyone, listed addresses pass, and the file is re-read when it
// changes (recorder restart with a new address) or disappears.
func TestClientAllowList(t *testing.T) {
	path := filepath.Join(t.TempDir(), "allow-clients")
	l := NewClientAllowList(path)

	if l.Allow("172.24.0.5:1234") {
		t.Fatal("missing file must deny")
	}
	if err := os.WriteFile(path, []byte("172.24.0.5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !l.Allow("172.24.0.5:1234") {
		t.Fatal("listed address must be allowed")
	}
	if l.Allow("172.24.0.6:1") {
		t.Fatal("unlisted address must be denied")
	}

	// Same size, newer mtime: the reload trigger is saw both fields.
	if err := os.WriteFile(path, []byte("172.24.1.5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := os.Chtimes(path, now, now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if !l.Allow("172.24.1.5:9") {
		t.Fatal("rewritten file must be re-read")
	}
	if l.Allow("172.24.0.5:1234") {
		t.Fatal("removed address must be denied")
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if l.Allow("172.24.1.5:9") {
		t.Fatal("deleted file must deny")
	}
}
