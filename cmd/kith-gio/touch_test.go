//go:build gio

package main

import (
	"image"
	"slices"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// finger is a router with one 100×100 area, drawn by area at a given moment.
type finger struct {
	r    input.Router
	at   time.Time
	area func(gtx C)
}

func (f *finger) frame(after time.Duration) {
	f.at = f.at.Add(after)
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Now: f.at,
		Constraints: layout.Exact(image.Pt(100, 100)), Source: f.r.Source()}
	f.area(gtx)
	f.r.Frame(gtx.Ops)
}

func (f *finger) put(kind pointer.Kind) {
	f.r.Queue(pointer.Event{Kind: kind, Source: pointer.Touch, Position: f32.Pt(50, 50)})
}

// A finger resting holdTime on a message opens its sheet, once; lifted or taken by a
// scroll sooner, it opens nothing. A finger's press selects nothing (it may be a
// scroll's start); a mouse's does, and opens no sheet however long it is held.
func TestAFingerRestingOnAMessageOpensItsSheet(t *testing.T) {
	u := &ui{th: material.NewTheme()}
	var tag press
	helds, presses := 0, 0
	f := &finger{at: time.Unix(1000, 0)}
	f.area = func(gtx C) {
		u.copyable(gtx, &tag, "hi", func(gtx C) D { return D{Size: gtx.Constraints.Max} }, func() { presses++ }, func() { helds++ })
	}
	f.frame(0)
	f.put(pointer.Press)
	f.frame(0)
	f.frame(holdTime / 2)
	if helds != 0 {
		t.Fatal("opened before the finger rested holdTime")
	}
	f.frame(holdTime / 2)
	f.frame(holdTime)
	if helds != 1 || presses != 0 {
		t.Fatalf("held %d times, pressed %d; want once, none", helds, presses)
	}
	f.put(pointer.Release)
	for _, end := range []pointer.Kind{pointer.Release, pointer.Cancel} {
		f.put(pointer.Press)
		f.frame(holdTime / 2)
		f.put(end)
		f.frame(holdTime)
		if helds != 1 {
			t.Fatalf("a press ended by %v after half the time opened the sheet", end)
		}
	}
	f.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(50, 50)})
	f.frame(0)
	f.frame(holdTime)
	if helds != 1 || presses != 1 {
		t.Errorf("a mouse press: held %d, pressed %d; want 1, 1", helds, presses)
	}
}

// A room's row held holdTime opens its sheet, and the finger lifted then does not open
// the room; a quick tap still does.
func TestAHeldRowIsNoTap(t *testing.T) {
	u := &ui{}
	var btn widget.Clickable
	helds, taps := 0, 0
	f := &finger{at: time.Unix(1000, 0)}
	f.area = func(gtx C) {
		if u.tapped(gtx, &btn) {
			taps++
		}
		if u.held(gtx, &btn) {
			helds++
		}
		btn.Layout(gtx, func(gtx C) D { return D{Size: gtx.Constraints.Max} })
	}
	f.frame(0)
	f.put(pointer.Press)
	f.frame(0)
	f.frame(holdTime)
	f.frame(time.Second)
	f.put(pointer.Release)
	f.frame(0)
	if helds != 1 || taps != 0 {
		t.Fatalf("held: %d sheets, %d taps; want 1, 0", helds, taps)
	}
	f.put(pointer.Press)
	f.frame(0)
	f.put(pointer.Release)
	f.frame(holdTime / 5)
	f.frame(holdTime)
	if helds != 1 || taps != 1 {
		t.Errorf("tapped: %d sheets, %d taps; want 1, 1", helds, taps)
	}
}

// sheetLabels is what the sheet open offers.
func sheetLabels(u *ui) []string {
	if u.phone.sheet == nil {
		return nil
	}
	var out []string
	for _, a := range u.phone.sheet.actions {
		out = append(out, a.label)
	}
	return out
}

