//go:build gio

package main

import (
	"context"
	"fmt"
	"image"
	"log"

	"gioui.org/font"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// rail is kithd's rail for the window's profile: its rows, already ordered and
// filtered by kithd (domain.ShownRows), and the row the room list shows.
type rail struct {
	rows     []domain.RailRow
	holds    []map[domain.RoomID]bool            // each row's rooms
	silenced map[domain.RoomID]bool              // a silent tag holds it: no unread counted
	served   map[domain.RoomID]domain.ServedRoom // each room as kithd served it: its home
	sel      int
	left     bool // the row moved since the open room was opened: a sticky row no longer keeps it
	btns     []widget.Clickable
	list     widget.List
}

// loadRail reads the rail, keeping the row the window is on when it is still there.
func (u *ui) loadRail(ctx context.Context) {
	served, err := u.backend.Rail(ctx)
	if err != nil {
		log.Printf("rail: %v", err)
		return
	}
	holds := make([]map[domain.RoomID]bool, len(served.Rows))
	for i := range served.Rows {
		holds[i] = make(map[domain.RoomID]bool, len(served.Rows[i].Rooms))
		for _, id := range served.Rows[i].Rooms {
			holds[i][id] = true
		}
	}
	silenced := map[domain.RoomID]bool{}
	rooms := make(map[domain.RoomID]domain.ServedRoom, len(served.Rooms))
	for i := range served.Rooms {
		room := &served.Rooms[i]
		rooms[domain.RoomID(room.Facts.ID)] = *room
		if room.Silenced {
			silenced[domain.RoomID(room.Facts.ID)] = true
		}
	}
	u.mu.Lock()
	sel := 0
	if old := u.rail.sel; old < len(u.rail.rows) {
		was, found := u.rail.rows[old], false
		for i := range served.Rows {
			if row := &served.Rows[i]; row.Key == was.Key && row.Space == was.Space {
				sel, found = i, true
			}
		}
		u.rail.left = u.rail.left || !found
	}
	u.rail.rows, u.rail.holds, u.rail.silenced, u.rail.served, u.rail.sel = served.Rows, holds, silenced, rooms, sel
	u.rail.btns = make([]widget.Clickable, len(served.Rows))
	u.rail.list.Axis = layout.Vertical
	u.mu.Unlock()
	u.shadeChanged()
	u.w.Invalidate()
}

// inRow is whether the room list shows room: every room before the rail loads.
func (u *ui) inRow(room domain.RoomID) bool {
	if len(u.rail.rows) == 0 {
		return true
	}
	return u.rail.holds[u.rail.sel][room]
}

// stickyRow is whether the selected row keeps the open room listed until another is
// opened or the row is left, as a sticky tag asks: Unread, so a room read on opening
// stays in the list.
func (u *ui) stickyRow() bool {
	return len(u.rail.rows) > 0 && u.rail.rows[u.rail.sel].Sticky && !u.rail.left
}

// toRow moves the rail to its i-th row.
func (r *rail) toRow(i int) {
	r.left = r.left || i != r.sel
	r.sel = i
}

// rowUnread sums the unread of a row's rooms, silenced ones left out, as the desktop
// does (rail.ts rowUnread).
func (u *ui) rowUnread(i int) (count, mentions int) {
	for id := range u.rail.holds[i] {
		if u.rail.silenced[id] {
			continue
		}
		c, m := u.unread[id].Count(u.local)
		count, mentions = count+c, mentions+m
	}
	return count, mentions
}

// railCheck is rail row i's checkbox while places are selected.
func (u *ui) railCheck(gtx C, i int) D {
	if u.bulk == nil || !u.bulk.places {
		return D{}
	}
	return layout.Inset{Right: unit.Dp(6)}.Layout(gtx, func(gtx C) D { return u.layoutCheck(gtx, u.placePicked(i)) })
}

// railTap takes a tap on rail row i: shown, or picked while places are selected; a press
// held on it opens its sheet on a phone, and starts selecting places on the desktop.
func (u *ui) railTap(gtx C, i int) {
	r := &u.rail
	if u.tapped(gtx, &r.btns[i]) && !u.pickPlace(i) {
		r.toRow(i)
		u.roomList.Position = layout.Position{}
		if !u.narrow && u.scale.get().RoomsHidden {
			u.toPane(paneRooms) // which shows the list, to pick from
		}
	}
	if (u.bulk == nil || !u.bulk.places) && u.held(gtx, &r.btns[i]) {
		if u.narrow {
			u.placeSheet(i)
		} else {
			u.selectPlace(i)
		}
	}
}

func (u *ui) layoutRail(gtx C) D {
	r := &u.rail
	draw := u.layoutRailRow
	if u.scale.get().SpaceIcons {
		draw = u.layoutRailIcon
	}
	return material.List(u.th, &r.list).Layout(gtx, len(r.rows), func(gtx C, i int) D {
		row := r.rows[i]
		u.railTap(gtx, i)
		item := func(gtx C) D { return draw(gtx, i) }
		if !row.SepAfter {
			return item(gtx)
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(item),
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Top: unit.Dp(4), Bottom: unit.Dp(4), Left: unit.Dp(8), Right: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
					size := image.Pt(gtx.Constraints.Max.X, gtx.Dp(1))
					paint.FillShape(gtx.Ops, u.pal.border, clip.Rect{Max: size}.Op())
					return D{Size: size}
				})
			}),
		)
	})
}

