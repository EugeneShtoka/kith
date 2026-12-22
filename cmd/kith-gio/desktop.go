//go:build gio && !android

package main

import (
	"context"

	"gioui.org/app"
)

// keyringless: a desktop keeps the device key in its keyring, or in a file only where
// the config allows one (allow_token_file).
const keyringless = false

// faces is the text's font list: the desktop's own sans-serif, and emoji, which go-text's
// sans-serif fallback does not name, or emoji are tofu.
const faces = "sans-serif, emoji"

// picksFiles: a desktop chooses a file through internal/filedialog.
const picksFiles = true

// joinFirst asks nothing on a desktop: `kith join`, or the desktop window's Join a
// bridge, joins one.
func joinFirst(*app.Window, string) error { return nil }

// askedToOpen is a link the desktop is asked to open, which it registers no scheme for.
func askedToOpen(string) {}

// followScheme follows the desktop portal's color-scheme.
func followScheme(ctx context.Context) (scheme, <-chan scheme) { return followPortal(ctx) }
