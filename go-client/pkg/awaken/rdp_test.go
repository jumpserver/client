package awaken

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRDPFilesAreIsolatedAndPrunedByAge(t *testing.T) {
	dir := t.TempDir()
	first, err := writeRDPFile(dir, "first connection")
	if err != nil {
		t.Fatal(err)
	}
	second, err := writeRDPFile(dir, "second connection")
	if err != nil {
		t.Fatal(err)
	}
	if first == second || !generatedRDPFile.MatchString(filepath.Base(first)) || !generatedRDPFile.MatchString(filepath.Base(second)) {
		t.Fatalf("expected two distinct generated RDP files, got %q and %q", first, second)
	}
	legacy := filepath.Join(dir, "existing.rdp")
	if err := os.WriteFile(legacy, []byte("existing connection"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * rdpFileRetention)
	for _, path := range []string{first, legacy} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	removeExpiredRDPFiles(dir)
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatalf("expired generated file was not removed: %v", err)
	}
	for path, want := range map[string]string{second: "second connection", legacy: "existing connection"} {
		content, err := os.ReadFile(path)
		if err != nil || string(content) != want {
			t.Fatalf("connection file %q was not preserved: %v", path, err)
		}
	}
}
