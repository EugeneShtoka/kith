//go:build windows || darwin

package session

import (
	"crypto/rand"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// In the real Credential Manager or Keychain, a secret and a session too large for an
// entry are saved, read back, replaced and deleted, leaving nothing; a small one is one entry.
func TestTheOSKeyringKeepsLargeLogins(t *testing.T) {
	service := "kith-test-" + rand.Text()
	t.Cleanup(func() { _ = keyring.DeleteAll(service) })
	held := func() int {
		t.Helper()
		accts, err := keyring.ListUsers(service)
		if err != nil {
			t.Fatal(err)
		}
		return len(accts)
	}

	for _, value := range []string{"small", strings.Repeat("cookie=é; ", 2000), strings.Repeat("other=ש; ", 500), "small"} {
		if err := StoreSecret(service, "linkedin|שלום", value); err != nil {
			t.Fatalf("store %d bytes: %v", len(value), err)
		}
		if got, err := Secret(service, "linkedin|שלום"); err != nil || got != value {
			t.Fatalf("stored %d bytes, read %d: %v", len(value), len(got), err)
		}
		if n := held(); (n == 1) != (value == "small") {
			t.Fatalf("%d bytes are kept in %d entries", len(value), n)
		}
	}
	if err := StoreSecret(service, "linkedin|שלום", strings.Repeat("x", 10000)); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSecret(service, "linkedin|שלום"); err != nil || held() != 0 {
		t.Fatalf("delete = %v, leaving %d entries", err, held())
	}

	st := Store{Service: service, Account: "main|matrix|a", File: filepath.Join(t.TempDir(), "session")}
	want := domain.Session{UserID: "@ada:x", AccessToken: strings.Repeat("t", 9000)}
	if err := Save(st, want, false); err != nil {
		t.Fatal(err)
	}
	if got, found, err := Load(st, false); err != nil || !found || got != want {
		t.Fatalf("the session reads back found=%v, %v", found, err)
	}
	if err := Forget(st, false); err != nil || held() != 0 {
		t.Fatalf("forget = %v, leaving %d entries", err, held())
	}
}
