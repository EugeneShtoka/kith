//go:build gio

package main

/*
#cgo pkg-config: x11
#include <X11/Xlib.h>
*/
import "C"

import (
	"errors"
	"image"
)

// child is the X window a video plays in (mpv --wid), a child of the Gio window, over an
// X connection of its own: Gio's Display is not ours to use off its thread.
type child struct {
	dpy *C.Display
	win C.Window
}

// openChild makes a child window of parent at r (window pixels) and shows it.
func openChild(parent uintptr, r image.Rectangle) (*child, error) {
	dpy := C.XOpenDisplay(nil)
	if dpy == nil {
		return nil, errors.New("XOpenDisplay failed")
	}
	win := C.XCreateSimpleWindow(dpy, C.Window(parent), C.int(r.Min.X), C.int(r.Min.Y),
		C.uint(r.Dx()), C.uint(r.Dy()), 0, 0, 0)
	C.XMapWindow(dpy, win)
	C.XFlush(dpy)
	return &child{dpy: dpy, win: win}, nil
}

// id is the window's X ID, as mpv's --wid takes it.
func (c *child) id() uint64 { return uint64(c.win) }

// move puts the window at r.
func (c *child) move(r image.Rectangle) {
	C.XMoveResizeWindow(c.dpy, c.win, C.int(r.Min.X), C.int(r.Min.Y), C.uint(r.Dx()), C.uint(r.Dy()))
	C.XFlush(c.dpy)
}

// close destroys the window and its connection.
func (c *child) close() {
	C.XDestroyWindow(c.dpy, c.win)
	C.XCloseDisplay(c.dpy)
}
