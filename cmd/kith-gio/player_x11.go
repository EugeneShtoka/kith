//go:build gio && !android && !windows

package main

/*
#cgo pkg-config: x11
#include <X11/Xlib.h>
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"image"
	"net"
	"os/exec"
	"time"

	"gioui.org/app"
	"gioui.org/io/event"
)

// takeView keeps the Gio window's X11 ID, which a video's window is made a child of.
func (u *ui) takeView(e event.Event) {
	if v, ok := e.(app.X11ViewEvent); ok {
		u.mu.Lock()
		u.view = v.Window
		u.mu.Unlock()
	}
}

// parentView is the window a video's window is a child of: the Gio window's X11 ID.
func (u *ui) parentView() uintptr { return u.view }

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

// overlay: the Gio window draws a desktop's controls (ownControls).
func (*child) overlay(int) {}

// tap: a desktop's controls are the Gio window's.
func (*child) tap() {}

// asks: a desktop's controls are the Gio window's.
func (*child) asks() []string { return nil }

const mpvBinary = "mpv"

// ipcPath is the socket mpv listens on for file.
func ipcPath(file string) string { return file + ".sock" }

// dialMPV connects to mpv's socket.
func dialMPV(path string) (ipcConn, error) {
	dialer := net.Dialer{Timeout: time.Second}
	conn, err := dialer.DialContext(context.Background(), "unix", path)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", path, err)
	}
	return conn, nil
}

// reap collects the killed mpv.
func reap(mpv *exec.Cmd) { go func() { _ = mpv.Wait() }() }
