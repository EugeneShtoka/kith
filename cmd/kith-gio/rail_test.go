//go:build gio

package main

import (
	"image"
	"slices"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// The columns are as wide as the window's settings say, where the room pane starts
// too; as icons only, each space still says its name to a screen reader and shows its
// unread.
func TestTheColumnsAreAsWideAsSet(t *testing.T) {
	for _, tc := range []struct {
		name  string
		scale windowScale
		left  int
	}{
		{"the defaults", defaultScale, 170 + 1 + 300 + 1},
		{"a narrower list", windowScale{RoomList: 225}, 170 + 1 + 225 + 1},
		{"icons only", windowScale{RoomList: 225, SpaceIcons: true}, 60 + 1 + 225 + 1},
		{"no room list", windowScale{RoomsHidden: true}, 170 + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, _, _ := phoneUI(t)
			u.pal, u.scale = themeOf(config.Config{}, config.Device{}), &scaleStore{now: tc.scale}
			u.unread = map[domain.RoomID]domain.Unread{"!a": {Messages: 7, Counted: true}}
			u.rail.rows = []domain.RailRow{{Key: "tag:Work", Label: "Work"}, {Key: "tag:Fam", Label: "Family", Icon: "🏠"}, {Key: "tag:In", Label: "Invites", CountInLabel: true}}
			u.rail.holds = []map[domain.RoomID]bool{{"!a": true}, {}, {"!b": true}}
			u.rail.btns = make([]widget.Clickable, 3)
			u.rail.list.Axis = layout.Vertical
			u.local = true
			r := new(input.Router)
			gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
				Constraints: layout.Constraints{Max: image.Pt(1200, 800)}, Source: r.Source()}
			u.measure(gtx)
			panes := u.panes(t.Context())
			dims := layout.Flex{}.Layout(gtx, panes[:len(panes)-1]...)
			if u.leftWidth != tc.left || dims.Size.X != tc.left {
				t.Errorf("the room pane starts at %d, the columns drawn %d wide; want %d", u.leftWidth, dims.Size.X, tc.left)
			}
			r.Frame(gtx.Ops)
			var labels []string
			nodes := r.AppendSemantics(nil)
			for i := range nodes {
				labels = append(labels, nodes[i].Desc.Label)
			}
			for _, want := range []string{"Work", "Family", "7"} {
				if !slices.Contains(labels, want) {
					t.Errorf("%q is not among what is drawn: %q", want, labels)
				}
			}
		})
	}
}

// The mouse over a space's icon shows its name, and takes it away on leaving; a screen
// reader's label is there either way.
func TestTheMouseOverASpacesIconShowsItsName(t *testing.T) {
	u, _, _ := phoneUI(t)
	u.pal, u.scale = themeOf(config.Config{}, config.Device{}), &scaleStore{now: windowScale{SpaceIcons: true}}
	u.rail.rows = []domain.RailRow{{Key: "tag:Work", Label: "Work"}}
	u.rail.holds = []map[domain.RoomID]bool{{}}
	u.rail.btns = make([]widget.Clickable, 1)
	u.rail.list.Axis = layout.Vertical
	r := new(input.Router)
	said := func() (n int) {
		for range 2 { // the event, then the frame drawn by it
			gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
				Constraints: layout.Exact(image.Pt(railIconsWidth, 800)), Source: r.Source()}
			u.layoutRail(gtx)
			r.Frame(gtx.Ops)
		}
		nodes := r.AppendSemantics(nil)
		for i := range nodes {
			if nodes[i].Desc.Label == "Work" {
				n++
			}
		}
		return n
	}
	away := said()
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(20, 15)})
	over := said()
	r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(20, 700)})
	if left := said(); away != 1 || over != 2 || left != 1 {
		t.Errorf("its name is there %d times, %d with the mouse over it, %d once it left; want 1, 2, 1", away, over, left)
	}
}

// As icons, a space's unread is on its icon's top right corner, not below: the row is as
// tall without it.
func TestASpacesUnreadIsOnItsIconsCorner(t *testing.T) {
	u, _, _ := phoneUI(t)
	u.local = true
	u.rail.rows = []domain.RailRow{{Key: "tag:Work", Label: "Work"}}
	u.rail.holds = []map[domain.RoomID]bool{{"!a": true}}
	u.rail.btns = make([]widget.Clickable, 1)
	draw := func(unread int) (D, image.Rectangle) {
		u.unread = map[domain.RoomID]domain.Unread{"!a": {Messages: unread, Counted: true}}
		var r input.Router
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(railIconsWidth, 800)}, Source: r.Source()}
		dims := u.layoutRailIcon(gtx, 0)
		r.Frame(gtx.Ops)
		nodes := r.AppendSemantics(nil)
		for i := range nodes {
			if nodes[i].Desc.Label == "7" {
				return dims, nodes[i].Desc.Bounds
			}
		}
		return dims, image.Rectangle{}
	}
	without, _ := draw(0)
	with, at := draw(7)
	if with.Size != without.Size {
		t.Errorf("the row is %v with a count, %v without", with.Size, without.Size)
	}
	if at.Min.X < railIconsWidth/2 || at.Min.Y > with.Size.Y/4 { // a label says no more than where it starts
		t.Errorf("the count is at %v of %v, want its top right", at, with.Size)
	}
}