// layoutRailRow is the rail's i-th row: its icon, its label, bold while unread, and its badge.
func (u *ui) layoutRailRow(gtx C, i int) D {
	r := &u.rail
	row := r.rows[i]
	count, mentions := u.rowUnread(i)
	return r.btns[i].Layout(gtx, func(gtx C) D {
		if i == r.sel {
			size := image.Pt(gtx.Constraints.Max.X, gtx.Dp(34))
			box := image.Rectangle{Min: image.Pt(gtx.Dp(4), 0), Max: size}
			paint.FillShape(gtx.Ops, u.pal.selection, clip.UniformRRect(box, gtx.Dp(6)).Op(gtx.Ops))
			if u.pane == paneRail {
				u.outline(gtx, box)
			}
		}
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return layout.Inset{Left: unit.Dp(10), Right: unit.Dp(8), Top: unit.Dp(7), Bottom: unit.Dp(7)}.Layout(gtx, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return u.railCheck(gtx, i) }),
				layout.Rigid(func(gtx C) D {
					if row.Icon == "" {
						return D{}
					}
					if domain.IsPictureIcon(row.Icon) {
						return layout.Inset{Right: unit.Dp(8)}.Layout(gtx, func(gtx C) D { return u.layoutIcon(gtx, &row, 18) })
					}
					return layout.Inset{Right: unit.Dp(8)}.Layout(gtx, material.Body2(u.th, row.Icon).Layout)
				}),
				layout.Flexed(1, func(gtx C) D {
					label := row.Label
					if row.CountInLabel {
						label = fmt.Sprintf("%s %d", label, len(r.holds[i]))
					}
					l := material.Body2(u.th, label)
					l.MaxLines = 1
					l.Font.Weight = font.Bold
					if count == 0 {
						l.Font.Weight = font.Normal
						l.Color = u.pal.muted
					}
					return l.Layout(gtx)
				}),
				layout.Rigid(func(gtx C) D {
					if count == 0 {
						return D{}
					}
					return u.badge(gtx, fmt.Sprint(count), mentions > 0)
				}),
			)
		})
	})
}

