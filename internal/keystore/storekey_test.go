package keystore

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

var errCorrupt = errors.New("corrupt")

// A key kept in a file is made once and read back after; one that is not a key, or that
// others can read, is refused and left as it was.
func TestAKeyFileIsMadeOnceAndKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "store.key")
	made, err := LoadOrCreateKeyFile(path, errCorrupt)
	if err != nil || len(made) != storeKeyLen {
		t.Fatalf("first use = %d bytes, %v; want a %d-byte key", len(made), err, storeKeyLen)
	}
	if info, serr := os.Stat(path); serr != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the key file = %v, %v; want mode 0600", info, serr)
	}
	again, err := LoadOrCreateKeyFile(path, errCorrupt)
	if err != nil || !bytes.Equal(again, made) {
		t.Fatalf("second use = %x, %v; want the key made first, %x", again, err, made)
	}

	if err := os.WriteFile(path, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateKeyFile(path, errCorrupt); !errors.Is(err, errCorrupt) {
		t.Errorf("a file that is no key = %v, want %v", err, errCorrupt)
	}
	if text, _ := os.ReadFile(path); string(text) != "not a key" {
		t.Errorf("a corrupt key file was replaced: %q", text)
	}

	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateKeyFile(path, errCorrupt); err == nil {
		t.Error("a key file others can read was taken")
	}
}
