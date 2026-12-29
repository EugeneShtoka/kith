//go:build gio

package main

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// Go to ([keys] jump_to, the toolbar's icon, the phone's magnifier), as the desktop's
// switcher (Find.tsx): a card over the window whose field finds, in the scope at its end,
// rooms by name, member or ID, those with unread first, then places, then people. The
// arrows move through them while the field keeps the focus, Enter or a click goes to one:
// a person to your conversation with them, else to their card.

// goToView is the card while it is up.
type goToView struct {
	query  widget.Editor
	scope  searchScope
	back   pane // where the keys were, given back on Esc
	asked  int  // counts the lists of people asked: an answer for an earlier one is dropped
	people []*v1.PersonListed
	pick   *v1.PersonListed // whose conversation is being looked for
	note   string
	at     int
	btns   map[string]*widget.Clickable // by goToRow.key: the rows move as rooms are read
	list   widget.List

	scopeBtn, close, card widget.Clickable
}

// goToRow is one place to go: a person, else a room, else a rail row.
type goToRow struct {
	key, label, detail string
	person             *v1.PersonListed
	room               domain.RoomID
	place              int
}

// goTo opens the card, closing Settings and People under it.
func (u *ui) goTo() {
	u.settings, u.people, u.person = nil, nil, nil
	s := &goToView{back: u.pane, btns: map[string]*widget.Clickable{}, list: widget.List{List: layout.List{Axis: layout.Vertical}}}
	singleLine(&s.query, "")
	u.going = s
}

// goToRows is what s lists for the text typed: nothing typed lists all of the scope,
// but everywhere no people.
func (u *ui) goToRows(s *goToView) []goToRow {
	typed := s.query.Text()
	var unread, rows []goToRow
	for i := range u.rooms {
		room := &u.rooms[i]
		if s.scope == scopeRoom || s.scope == scopeRow && !u.inRow(room.ID) ||
			!holdsAll(typed, u.roomName(*room), room.DisplayName(), strings.Join(room.Members, " "), string(room.ID)) {
			continue
		}
		row := goToRow{key: "room " + string(room.ID), label: u.roomName(*room), room: room.ID}
		if room.IsDirect {
			row.detail = "DM"
		}
		if c, _ := u.unread[room.ID].Count(u.local); c > 0 {
			row.detail = strings.TrimSuffix(strconv.Itoa(c)+" unread · "+row.detail, " · ")
			unread = append(unread, row)
		} else {
			rows = append(rows, row)
		}
	}
	rows = append(unread, rows...)
	for i := range u.rail.rows {
		if r := &u.rail.rows[i]; s.scope == scopeAll && holdsAll(typed, r.Label, r.Key) {
			rows = append(rows, goToRow{key: "place " + strconv.Itoa(i), label: r.Label, detail: "place", place: i})
		}
	}
	for _, p := range s.people {
		// Everywhere, kithd matched them, by aliases and fields this window is not told.
		if s.scope != scopeAll && !holdsAll(typed, p.GetName(), p.GetPerson()) {
			continue
		}
		var detail strings.Builder
		for _, m := range p.GetMatched() {
			detail.WriteString(m.GetKey() + ": " + strings.Join(m.GetValues(), ", ") + " · ")
		}
		rows = append(rows, goToRow{
			key: "person " + p.GetCard() + "\x00" + p.GetPerson(), label: cmp.Or(p.GetCard(), p.GetName()),
			detail: detail.String() + "person", person: p,
		})
	}
	return rows
}

// findGoTo asks kithd for the people s lists: everywhere those the text finds, else all
// of the scope's, which goToRows narrows; only the last asked is listed.
// shortcut: a place's people are those who wrote in its rooms, not silent members; a
// kithd call for the members of many rooms would list these too.
func (u *ui) findGoTo(ctx context.Context, s *goToView) {
	s.asked++
	s.people, s.note = nil, ""
	mine, scope, query, room := s.asked, s.scope, s.query.Text(), u.current
	if scope == scopeAll && strings.TrimSpace(query) == "" {
		return
	}
	rooms := u.roomsIn(scope)
	go func() {
		var people []*v1.PersonListed
		var members []domain.Member
		var err error
		switch scope {
		case scopeRow:
			members, err = u.backend.SearchSenders(ctx, rooms, 0)
		case scopeRoom:
			members, err = u.backend.Members(ctx, room, 0)
		default: // scopeAll
			var r *v1.PeopleResponse
			r, err = u.backend.People(ctx, query)
			people = r.GetPeople()
		}
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		if u.going != s || s.asked != mine {
			return // closed, or asked again since
		}
		if err != nil {
			s.note = "Could not read the people: " + err.Error()
			return
		}
		for _, m := range members {
			if !u.selves[m.UserID] && !domain.IsBridgeBot(m.UserID) {
				people = append(people, &v1.PersonListed{Person: m.UserID, Name: cmp.Or(m.ShownAs, m.KnownAs, m.Name())})
			}
		}
		s.people = people
	}()
}