// layoutRailIcon is the rail's i-th row as its icon alone (its initials when it has
// none), its unread, or the count its label would hold, on its top right corner; the mouse over it shows
// its label.
func (u *ui) layoutRailIcon(gtx C, i int) D {
	r := &u.rail
	row := r.rows[i]
	count, mentions := u.rowUnread(i)
	if count == 0 && row.CountInLabel {
		count = len(r.holds[i])
	}
	return r.btns[i].Layout(gtx, func(gtx C) D {
		semantic.LabelOp(row.Label).Add(gtx.Ops)
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		m := op.Record(gtx.Ops)
		dims := layout.Inset{Top: unit.Dp(3), Bottom: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
			return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					gtx.Constraints.Min.X = 0
					return u.railCheck(gtx, i)
				}),
				layout.Rigid(func(gtx C) D {
					gtx.Constraints.Min.X = 0
					icon := layout.Inset{Top: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
						switch {
						case row.Icon == "":
							return u.layoutGlyph(gtx, row.Key, initials(row.Label), 24)
						case domain.IsPictureIcon(row.Icon):
							return u.layoutIcon(gtx, &row, 24)
						}
						l := material.H6(u.th, row.Icon)
						l.MaxLines = 1
						return l.Layout(gtx)
					})
					if count == 0 {
						return icon
					}
					small := gtx // so a long count leaves the icon in sight
					small.Metric.PxPerDp *= 0.8
					small.Metric.PxPerSp *= 0.8
					rec := op.Record(gtx.Ops)
					badge := u.badge(small, fmt.Sprint(count), mentions > 0)
					pill := rec.Stop()
					edge := (gtx.Constraints.Max.X + icon.Size.X) / 2 // the row's, from the icon's left
					at := op.Offset(image.Pt(min(icon.Size.X-gtx.Dp(8), edge-badge.Size.X), 0)).Push(gtx.Ops)
					pill.Add(gtx.Ops)
					at.Pop()
					return icon
				}),
			)
		})
		call := m.Stop()
		if i == r.sel {
			box := image.Rectangle{Min: image.Pt(gtx.Dp(4), 0), Max: dims.Size}
			paint.FillShape(gtx.Ops, u.pal.selection, clip.UniformRRect(box, gtx.Dp(6)).Op(gtx.Ops))
			if u.pane == paneRail {
				u.outline(gtx, box)
			}
		}
		call.Add(gtx.Ops)
		if r.btns[i].Hovered() {
			u.layoutTip(gtx, row.Label, dims.Size)
		}
		return dims
	})
}

// layoutTip draws text beside what is beside wide and tall, over everything else.
func (u *ui) layoutTip(gtx C, text string, beside image.Point) {
	gtx.Constraints = layout.Constraints{Max: image.Pt(gtx.Dp(300), gtx.Dp(100))}
	m := op.Record(gtx.Ops)
	l := material.Body2(u.th, text)
	l.MaxLines = 1
	dims := layout.Inset{Left: unit.Dp(8), Right: unit.Dp(8), Top: unit.Dp(4), Bottom: unit.Dp(4)}.Layout(gtx, l.Layout)
	call := m.Stop()
	m = op.Record(gtx.Ops)
	at := op.Offset(image.Pt(beside.X+gtx.Dp(6), (beside.Y-dims.Size.Y)/2)).Push(gtx.Ops)
	box := image.Rectangle{Max: dims.Size}
	paint.FillShape(gtx.Ops, u.pal.raised, clip.UniformRRect(box, gtx.Dp(6)).Op(gtx.Ops))
	u.outline(gtx, box)
	call.Add(gtx.Ops)
	at.Pop()
	op.Defer(gtx.Ops, m.Stop())
}

// readRules are the device's [[display.read_rule]]s as domain.ResolveRead takes them;
// only whether a receipt is announced matters here, not the list cursor's delay.
func readRules(d config.DeviceDisplay) []domain.ReadRule {
	rules := make([]domain.ReadRule, len(d.ReadRules))
	for i, r := range d.ReadRules {
		rules[i] = domain.ReadRule{Match: r.Match, Sender: r.Sender, Send: r.Send}
	}
	return rules
}
