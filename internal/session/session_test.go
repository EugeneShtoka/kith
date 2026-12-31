package session

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrg/xdg"
	"github.com/zalando/go-keyring"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// withTempState points the file fallback at a temp dir and returns the path of
// sample()'s account file in it.
// defaultService is the default keyring service; secrets under it are found from any.
const defaultService = "kith"

func withTempState(t *testing.T) string {
	t.Helper()
	// Registered first, so the reload runs after the environment is restored.
	t.Cleanup(xdg.Reload)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	xdg.Reload()
	return storeOf(sample().UserID).File
}

// storeOf is the store of user's Matrix account in a test instance.
func storeOf(user string) Store {
	return MatrixStore(domain.Storage{
		Instance: "test", StateDir: filepath.Join(xdg.StateHome, "kith"), KeyringService: defaultService,
	}, domain.AccountKey(user))
}

func sample() domain.Session {
	return domain.Session{
		Homeserver:  "https://matrix.example.org",
		UserID:      "@alice:example.org",
		DeviceID:    "DEVICE1",
		AccessToken: "syt_token",
	}
}

func TestKeyringRoundTrip(t *testing.T) {
	keyring.MockInit()
	path := withTempState(t)

	want := sample()
	if err := Save(storeOf(want.UserID), want, false); err != nil {
		t.Fatalf("Save() = %v", err)
	}
	// The keyring holds it, so no plaintext fallback file should exist.
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("fallback file present after keyring Save; stat err = %v", err)
	}

	got, found, err := Load(storeOf(want.UserID), false)
	if err != nil || !found {
		t.Fatalf("Load() = %+v, found=%v, err=%v", got, found, err)
	}
	if got != want {
		t.Errorf("Load() = %+v, want %+v", got, want)
	}
}

func TestPickleKeyIsStableAndGenerated(t *testing.T) {
	keyring.MockInit()

	first, err := LoadOrCreatePickleKey(storeOf("@alice:example.org"))
	if err != nil {
		t.Fatalf("LoadOrCreatePickleKey(storeOf()) error = %v", err)
	}
	if len(first) != pickleKeyLen {
		t.Fatalf("pickle key len = %d, want %d", len(first), pickleKeyLen)
	}
	// A second call returns the same persisted key.
	second, _ := LoadOrCreatePickleKey(storeOf("@alice:example.org"))
	if !bytes.Equal(second, first) {
		t.Error("pickle key changed between calls; must be stable")
	}
	// A different user gets a different key.
	other, _ := LoadOrCreatePickleKey(storeOf("@bob:example.org"))
	if bytes.Equal(other, first) {
		t.Error("pickle key should differ per user")
	}
}

func TestPickleKeyWithoutKeyring(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret store"))
	if _, err := LoadOrCreatePickleKey(storeOf("@alice:example.org")); !errors.Is(err, ErrNoSecretStore) {
		t.Errorf("error = %v, want ErrNoSecretStore", err)
	}
}

func TestLoadNoSessionIsNotFound(t *testing.T) {
	keyring.MockInit()
	withTempState(t)

	got, found, err := Load(storeOf("@nobody:example.org"), false)
	if found || err != nil {
		t.Errorf("Load(unknown) = %+v, found=%v, err=%v; want zero, false, nil", got, found, err)
	}
}

func TestNoKeyringWithoutOptInIsNotPersisted(t *testing.T) {
	keyring.MockInitWithError(keyring.ErrUnsupportedPlatform)
	path := withTempState(t)

	err := Save(storeOf(sample().UserID), sample(), false)
	if !errors.Is(err, ErrNoSecretStore) {
		t.Fatalf("Save() = %v, want ErrNoSecretStore", err)
	}
	if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("token written to disk without opt-in; stat err = %v", statErr)
	}
	// Nothing to resume: Load reports first-run.
	if _, found, lerr := Load(storeOf(sample().UserID), false); found || lerr != nil {
		t.Errorf("Load() = found=%v, err=%v; want false, nil", found, lerr)
	}
}

