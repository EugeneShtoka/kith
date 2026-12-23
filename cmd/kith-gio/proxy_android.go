//go:build gio && android

package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/devicekey"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/keystore"
	"github.com/EugeneShtoka/kith/internal/proxy"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// setRuntimeDir gives the proxy's socket and lock a place in the app's own files:
// Android sets no XDG_RUNTIME_DIR, and the default /run/user is not the app's. It runs
// before xdg reads the environment.
func setRuntimeDir() {
	if _, set := os.LookupEnv("XDG_RUNTIME_DIR"); set {
		return
	}
	if err := os.Setenv("XDG_RUNTIME_DIR", filepath.Join(os.Getenv("XDG_CACHE_HOME"), "run")); err != nil {
		log.Printf("the runtime folder: %v", err)
	}
}

// errCorruptStoreKey is a store key file that holds no key.
var errCorruptStoreKey = errors.New("the proxy's store key file holds no key: delete it together with the store, which is filled again")

// phoneKeys are the proxy's keys on a phone: the device key Keystore holds, and the
// store's key in a file beside the store (design-android.md decision 2).
var phoneKeys = proxy.Keys{
	Certificate: func(storage domain.Storage, allowFile bool) (tls.Certificate, error) {
		key, err := clientKey(storage, allowFile)
		if err != nil {
			return tls.Certificate{}, err
		}
		cert, err := devicekey.Certificate(key)
		if err != nil {
			return tls.Certificate{}, fmt.Errorf("this phone's device key: %w", err)
		}
		return cert, nil
	},
	StoreKey: func(storage domain.Storage) ([]byte, error) {
		key, err := storeKeyFile(storage.ProxyStorePath() + ".key")
		if err != nil {
			return nil, fmt.Errorf("the key file: %w", err)
		}
		return key, nil
	},
}

// storeKeyFile returns the store's 32-byte key kept in the file at path, making and
// keeping one (mode 0600) when there is none: the phone has no keyring, and its sandbox
// protects the app's files (design-android.md decision 2). One that is not a key, or
// that others can read, is an error and never replaced.
func storeKeyFile(path string) ([]byte, error) {
	text, found, err := keystore.ReadOwnerOnly(path, "the proxy's store key")
	if err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	if found {
		key, derr := base64.StdEncoding.DecodeString(string(text))
		if derr != nil || len(key) != storeKeyLen {
			return nil, fmt.Errorf("%w (%s)", errCorruptStoreKey, path)
		}
		return key, nil
	}
	key := make([]byte, storeKeyLen)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("make a key: %w", err)
	}
	if err := keystore.SaveFile(path, []byte(base64.StdEncoding.EncodeToString(key))); err != nil {
		return nil, fmt.Errorf("keep it: %w", err)
	}
	return key, nil
}

// storeKeyLen is a store key's length in bytes, as sealeddb takes it.
const storeKeyLen = 32

// startProxy runs the proxy in this process (design-android.md step 4), as kith-proxy
// runs beside a desktop's clients: the phone keeps a store of the bridge's answers,
// which answer the window at once, and the window is moved to the bridge's live answers
// once it answers. It returns once the proxy answers on its socket, or once it ended
// (no bridge joined, or it failed): the window then dials the bridge itself.
func startProxy(path string) {
	storage, _, err := setup.ClientStorage(path)
	if err != nil {
		log.Printf("the proxy: %v", err)
		return
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		if err := proxy.Run(context.Background(), slog.Default(), path, phoneKeys); err != nil {
			log.Printf("the proxy stopped: %v", err)
		}
	}()
	for !daemon.ProxyAnswers(context.Background(), storage) {
		select {
		case <-ended:
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
}
