//go:build gio

package main

import (
	"context"
	"slices"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// A phone has no keys and no right button: a finger resting holdTime on a message or a
// room's row opens a sheet of what the keys do there, each row the [keys] action it runs.
const holdTime = 500 * time.Millisecond

// sheet is the actions offered on one message (msg) or one room (room).
type sheet struct {
	title      string
	actions    []sheetAction
	btns       []widget.Clickable
	shut, card widget.Clickable
	msg        domain.EventID
	room       domain.RoomID
	place      string // a rail row's Key, for a place's sheet
}

// sheetAction is one of a sheet's rows: what it says and the [keys] action it runs.
type sheetAction struct{ label, path string }

// press is a message's touch area, and when a finger came down on it: zero while none
// rests there.
type press struct{ at time.Time }

// rested is whether the finger on p has rested holdTime, once per press; until then the
// window is asked to draw again when it will have.
func rested(gtx C, p *press) bool {
	if p.at.IsZero() {
		return false
	}
	if gtx.Now.Sub(p.at) < holdTime {
		gtx.Execute(op.InvalidateCmd{At: p.at.Add(holdTime)})
		return false
	}
	p.at = time.Time{}
	return true
}

// held is whether the press under way on btn has rested holdTime, once per press.
func (u *ui) held(gtx C, btn *widget.Clickable) bool {
	h := btn.History()
	if len(h) == 0 {
		return false
	}
	last := h[len(h)-1]
	if !last.End.IsZero() || last.Start.Equal(u.phone.heldPress) {
		return false
	}
	p := press{at: last.Start}
	if !rested(gtx, &p) {
		return false
	}
	u.phone.heldPress = last.Start
	return true
}

// tapped is btn's click, unless it ends a press held to open a sheet.
func (u *ui) tapped(gtx C, btn *widget.Clickable) bool {
	if !btn.Clicked(gtx) {
		return false
	}
	h := btn.History()
	return len(h) == 0 || !h[len(h)-1].Start.Equal(u.phone.heldPress)
}

// messageSheet offers what applies to m.
func (u *ui) messageSheet(m domain.Message) {
	var a []sheetAction
	add := func(ok bool, label, path string) {
		if ok {
			a = append(a, sheetAction{label, path})
		}
	}
	live := !m.Redacted
	links := live && len(messageLinks(m)) > 0
	thread := m.ThreadRoot != "" || len(u.timeline.threads[m.ID]) > 0
	own := live && u.selves[m.Sender]
	shown := u.timeline.images[m.ID]
	add(live, "Reply", "timeline.reply")
	add(live, "React", "timeline.react")
	add(live && text(m) != "", "Copy text", "timeline.copy_text")
	add(links, "Open link", "timeline.open_url")
	add(links, "Copy link", "timeline.copy_url")
	add(live && m.Poll != nil, "Vote", "timeline.vote")
	add(m.Media.IsImage() && shown != nil && shown.ok, "View", "timeline.view_media")
	add(m.Media.IsAudio() || (m.Media != nil && m.Media.Type == domain.MediaVideo), "Play", "timeline.play")
	add(m.Media != nil, "Download", "timeline.download")
	add(thread, "Open thread", "timeline.open_thread")
	add(live && !thread, "Start a thread", "timeline.start_thread")
	add(m.Edited, "Edit history", "timeline.history")
	add(own && m.Media == nil, "Edit", "timeline.edit")
	add(own, "Delete", "timeline.redact")
	u.openSheet(&sheet{title: sender(m), actions: a, msg: m.ID})
}

// roomSheet offers what applies to room; none to an invite.
func (u *ui) roomSheet(room domain.Room) {
	if room.IsInvite() {
		return
	}
	a := []sheetAction{{"Select", "rooms.select"}, {"Mark read", "rooms.mark_read"}, {"Mark unread", "rooms.mark_unread"}}
	if u.unread[room.ID].Marked {
		a[2].label = "Clear the unread mark"
	}
	a = append(a, sheetAction{"Name this room", "rooms.name"}, sheetAction{"Names here", "rooms.names"}, sheetAction{"File into a space or tag", "rooms.spaces"})
	if room.IsDirect {
		a = append(a, sheetAction{"Their card", "rooms.person"})
	}
	u.openSheet(&sheet{title: u.roomName(room), actions: a, room: room.ID})
}

// placeSheet offers what applies to rail row i: selecting places from it, marking it
// read, and how names show there.
func (u *ui) placeSheet(i int) {
	if i < 0 || i >= len(u.rail.rows) {
		return
	}
	row := u.rail.rows[i]
	a := []sheetAction{{"Select", "rail.select"}, {"Mark read", "rail.mark_read"}}
	if row.Key != domain.RailFallbackKey {
		a = append(a, sheetAction{"Names here", "rail.edit"})
	}
	u.openSheet(&sheet{title: row.Label, place: row.Key, actions: a})
}

func (u *ui) openSheet(s *sheet) {
	if len(s.actions) > 0 {
		s.btns = make([]widget.Clickable, len(s.actions))
		u.phone.sheet = s
	}
}

// sheetClicks runs the action tapped on the sheet, on its message or room, as its key
// would on the cursor there; a tap beside the sheet puts it away.
func (u *ui) sheetClicks(ctx context.Context, gtx C) {
	s := u.phone.sheet
	if s == nil {
		return
	}
	if s.shut.Clicked(gtx) {
		u.phone.sheet = nil
		return
	}
	for i := range s.btns {
		if !s.btns[i].Clicked(gtx) {
			continue
		}
		u.phone.sheet = nil
		path := s.actions[i].path
		if s.place != "" {
			u.placeAction(ctx, s.place, path)
			return
		}
		if path == "rooms.select" {
			u.selectRoom(s.room)
			return
		}
		if path == "rooms.names" {
			u.nameRoomPeople(ctx, s.room)
			return
		}
		if s.room != "" {
			u.roomAt, u.pane = s.room, paneRooms
			u.listKey(ctx, path)
			return
		}
		t := &u.timeline
		if !slices.ContainsFunc(t.shown, func(k int) bool { return t.msgs[k].ID == s.msg }) {
			u.say("That message is no longer shown") // else the selection falls to the newest
			return
		}
		if t.sel = s.msg; !u.onMessageIn(ctx, gtx, u.cursorOf(false), path) {
			u.say("Nothing to do on this message")
		}
		return
	}
}

// placeAction runs a place sheet's action on the rail row keyed key.
func (u *ui) placeAction(ctx context.Context, key, path string) {
	i := slices.IndexFunc(u.rail.rows, func(r domain.RailRow) bool { return r.Key == key })
	if i < 0 {
		u.say("That place is no longer shown")
		return
	}
	switch path {
	case "rail.select":
		u.selectPlace(i)
	case "rail.mark_read":
		u.rail.toRow(i)
		u.pane = paneRail
		u.markRailRead(ctx)
	case "rail.edit":
		u.namePlace(ctx, i)
	}
}

// layoutSheet is the sheet, a card over the window, under its message's sender or its
// room's name.
func (u *ui) layoutSheet(gtx C) {
	s := u.phone.sheet
	u.layoutCard(gtx, &s.shut, &s.card, func(gtx C) D {
		rows := []layout.FlexChild{layout.Rigid(func(gtx C) D {
			l := material.Body2(u.th, s.title)
			l.Color, l.MaxLines = u.pal.muted, 1
			return layout.Inset{Left: unit.Dp(6), Bottom: unit.Dp(4)}.Layout(gtx, l.Layout)
		})}
		for i := range s.actions {
			rows = append(rows, u.menuRow(&s.btns[i], s.actions[i].label))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
	})
}