func TestFileFallbackWhenOptedIn(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret store"))
	path := withTempState(t)

	want := sample()
	if err := Save(storeOf(want.UserID), want, true); err != nil {
		t.Fatalf("Save() = %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("fallback file missing: %v", err)
	}
	if perm := info.Mode().Perm(); perm != ownerOnly {
		t.Errorf("fallback perm = %#o, want %#o", perm, ownerOnly)
	}

	got, found, err := Load(storeOf(want.UserID), true)
	if err != nil || !found {
		t.Fatalf("Load() = %+v, found=%v, err=%v", got, found, err)
	}
	if got != want {
		t.Errorf("Load() = %+v, want %+v", got, want)
	}
}

func TestFileFallbackRejectsInsecurePerms(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret store"))
	path := withTempState(t)

	if err := Save(storeOf(sample().UserID), sample(), true); err != nil {
		t.Fatalf("Save() = %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	if _, _, err := Load(storeOf(sample().UserID), true); err == nil {
		t.Error("Load() of group/other-readable fallback = nil error, want error")
	}
}

func TestAFailedSaveKeepsThePreviousSession(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions, so the write cannot be made to fail this way")
	}
	keyring.MockInitWithError(errors.New("no secret store"))
	path := withTempState(t)

	first := sample()
	if err := Save(storeOf(first.UserID), first, true); err != nil {
		t.Fatalf("first Save() = %v", err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	dir := filepath.Dir(path)
	if cerr := os.Chmod(dir, 0o500); cerr != nil {
		t.Fatalf("could not make the directory read-only: %v", cerr)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	second := sample()
	second.AccessToken = "syt_a_completely_different_token"
	if saveErr := Save(storeOf(second.UserID), second, true); saveErr == nil {
		t.Fatal("saving into an unwritable directory reported success")
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the previous session file is gone after a failed save: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("a failed save changed the stored session.\nbefore: %s\nafter:  %s", before, after)
	}
}

func TestSaveLeavesNoTempFileBehind(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret store"))
	path := withTempState(t)

	if err := Save(storeOf(sample().UserID), sample(), true); err != nil {
		t.Fatalf("Save() = %v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != filepath.Base(path) {
			t.Errorf("left %s behind beside the session file", e.Name())
		}
	}
}

func TestALockedKeyringIsNotReportedAsAFirstRun(t *testing.T) {
	keyring.MockInitWithError(errors.New("org.freedesktop.DBus.Error.TimedOut: keyring is locked"))
	withTempState(t)

	got, found, err := Load(storeOf(sample().UserID), false)
	if err == nil {
		t.Fatalf("Load() = %+v found=%v err=nil; a locked keyring must not read as a first run",
			got, found)
	}
	if found {
		t.Error("Load() reported a session it could not read")
	}
}

func TestSaveExplainsWhyTheSecretStoreRefused(t *testing.T) {
	keyring.MockInitWithError(errors.New("org.freedesktop.DBus.Error.TimedOut: keyring is locked"))
	withTempState(t)

	err := Save(storeOf(sample().UserID), sample(), false)
	if !errors.Is(err, ErrNoSecretStore) {
		t.Fatalf("Save() = %v, want it to wrap ErrNoSecretStore", err)
	}
	if !strings.Contains(err.Error(), "locked") {
		t.Errorf("error %q drops the reason the keyring gave", err)
	}
}

func other() domain.Session {
	return domain.Session{
		Homeserver:  "https://work.example.org",
		UserID:      "@bob:work.example.org",
		DeviceID:    "DEVICE2",
		AccessToken: "syt_other",
	}
}

// Two profiles on the file fallback each keep their own session.
func TestFileFallbackIsPerAccount(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret store"))
	withTempState(t)

	a, b := sample(), other()
	if err := Save(storeOf(a.UserID), a, true); err != nil {
		t.Fatal(err)
	}
	if err := Save(storeOf(b.UserID), b, true); err != nil {
		t.Fatal(err)
	}
	if storeOf(a.UserID).File == storeOf(b.UserID).File {
		t.Fatal("two accounts share one fallback file")
	}
	for _, want := range []domain.Session{a, b} {
		got, found, err := Load(storeOf(want.UserID), true)
		if err != nil || !found || got != want {
			t.Errorf("Load(%s) = %+v found=%v err=%v, want %+v", want.UserID, got, found, err, want)
		}
	}
}

// A keyring save for one account removes only that account's plaintext file.
func TestKeyringSaveRemovesOnlyItsOwnFile(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret store"))
	withTempState(t)
	a, b := sample(), other()
	if err := Save(storeOf(a.UserID), a, true); err != nil {
		t.Fatal(err)
	}
	if err := Save(storeOf(b.UserID), b, true); err != nil {
		t.Fatal(err)
	}

	keyring.MockInit()
	if err := Save(storeOf(a.UserID), a, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(storeOf(a.UserID).File); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a's plaintext file survived a keyring save; stat err = %v", err)
	}
	if _, err := os.Stat(storeOf(b.UserID).File); err != nil {
		t.Errorf("a's keyring save deleted b's session file: %v", err)
	}
	if got, found, err := Load(storeOf(b.UserID), true); err != nil || !found || got != other() {
		t.Errorf("Load(b) = %+v found=%v err=%v", got, found, err)
	}
}

// A corrupt pickle key is never replaced: only it opens the existing crypto store.
func TestACorruptPickleKeyIsKeptAndReported(t *testing.T) {
	keyring.MockInit()
	acct := storeOf("@alice:example.org").Account + "|pickle"
	for _, corrupt := range []string{"not base64!", "c2hvcnQ="} { // garbage, and too short
		if err := keyring.Set(defaultService, acct, corrupt); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOrCreatePickleKey(storeOf("@alice:example.org")); !errors.Is(err, ErrCorruptPickleKey) {
			t.Errorf("LoadOrCreatePickleKey(storeOf()) with %q stored: error = %v, want ErrCorruptPickleKey", corrupt, err)
		}
		if kept, err := keyring.Get(defaultService, acct); err != nil || kept != corrupt {
			t.Errorf("the entry became %q (err %v); want it left as %q", kept, err, corrupt)
		}
	}
}

// A network store's key is made once and kept in the keyring, one per store; one that
// is not a key is reported naming the entry and left as it is; without a keyring there
// is no key, and nothing is written anywhere.
func TestStoreKeys(t *testing.T) {
	keyring.MockInit()
	wa, err := LoadOrCreateStoreKey("kith-test", "inst", "whatsapp")
	if err != nil || len(wa) != pickleKeyLen {
		t.Fatalf("first WhatsApp key: %d bytes, %v", len(wa), err)
	}
	again, err := LoadOrCreateStoreKey("kith-test", "inst", "whatsapp")
	if err != nil || !bytes.Equal(again, wa) {
		t.Errorf("the key changed between opens (%v)", err)
	}
	msgr, err := LoadOrCreateStoreKey("kith-test", "inst", "messenger")
	if err != nil || bytes.Equal(msgr, wa) {
		t.Errorf("Messenger's store shares WhatsApp's key (%v)", err)
	}

	if err = keyring.Set("kith-test", "inst|whatsapp-store", "not a key"); err != nil {
		t.Fatal(err)
	}
	_, err = LoadOrCreateStoreKey("kith-test", "inst", "whatsapp")
	if !errors.Is(err, ErrCorruptStoreKey) || !strings.Contains(err.Error(), "inst|whatsapp-store") {
		t.Errorf("a corrupt key: %v, want ErrCorruptStoreKey naming the entry", err)
	}
	if kept, _ := keyring.Get("kith-test", "inst|whatsapp-store"); kept != "not a key" {
		t.Errorf("the corrupt entry was replaced with %q", kept)
	}

	keyring.MockInitWithError(errors.New("no secret store"))
	dir := t.TempDir()
	t.Chdir(dir)
	if _, err := LoadOrCreateStoreKey("kith-test", "inst", "whatsapp"); !errors.Is(err, ErrNoSecretStore) {
		t.Errorf("no keyring: %v, want ErrNoSecretStore", err)
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Errorf("without a keyring, a key went to %v", files)
	}
}

// A secret the store refuses says why, and not to set allow_token_file, which does
// nothing for a secret.
func TestStoreSecretSaysWhyItFailed(t *testing.T) {
	reason := errors.New("the keyring is locked")
	keyring.MockInitWithError(reason)
	if err := StoreSecret("kith", "groq", "k1"); !errors.Is(err, reason) || errors.Is(err, ErrNoSecretStore) {
		t.Errorf("StoreSecret() = %v, want the keyring's own reason", err)
	}
}
