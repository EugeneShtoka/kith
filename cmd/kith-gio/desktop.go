//go:build gio && !android

package main

import (
	"context"
	"crypto"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"gioui.org/app"
	"gioui.org/font"

	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/filedialog"
	"github.com/EugeneShtoka/kith/internal/keystore"
)

// clientKey is this machine's device key as a client of a bridge, made on first use: in
// its keyring, or in a file only where the config allows one (allow_token_file).
func clientKey(storage domain.Storage, allowFile bool) (crypto.Signer, error) {
	key, err := keystore.LoadOrCreateDeviceKey(keystore.DeviceStore(storage, "client-device"), allowFile)
	if err != nil {
		return nil, err
	}
	return key, nil
}

// faces is the text's font list: the desktop's own sans-serif, and emoji, which go-text's
// sans-serif fallback does not name, or emoji are tofu.
const faces = "sans-serif, emoji"

// ownFonts are none on a desktop: its own emoji font draws.
func ownFonts() []font.FontFace { return nil }

// picksFiles: a desktop chooses a file through internal/filedialog.
const picksFiles = true

// notifyHere posts nothing on a desktop: kith-notify shows its notifications.
func (*ui) notifyHere(context.Context) {}

// ruleChannels: a desktop gives a rule its own sound by [notifications.sounds].
const ruleChannels = false

// openNotificationSettings is never called on a desktop: ruleChannels is false.
func openNotificationSettings() error { return nil }

// askToNotify asks nothing on a desktop: kith-notify needs no permission.
func (*ui) askToNotify() {}

// runInBackground does nothing on a desktop: a window there runs until it is closed.
func runInBackground(bool) {}

// chooseFile asks the desktop portal for a file.
var chooseFile = filedialog.File

// joinFirst asks nothing on a desktop: `kith join`, or the desktop window's Join a
// bridge, joins one.
func joinFirst(*app.Window, string) error { return nil }

// askedToOpen is a link the desktop is asked to open, which it registers no scheme for.
func askedToOpen(string) {}

// setRuntimeDir leaves the desktop's XDG_RUNTIME_DIR as it is.
func setRuntimeDir() {}

// useLocalZone leaves time.Local as Go found it in TZ and /etc/localtime.
func useLocalZone() {}

// startProxy starts nothing: kith-proxy runs as a user service beside a desktop's clients.
func startProxy(string) {}

// followScheme follows the desktop portal's color-scheme.
func followScheme(ctx context.Context) (scheme, <-chan scheme) { return followPortal(ctx) }

// saveFile asks the desktop portal for a folder and writes data there as name, leaving a
// file of that name already there alone; it returns the path written.
func saveFile(ctx context.Context, name string, data []byte) (string, error) {
	home, _ := os.UserHomeDir()
	dir, err := filedialog.Folder(ctx, "Export to", home)
	if err != nil {
		return "", fmt.Errorf("choosing the folder: %w", err) // ErrCanceled still tells
	}
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- the folder the person picked
	if err != nil {
		return "", fmt.Errorf("writing %s: %w", path, err)
	}
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		return "", fmt.Errorf("writing %s: %w", path, err)
	}
	if err = f.Close(); err != nil {
		return "", fmt.Errorf("writing %s: %w", path, err)
	}
	return path, nil
}

// openURI hands href to xdg-open, which opens it in the desktop's browser or mail app.
func openURI(href string) error {
	// #nosec G204 -- xdg-open, one argument and no shell; openLink lets only http(s) and mailto through
	if err := exec.CommandContext(context.Background(), "xdg-open", href).Run(); err != nil {
		return fmt.Errorf("xdg-open: %w", err)
	}
	return nil
}