// takeGoTo goes to row and closes the card; for a person, once kithd says which room is
// your conversation with them.
func (u *ui) takeGoTo(ctx context.Context, s *goToView, row goToRow) {
	switch {
	case row.person != nil:
		u.goToPerson(ctx, s, row.person)
	case row.room != "":
		u.going = nil
		u.openLocked(ctx, row.room)
	default:
		u.going, u.searching = nil, nil // a search's hits would cover the place's rooms
		u.rail.toRow(row.place)
		u.roomList.Position = layout.Position{}
		reveal(&u.rail.list.List, row.place, len(u.rail.rows))
		u.toPane(paneRooms)
	}
}

// goToPerson opens your conversation with p, else their card, unless s was closed or
// another person picked before kithd answers.
func (u *ui) goToPerson(ctx context.Context, s *goToView, p *v1.PersonListed) {
	s.pick, s.note = p, ""
	who := &v1.PersonCardRequest{Card: p.GetCard()}
	if p.GetCard() == "" {
		who.Person = p.GetPerson()
	}
	go func() {
		r, err := u.backend.PersonCard(ctx, who)
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		if u.going != s || s.pick != p {
			return
		}
		if err != nil {
			s.note = "Could not find your conversation: " + err.Error()
			return
		}
		u.going = nil
		room := domain.RoomID(r.GetConversation())
		if slices.ContainsFunc(u.rooms, func(r domain.Room) bool { return r.ID == room }) {
			u.openLocked(ctx, room)
			return
		}
		u.openListed(ctx, p)
	}()
}

// layoutGoTo draws the card over the window, and takes its field's keys.
func (u *ui) layoutGoTo(ctx context.Context, gtx C) {
	s := u.going
	esc, step := fieldKeys(gtx, &s.query, true)
	submit, changed := submitted(gtx, &s.query)
	if esc || s.close.Clicked(gtx) {
		u.going = nil
		u.toPane(s.back)
		return
	}
	rescoped := u.switchScope(gtx, &s.query, &s.scopeBtn, &s.scope)
	if changed || rescoped {
		s.at, s.pick, s.list.Position = 0, nil, layout.Position{}
	}
	if rescoped || changed && s.scope == scopeAll {
		u.findGoTo(ctx, s)
	}
	rows := u.goToRows(s)
	s.at = max(0, min(len(rows)-1, s.at+step))
	if step != 0 {
		reveal(&s.list.List, s.at, len(rows))
	}
	for i := range rows {
		btn := s.btns[rows[i].key]
		if btn == nil {
			btn = new(widget.Clickable)
			s.btns[rows[i].key] = btn
		}
		if btn.Clicked(gtx) {
			s.at, submit = i, true
		}
	}
	if submit && s.at < len(rows) {
		u.takeGoTo(ctx, s, rows[s.at])
		if u.going != s {
			return
		}
	}
	focusField(gtx, &s.query) // whatever was clicked: the arrows are the field's
	u.layoutCard(gtx, &s.close, &s.card, func(gtx C) D {
		lines := []layout.FlexChild{
			layout.Rigid(func(gtx C) D {
				return u.scopedField(gtx, &s.query, "Go to a room, a person or a place", &s.scopeBtn, s.scope)
			}),
			layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
			layout.Rigid(func(gtx C) D {
				gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, gtx.Dp(peopleRows))
				return material.List(u.th, &s.list).Layout(gtx, len(rows), func(gtx C, i int) D {
					return u.cardRow(gtx, s.btns[rows[i].key], i == s.at, func(gtx C) D { return u.layoutGoToRow(gtx, rows[i]) })
				})
			}),
		}
		switch {
		case s.note != "":
			lines = append(lines, u.muted(s.note))
		case len(rows) == 0:
			lines = append(lines, u.muted("Nothing found"))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, lines...)
	})
}

// layoutGoToRow is a row's name, and at its end what it is.
func (u *ui) layoutGoToRow(gtx C, row goToRow) D {
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx C) D {
			l := material.Body1(u.th, row.label)
			l.MaxLines = 1
			return l.Layout(gtx)
		}),
		layout.Rigid(func(gtx C) D {
			l := material.Caption(u.th, row.detail)
			l.Color, l.MaxLines = u.pal.muted, 1
			return l.Layout(gtx)
		}),
	)
}
