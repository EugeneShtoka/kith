//go:build !gio

// Command kith-gio is kith's desktop window drawn by Gio. This build has no window: Gio
// needs cgo and the Wayland/X11 headers, so the window builds only with the gio tag.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "kith-gio was built without its window: build it with `make build-gio` (the gio tag, cgo)")
	os.Exit(1)
}
