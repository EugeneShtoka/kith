//go:build gio && !android

package main

import "gioui.org/app"

// keyringless: a desktop keeps the device key in its keyring, or in a file only where
// the config allows one (allow_token_file).
const keyringless = false

// joinFirst asks nothing on a desktop: `kith join`, or the desktop window's Join a
// bridge, joins one.
func joinFirst(*app.Window, string) error { return nil }

// askedToOpen is a link the desktop is asked to open, which it registers no scheme for.
func askedToOpen(string) {}
