//go:build gio

package main

import (
	"context"
	"log"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// invitations are the rooms you are invited to, listed above the rooms with Accept and
// Decline, as the desktop's Invites.
type invitations struct {
	rooms []domain.Room
	// frames counts the stream's lists taken: a read begun before one is older than it
	// and is dropped, as the desktop holds frames until its read answers.
	frames int
	btns   map[domain.RoomID]*inviteBtns
	busy   map[domain.RoomID]bool // answered, the answer not back yet
}

type inviteBtns struct{ accept, decline widget.Clickable }

// begin is the mark a read of the whole list starts at.
func (iv *invitations) begin() int { return iv.frames }

// read takes the list a read begun at begun answered, unless a frame came since.
func (iv *invitations) read(begun int, rooms []domain.Room) {
	if iv.frames == begun {
		iv.rooms = rooms
	}
}

// frame takes the stream's list: the newest there is.
func (iv *invitations) frame(rooms []domain.Room) {
	iv.frames++
	iv.rooms = rooms
}

// inviter is who sent the invitation, by the name the room shows them, "" when unknown.
func inviter(r domain.Room) string {
	switch {
	case r.InvitedByShownAs != "":
		return r.InvitedByShownAs
	case r.InvitedByKnownAs != "":
		return r.InvitedByKnownAs
	default:
		return r.InvitedBy
	}
}

// readInvites reads the whole list, at start and on each return of kithd.
func (u *ui) readInvites(ctx context.Context) {
	u.mu.Lock()
	begun := u.invites.begin()
	u.mu.Unlock()
	rooms, err := u.backend.CachedInvites(ctx)
	if err != nil {
		log.Printf("invites: %v", err)
		return
	}
	u.mu.Lock()
	u.invites.read(begun, rooms)
	u.mu.Unlock()
	u.w.Invalidate()
}

// takeInvites takes a list from the stream.
func (u *ui) takeInvites(rooms []domain.Room) {
	u.mu.Lock()
	u.invites.frame(rooms)
	u.mu.Unlock()
	u.w.Invalidate()
}

// answerInvite joins room (accept) or leaves it, as the TUI and the desktop do. The
// stream then drops the invitation; a joined room is listed once the rooms are read.
func (u *ui) answerInvite(ctx context.Context, room domain.Room, accept bool) {
	if u.invites.busy == nil {
		u.invites.busy = map[domain.RoomID]bool{}
	}
	u.invites.busy[room.ID] = true
	go func() {
		var err error
		if accept {
			_, err = u.backend.JoinRoom(ctx, string(room.ID), nil)
		} else {
			err = u.backend.LeaveRoom(ctx, room.ID)
		}
		u.mu.Lock()
		delete(u.invites.busy, room.ID)
		u.mu.Unlock()
		switch {
		case err != nil && accept:
			u.say("Not joined " + room.DisplayName() + ": " + err.Error())
		case err != nil:
			u.say("Not declined " + room.DisplayName() + ": " + err.Error())
		case accept:
			u.rereadRooms(ctx)
		}
		u.readInvites(ctx)
	}()
}

// inviteRows is how many rows of the room list the invitations take: a heading and one
// each, none while the Go to field filters.
func (u *ui) inviteRows() int {
	if len(u.invites.rooms) == 0 || u.filter.Text() != "" {
		return 0
	}
	return 1 + len(u.invites.rooms)
}

// layoutInviteRow is row i of the invitations: the heading, then each room with who
// invited you and its buttons.
func (u *ui) layoutInviteRow(ctx context.Context, gtx C, i int) D {
	inset := layout.Inset{Left: unit.Dp(10), Right: unit.Dp(8), Top: unit.Dp(4), Bottom: unit.Dp(4)}
	if i == 0 {
		l := material.Caption(u.th, "Invitations")
		l.Color, l.Font.Weight = u.pal.muted, font.Bold
		return inset.Layout(gtx, l.Layout)
	}
	room := u.invites.rooms[i-1]
	if u.invites.btns == nil {
		u.invites.btns = map[domain.RoomID]*inviteBtns{}
	}
	btns := u.invites.btns[room.ID]
	if btns == nil {
		btns = new(inviteBtns)
		u.invites.btns[room.ID] = btns
	}
	busy := u.invites.busy[room.ID]
	if !busy && btns.accept.Clicked(gtx) {
		u.answerInvite(ctx, room, true)
	} else if !busy && btns.decline.Clicked(gtx) {
		u.answerInvite(ctx, room, false)
	}
	return inset.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				l := material.Body1(u.th, u.roomName(room))
				l.MaxLines = 1
				return l.Layout(gtx)
			}),
			layout.Rigid(func(gtx C) D {
				from := inviter(room)
				if from == "" {
					return D{}
				}
				l := material.Caption(u.th, "from "+from)
				l.Color, l.MaxLines = u.pal.muted, 1
				return l.Layout(gtx)
			}),
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Top: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
					return layout.Flex{}.Layout(gtx,
						layout.Rigid(func(gtx C) D { return u.button(gtx, &btns.accept, "Accept", !busy, false) }),
						layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
						layout.Rigid(func(gtx C) D { return u.button(gtx, &btns.decline, "Decline", !busy, false) }),
					)
				})
			}),
		)
	})
}
