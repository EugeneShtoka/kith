//go:build gio

package main

import (
	"bytes"
	"image"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// parentWindow is a window whose thread answers no messages, as Gio's does not while a
// frame is drawn, until drawn is called.
func parentWindow(t *testing.T) (parent uintptr, drawn func()) {
	t.Helper()
	made, done := make(chan uintptr), make(chan struct{})
	go func() {
		runtime.LockOSThread()
		class, _ := syscall.UTF16PtrFromString("STATIC")
		win, _, _ := createWindowEx.Call(0, uintptr(unsafe.Pointer(class)), 0, 0x10000000|0x02000000, 0, 0, 640, 480, 0, 0, 0, 0)
		made <- win
		<-done
		var msg [64]byte
		for {
			_, _, _ = getMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
			_, _, _ = dispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}()
	win := <-made
	if win == 0 {
		t.Fatal("no parent window")
	}
	return win, func() { close(done) }
}

// grayVideo is two seconds of gray at 64x48, as YUV4MPEG2.
func grayVideo(t *testing.T) string {
	t.Helper()
	b := bytes.NewBufferString("YUV4MPEG2 W64 H48 F10:1 Ip A1:1 C420jpeg\n")
	for range 20 {
		b.WriteString("FRAME\n")
		b.Write(bytes.Repeat([]byte{128}, 64*48*3/2))
	}
	path := filepath.Join(t.TempDir(), "kith-clip.y4m")
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAVideoPlaysInAChildWindow(t *testing.T) {
	parent, drawn := parentWindow(t)
	u := &ui{view: parent, player: &player{video: true, speed: 1, file: grayVideo(t)}}
	p := u.player
	placed := make(chan struct{})
	go func() {
		defer close(placed)
		u.place(image.Rect(10, 20, 330, 260))
		u.place(image.Rect(30, 40, 350, 280))
	}()
	select {
	case <-placed:
	case <-time.After(10 * time.Second):
		t.Fatal("placing the video waits for the parent's thread")
	}
	if p.err != nil {
		t.Fatal(p.err)
	}

	var size image.Point
	var err error
	for range 100 { // mpv takes a moment to listen, then to open the clip
		if size, err = p.picture(); err == nil && size.X > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if size != image.Pt(64, 48) {
		t.Fatalf("the picture is %v (%v), want 64x48", size, err)
	}
	find := user32.NewProc("FindWindowExW")
	var in uintptr
	for range 50 {
		if in, _, _ = find.Call(p.win.win, 0, 0, 0); in != 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if in == 0 {
		t.Error("mpv made no window in the child window")
	}
	var at struct{ left, top, right, bottom int32 }
	_, _, _ = user32.NewProc("GetClientRect").Call(p.win.win, uintptr(unsafe.Pointer(&at)))
	if at.right != 320 || at.bottom != 240 {
		t.Errorf("the child window is %dx%d, want 320x240", at.right, at.bottom)
	}
	if err := p.control([][]any{{"set_property", "pause", true}}); err != nil {
		t.Errorf("pausing: %v", err)
	}
	if _, length, err := p.progress(); err != nil || length < 1.5 || !p.paused.Load() {
		t.Errorf("progress: length %v, paused %v, %v", length, p.paused.Load(), err)
	}

	u.stopLocked()
	if _, err := os.Stat(p.file); !os.IsNotExist(err) {
		t.Errorf("the attachment is still there after the player closed: %v", err)
	}
	drawn()
	isWindow := user32.NewProc("IsWindow")
	for range 50 {
		if is, _, _ := isWindow.Call(p.win.win); is == 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Error("the child window outlived the player")
}