// A message's sheet offers what applies to it: Edit and Delete only on your own, the
// links' rows only with a link, nothing on one deleted; a row runs its key's action on
// that message, not on the one selected, and none once the message is no longer shown.
func TestAMessagesSheetOffersAndRunsWhatAppliesToIt(t *testing.T) {
	u := &ui{w: new(app.Window), th: material.NewTheme(), pal: themeOf(config.Config{}, config.Device{}),
		selves: map[string]bool{"@me:x": true}, narrow: true}
	u.timeline.msgs = []domain.Message{
		{ID: "$mine", Sender: "@me:x", Body: "see https://example.org"},
		{ID: "$theirs", Sender: "@dana:x", Body: "hi"},
		{ID: "$gone", Sender: "@dana:x", Redacted: true},
	}
	u.timeline.shown, u.timeline.sel = []int{0, 1, 2}, "$gone"
	u.messageSheet(u.timeline.msgs[0])
	mine := sheetLabels(u)
	u.messageSheet(u.timeline.msgs[1])
	theirs := sheetLabels(u)
	for _, want := range []string{"Edit", "Delete", "Open link", "Copy link", "Reply"} {
		if !slices.Contains(mine, want) {
			t.Errorf("your own message's sheet %q lacks %s", mine, want)
		}
	}
	if slices.Contains(theirs, "Edit") || slices.Contains(theirs, "Delete") || slices.Contains(theirs, "Open link") {
		t.Errorf("another's message offers %q", theirs)
	}
	u.phone.sheet = nil
	if u.messageSheet(u.timeline.msgs[2]); u.phone.sheet != nil {
		t.Errorf("a deleted message offers %q", sheetLabels(u))
	}
	gtx := layout.Context{Ops: new(op.Ops)}
	u.messageSheet(u.timeline.msgs[1])
	s := u.phone.sheet
	s.btns[slices.Index(theirs, "Reply")].Click()
	u.sheetClicks(t.Context(), gtx)
	if u.phone.sheet != nil || u.aim.replyTo != "$theirs" {
		t.Fatalf("Reply: sheet %v, replying to %q; want closed, $theirs", u.phone.sheet != nil, u.aim.replyTo)
	}
	u.aim.replyTo = ""
	u.messageSheet(u.timeline.msgs[1])
	u.timeline.shown = []int{0}
	u.phone.sheet.btns[slices.Index(theirs, "Reply")].Click()
	u.sheetClicks(t.Context(), gtx)
	if u.aim.replyTo != "" {
		t.Errorf("a message no longer shown was replied to as %q", u.aim.replyTo)
	}
}

// A room's sheet runs its rows on that room: Name this room asks for the name; Their
// card is offered on a direct chat only.
func TestARoomsSheetRunsOnThatRoom(t *testing.T) {
	u := &ui{w: new(app.Window), th: material.NewTheme(), pal: themeOf(config.Config{}, config.Device{}), narrow: true}
	u.takeRooms(u.beginRoomRead(), []domain.Room{{ID: "!g:x", Name: "Group"}, {ID: "!d:x", Name: "Dana", IsDirect: true}})
	u.roomSheet(u.rooms[0])
	if labels := sheetLabels(u); slices.Contains(labels, "Their card") || !slices.Contains(labels, "Name this room") {
		t.Fatalf("a group's sheet offers %q", labels)
	}
	u.roomSheet(u.rooms[1])
	labels := sheetLabels(u)
	if !slices.Contains(labels, "Their card") {
		t.Fatalf("a direct chat's sheet offers %q", labels)
	}
	u.phone.sheet.btns[slices.Index(labels, "Name this room")].Click()
	u.sheetClicks(t.Context(), layout.Context{Ops: new(op.Ops)})
	if u.prompting == nil || u.roomAt != "!d:x" {
		t.Errorf("Name this room: prompt %v, on %q; want asked, on !d:x", u.prompting != nil, u.roomAt)
	}
}
