//go:build gio

package main

import (
	"context"
	"image"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// spanWindow is a window showing msgs in its timeline, drawn and fed events through a
// real input router, as the window's frames are.
type spanWindow struct {
	t      *testing.T
	u      *ui
	r      input.Router
	height int // the timeline's, 800 unless a test makes it scroll
}

func newSpanWindow(t *testing.T, msgs ...domain.Message) *spanWindow {
	t.Helper()
	u := &ui{w: new(app.Window), th: material.NewTheme(), pal: themeOf(config.Config{}, config.Device{}),
		mentions: map[*widget.Editor][]domain.Mention{}, saves: map[domain.EventID]*save{}}
	u.timeline = timeline{room: "matrix:a/!r", msgs: msgs, state: map[domain.EventID]*msgState{},
		images: map[domain.EventID]*picture{}, threadBtns: map[domain.EventID]*widget.Clickable{}, slots: map[string]int{}}
	u.timeline.list.Axis = layout.Vertical
	w := &spanWindow{t: t, u: u, height: 800}
	w.frame()
	return w
}

// frame draws the timeline 600 wide and hands the frame to the router; cmds run in it
// first, as a widget's would.
func (w *spanWindow) frame(cmds ...input.Command) {
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(600, w.height)), Source: w.r.Source(), Now: time.Now()}
	for _, c := range cmds {
		gtx.Execute(c)
	}
	w.u.layoutTimeline(context.Background(), gtx)
	w.r.Frame(gtx.Ops)
}

// in is a point on id's text as last drawn, x pixels in from its start, half-way down;
// the text's box is the column's width, so a large x is past its last word.
func (w *spanWindow) in(id domain.EventID, x float32) f32.Point {
	w.t.Helper()
	box, ok := w.u.timeline.boxes[id]
	if !ok {
		w.t.Fatalf("%s's text was not drawn; drawn: %v", id, w.u.timeline.boxes)
	}
	return f32.Pt(float32(box.Min.X)+x, float32(box.Min.Y+box.Max.Y)/2)
}

// drag presses at from, moves through to, releases there, a frame after each.
func (w *spanWindow) drag(from f32.Point, to ...f32.Point) {
	w.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: from})
	w.frame()
	for _, p := range to {
		w.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p})
		w.frame()
	}
	w.r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: to[len(to)-1]})
	w.frame()
}

// copied is what Ctrl+C puts on the clipboard now, "" for nothing.
func (w *spanWindow) copied() string {
	w.r.Queue(key.Event{Name: "C", Modifiers: key.ModShortcut, State: key.Press})
	w.frame()
	_, data, ok := w.r.WriteClipboard()
	if !ok {
		return ""
	}
	return string(data)
}

// selected is the part of id's text selected now.
func (w *spanWindow) selected(id domain.EventID) string {
	return w.u.timeline.stateOf(id).text.SelectedText()
}

func spanMsgs() []domain.Message {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	return []domain.Message{
		{ID: "$a", Sender: "@ann:x", Body: "alpha one", Timestamp: at},
		{ID: "$b", Sender: "@bob:x", Body: "bravo two", Timestamp: at.Add(time.Minute)},
		{ID: "$c", Sender: "@ann:x", Body: "charlie three", Timestamp: at.Add(2 * time.Minute)},
		{ID: "$d", Sender: "@ann:x", Body: "delta four", Timestamp: at.Add(3 * time.Minute)},
	}
}

// A drag from one message's text into another's selects the rest of the first, every
// message between whole and the last up to the pointer, and Ctrl+C copies it all, a
// line apart; dragged upwards it selects the same way round.
func TestASelectionRunsAcrossMessages(t *testing.T) {
	const end = 500 // past every message's last word
	for name, tc := range map[string]struct {
		from, to   domain.EventID
		fromX, toX float32
	}{
		"down": {"$a", "$c", end, 0},
		"up":   {"$c", "$a", 0, end},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSpanWindow(t, spanMsgs()...)
			w.drag(w.in(tc.from, tc.fromX), w.in("$b", 20), w.in(tc.to, tc.toX))
			for id, want := range map[domain.EventID]string{tc.from: "", "$b": "bravo two", tc.to: "", "$d": ""} {
				if got := w.selected(id); got != want {
					t.Errorf("%s selects %q, want %q", id, got, want)
				}
			}
			if got := w.copied(); got != "bravo two" {
				t.Errorf("Ctrl+C copied %q, want the message between", got)
			}
		})
	}
}

