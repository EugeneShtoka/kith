//go:build gio

package main

import (
	"image"
	"io"
	"slices"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
)

// Copied files win over an image, an image over text; a uri-list sends only local files.
func TestWhatAPasteSends(t *testing.T) {
	for _, tc := range []struct {
		types []string
		want  string
	}{
		{[]string{"TARGETS", "text/uri-list", "x-special/gnome-copied-files", "image/png"}, "text/uri-list"},
		{[]string{"text/html", "image/jpeg", "image/png"}, "image/png"},
		{[]string{"UTF8_STRING", "text/plain"}, ""},
	} {
		if got := pasteType(tc.types); got != tc.want {
			t.Errorf("%q: %q, want %q", tc.types, got, tc.want)
		}
	}
	if got := localFiles("file:///home/a/x%20y.png\r\n# a comment\nfile:///home/a/z.pdf\n"); !slices.Equal(got, []string{"/home/a/x y.png", "/home/a/z.pdf"}) {
		t.Errorf("files %q", got)
	}
	if got := localFiles("https://example.com/a.png\n"); got != nil {
		t.Errorf("a link read as files: %q", got)
	}
}

// A drop of local files on the composer asks to send them to the open room, as a paste
// of them does; a drop of links asks nothing.
func TestFilesDroppedOnTheComposerAreOfferedToSend(t *testing.T) {
	for _, tc := range []struct {
		list, want string
	}{
		{"file:///home/a/x%20y.png\r\n", "Send x y.png here?"},
		{"file:///home/a/x.png\r\nfile:///home/a/z.pdf\r\n", "Send 2 files here?"},
		{"https://example.com/a.png\r\n", ""},
	} {
		u := &ui{current: "matrix:a/!r"}
		var r input.Router
		frame := func() {
			gtx := layout.Context{Ops: new(op.Ops), Constraints: layout.Exact(image.Pt(100, 100)), Source: r.Source()}
			u.takeDrops(t.Context(), gtx, &u.dropTag)
			area := clip.Rect{Max: image.Pt(100, 100)}.Push(gtx.Ops)
			event.Op(gtx.Ops, &u.dropTag)
			area.Pop()
			r.Frame(gtx.Ops)
		}
		frame()
		r.Queue(input.DropEvent{Position: f32.Pt(50, 50), Type: "text/uri-list", Open: func() io.ReadCloser {
			return io.NopCloser(strings.NewReader(tc.list))
		}})
		frame()
		got := ""
		if u.confirm != nil {
			got = u.confirm.question
		}
		if got != tc.want {
			t.Errorf("%q: asked %q, want %q", tc.list, got, tc.want)
		}
	}
}
