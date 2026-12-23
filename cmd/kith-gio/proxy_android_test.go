//go:build gio && android

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A key kept in a file is made once and read back after; one that is not a key, or that
// others can read, is refused and left as it was.
func TestAKeyFileIsMadeOnceAndKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "store.key")
	made, err := storeKeyFile(path)
	if err != nil || len(made) != storeKeyLen {
		t.Fatalf("first use = %d bytes, %v; want a %d-byte key", len(made), err, storeKeyLen)
	}
	if info, serr := os.Stat(path); serr != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the key file = %v, %v; want mode 0600", info, serr)
	}
	again, err := storeKeyFile(path)
	if err != nil || !bytes.Equal(again, made) {
		t.Fatalf("second use = %x, %v; want the key made first, %x", again, err, made)
	}

	if err := os.WriteFile(path, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := storeKeyFile(path); !errors.Is(err, errCorruptStoreKey) {
		t.Errorf("a file that is no key = %v, want %v", err, errCorruptStoreKey)
	}
	if text, _ := os.ReadFile(path); string(text) != "not a key" {
		t.Errorf("a corrupt key file was replaced: %q", text)
	}

	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := storeKeyFile(path); err == nil {
		t.Error("a key file others can read was taken")
	}
}