// Ends within the words: the first message from the press on, the last up to the
// pointer; back in the first message, only its own selection is left, and a press
// anywhere ends the span.
func TestASpanEndsWhereThePointerIs(t *testing.T) {
	w := newSpanWindow(t, spanMsgs()...)
	w.drag(w.in("$a", 30), w.in("$c", 30))
	a, c := w.selected("$a"), w.selected("$c")
	if a == "" || a == "alpha one" || "alpha one"[len("alpha one")-len(a):] != a {
		t.Errorf("$a selects %q, want its end from the press", a)
	}
	if c == "" || c == "charlie three" || "charlie three"[:len(c)] != c {
		t.Errorf("$c selects %q, want its start to the pointer", c)
	}
	if got, want := w.copied(), a+"\nbravo two\n"+c; got != want {
		t.Errorf("Ctrl+C copied %q, want %q", got, want)
	}

	w.drag(w.in("$a", 5), w.in("$c", 30), w.in("$a", 40))
	if w.selected("$b") != "" || w.selected("$c") != "" || w.selected("$a") == "" {
		t.Errorf("back in $a: selects %q, %q, %q", w.selected("$a"), w.selected("$b"), w.selected("$c"))
	}

	ended := func(how string) {
		t.Helper()
		for _, id := range []domain.EventID{"$a", "$b", "$c"} {
			if got := w.selected(id); got != "" {
				t.Errorf("after %s, %s selects %q", how, id, got)
			}
		}
	}
	w.drag(w.in("$a", 30), w.in("$c", 30))
	w.drag(w.in("$d", 30), w.in("$d", 30))
	ended("a press in $d")

	w.drag(w.in("$a", 30), w.in("$c", 30))
	blank := f32.Pt(2, float32(w.u.timeline.boxes["$d"].Min.Y)) // the margin left of the faces
	w.drag(blank, blank)
	ended("a press on no text")

	w.drag(w.in("$a", 30), w.in("$c", 30))
	w.frame(key.FocusCmd{}) // the focus goes elsewhere, as to the composer
	w.frame()
	ended("the focus leaving")
}

// Where each text was drawn is where a press finds it: a caption under its file, and a
// message under a day's line and a sender's, select themselves from a press at their
// box's top and bottom edge.
func TestATextIsFoundWhereItWasDrawn(t *testing.T) {
	msgs := spanMsgs()
	msgs[1].Media, msgs[1].Body = &domain.Media{Type: domain.MediaFile, Name: "notes.pdf"}, "see notes"
	w := newSpanWindow(t, msgs...)
	found := func(ids ...domain.EventID) {
		t.Helper()
		for _, id := range ids {
			box := w.u.timeline.boxes[id]
			for _, y := range []int{box.Min.Y + 1, box.Max.Y - 2} {
				w.frame(key.FocusCmd{}) // no selection is left over from the last drag
				w.drag(f32.Pt(float32(box.Min.X)+1, float32(y)), f32.Pt(float32(box.Min.X)+500, float32(y)))
				if got := w.selected(id); got == "" {
					t.Errorf("%s: a drag along its box at y=%d (box %v) selects nothing", id, y, box)
				}
			}
		}
	}
	found("$a", "$b", "$d")
	// Too short to show them all and scrolled part-way into the first message, the rest
	// move up with it.
	w.height = w.u.timeline.boxes["$c"].Max.Y
	w.u.timeline.list.Position = layout.Position{First: 0, Offset: 20}
	w.frame()
	if w.u.timeline.list.Position.Offset != 20 {
		t.Fatalf("the list did not scroll: %+v", w.u.timeline.list.Position)
	}
	found("$b")
}
