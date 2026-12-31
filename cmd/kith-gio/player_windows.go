//go:build gio

package main

import (
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"gioui.org/app"
	"gioui.org/io/event"
)

// takeView keeps the Gio window's HWND, which a video's window is made a child of.
func (u *ui) takeView(e event.Event) {
	if v, ok := e.(app.Win32ViewEvent); ok {
		u.mu.Lock()
		u.view = v.HWND
		u.mu.Unlock()
	}
}

// parentView is the window a video's window is a child of: the Gio window's HWND.
func (u *ui) parentView() uintptr { return u.view }

var (
	user32                       = syscall.NewLazyDLL("user32.dll")
	registerClassEx              = user32.NewProc("RegisterClassExW")
	defWindowProc                = user32.NewProc("DefWindowProcW")
	createWindowEx               = user32.NewProc("CreateWindowExW")
	destroyWindow                = user32.NewProc("DestroyWindow")
	setWindowPos                 = user32.NewProc("SetWindowPos")
	getMessage                   = user32.NewProc("GetMessageW")
	dispatchMessage              = user32.NewProc("DispatchMessageW")
	postThreadMessage            = user32.NewProc("PostThreadMessageW")
	getWindowDpiAwarenessContext = user32.NewProc("GetWindowDpiAwarenessContext")
	setThreadDpiAwarenessContext = user32.NewProc("SetThreadDpiAwarenessContext")
	getCurrentThreadID           = syscall.NewLazyDLL("kernel32.dll").NewProc("GetCurrentThreadId")
)

const (
	wsChildVisible     = 0x40000000 | 0x10000000 | 0x02000000 // WS_CHILD, WS_VISIBLE, WS_CLIPCHILDREN
	wsExNoParentNotify = 0x4
	swpFlags           = 0x4 | 0x10 | 0x4000 // SWP_NOZORDER, SWP_NOACTIVATE, SWP_ASYNCWINDOWPOS
	wmQuit             = 0x12
)

// videoClass is the class of a video's window: black, and it does nothing of its own. The
// system's STATIC asks its parent for a color at each paint, and so waits for it.
var videoClass = sync.OnceValues(func() (*uint16, error) {
	name, err := syscall.UTF16PtrFromString("kithVideo")
	if err != nil {
		return nil, err
	}
	class := struct { // a WNDCLASSEXW
		size, style                        uint32
		proc                               uintptr
		classExtra, windowExtra            int32
		instance, icon, cursor, background uintptr
		menu, name                         *uint16
		smallIcon                          uintptr
	}{proc: defWindowProc.Addr(), name: name}
	class.size = uint32(unsafe.Sizeof(class))
	class.background, _, _ = syscall.NewLazyDLL("gdi32.dll").NewProc("GetStockObject").Call(4) // BLACK_BRUSH
	if atom, _, err := registerClassEx.Call(uintptr(unsafe.Pointer(&class))); atom == 0 {
		return nil, err
	}
	return name, nil
})

// child is the window a video plays in (mpv --wid), a child of the Gio window. A window
// belongs to the thread that made it, which must answer its messages, so it has a thread
// of its own. Gio's thread stands still while a frame is drawn, so the
// frame may wait for nothing that waits for it: the window tells its parent nothing, and
// moves and the close are posted.
type child struct{ win, thread uintptr }

// openChild makes a child window of parent at r (window pixels) and shows it.
func openChild(parent uintptr, r image.Rectangle) (*child, error) {
	class, err := videoClass()
	if err != nil {
		return nil, fmt.Errorf("the video's window: %w", err)
	}
	c, made := &child{}, make(chan error)
	go func() {
		runtime.LockOSThread() // never unlocked: the thread ends with the window
		// A child must have its parent's DPI awareness.
		dpi, _, _ := getWindowDpiAwarenessContext.Call(parent)
		_, _, _ = setThreadDpiAwarenessContext.Call(dpi)
		c.thread, _, _ = getCurrentThreadID.Call()
		var werr error
		c.win, _, werr = createWindowEx.Call(wsExNoParentNotify, uintptr(unsafe.Pointer(class)), 0, wsChildVisible,
			uintptr(r.Min.X), uintptr(r.Min.Y), uintptr(r.Dx()), uintptr(r.Dy()), parent, 0, 0, 0)
		if c.win == 0 {
			made <- fmt.Errorf("the video's window: %w", werr)
			return
		}
		made <- nil
		var msg [64]byte // a MSG, 48 bytes
		for {
			// 0 is WM_QUIT (close), -1 an error.
			if got, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0); int32(got) <= 0 {
				break
			}
			_, _, _ = dispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
		}
		_, _, _ = destroyWindow.Call(c.win) // may wait for Gio's thread; nothing waits for this one
	}()
	if err := <-made; err != nil {
		return nil, err
	}
	return c, nil
}

// id is the window's HWND, as mpv's --wid takes it.
func (c *child) id() uint64 { return uint64(c.win) }

// move puts the window at r.
func (c *child) move(r image.Rectangle) {
	_, _, _ = setWindowPos.Call(c.win, 0, uintptr(r.Min.X), uintptr(r.Min.Y), uintptr(r.Dx()), uintptr(r.Dy()), swpFlags)
}

// close ends the window's thread, which destroys it.
func (c *child) close() { _, _, _ = postThreadMessage.Call(c.thread, wmQuit, 0, 0) }

// overlay: the Gio window draws a desktop's controls (ownControls).
func (*child) overlay(int) {}

// tap: a desktop's controls are the Gio window's.
func (*child) tap() {}

// asks: a desktop's controls are the Gio window's.
func (*child) asks() []string { return nil }

// mpvBinary is named whole: mpv alone finds mpv.com first, which opens a console.
const mpvBinary = "mpv.exe"

// ipcPath is the named pipe mpv listens on for file; it makes no Unix socket here.
func ipcPath(file string) string { return `\\.\pipe\` + filepath.Base(file) }

// dialMPV opens mpv's pipe, overlapped, or its deadlines would not hold.
func dialMPV(path string) (ipcConn, error) {
	f, err := os.OpenFile(path, os.O_RDWR|syscall.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// reap waits for the killed mpv: a file it still has open cannot be removed, as
// stopLocked does next.
func reap(mpv *exec.Cmd) { _ = mpv.Wait() }
