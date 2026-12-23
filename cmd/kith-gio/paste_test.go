//go:build gio

package main

import (
	"image"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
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

// The main composer takes a drop and, under its drop target, a click on its buttons:
// Poll opens the poll form.
func TestTheComposerTakesClicksUnderItsDropTarget(t *testing.T) {
	u := &ui{w: new(app.Window), current: "matrix:a/!r", th: material.NewTheme(), pal: themeOf(config.Config{}, config.Device{}),
		mentions: map[*widget.Editor][]domain.Mention{}, spells: map[*widget.Editor]*spelling{}}
	var r input.Router
	var dims layout.Dimensions
	frame := func() {
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(600, 400)}, Source: r.Source(), Now: time.Now()}
		dims = u.layoutEditor(t.Context(), gtx, &u.composer, &u.attachBtn, "A message", "")
		r.Frame(gtx.Ops)
	}
	frame()
	r.Queue(input.DropEvent{Position: f32.Pt(float32(dims.Size.X)/2, float32(dims.Size.Y)/2), Type: "text/uri-list",
		Open: func() io.ReadCloser { return io.NopCloser(strings.NewReader("file:///home/a/x.png\r\n")) }})
	frame()
	if u.confirm == nil || u.confirm.question != "Send x.png here?" {
		t.Errorf("a drop on the composer asked %+v", u.confirm)
	}
	// The action row is the composer's bottom: click along it until Poll answers.
	for y := dims.Size.Y - 1; y > dims.Size.Y-60 && u.asking == nil; y -= 4 {
		for x := 0; x < dims.Size.X && u.asking == nil; x += 8 {
			at := f32.Pt(float32(x), float32(y))
			r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
				pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at})
			frame()
		}
	}
	if u.asking == nil {
		t.Error("no click on the composer reached its buttons")
	}
}
