//go:build gio

package main

import (
	"context"
	"log"
	"slices"

	"gioui.org/io/system"
	"gioui.org/widget"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// kithd hands a clicked matrix:, tg:, WhatsApp or Signal link (`kith --open`) to one
// window: the one with the link's chat open, else the one used last whose profile holds
// it, else the one used last (daemon/windows.go). daemon.Remote holds this window's link
// stream (FollowStream) under a client id it makes up at start and keeps for the run,
// opening it again whenever it ends; the window says on that id what it has open
// (Present) whenever that changes and when it gets the focus.

// present tells kithd the room open ("" none) and that the window is in use now. Called
// with mu held; only the latest room waits, sent in order by presenting.
func (u *ui) present(room domain.RoomID) {
	select {
	case <-u.presents:
	default:
	}
	u.presents <- room
}

// presenting sends each Present in turn until ctx ends.
func (u *ui) presenting(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case room := <-u.presents:
			if err := u.backend.Present(ctx, room); err != nil {
				log.Printf("present: %v", err)
			}
		}
	}
}

// followLink goes where a link kithd handed this window points: the chat it names among
// the profile's rooms, at its message when it names one, and brings the window forward.
// kithd's FollowStream answer names the same chats (domain.LinkedRooms over the
// profile's rooms), which daemon.Remote does not pass on. A link that comes before the
// rooms are read is followed once they are.
func (u *ui) followLink(ctx context.Context, uri string) {
	u.mu.Lock()
	if u.rooms == nil {
		u.link = uri
		u.mu.Unlock()
		return
	}
	chats := domain.LinkedRooms(uri, u.rooms)
	u.mu.Unlock()
	defer u.w.Perform(system.ActionRaise)
	switch len(chats) {
	case 0:
		u.say("That link names no chat in this profile")
	case 1:
		u.openLinked(ctx, uri, chats[0].ID)
	default:
		u.pickLinked(ctx, uri, chats)
	}
}

// pickLinked opens the chat a link names, there under several accounts, as the one
// domain.PickAccount picks (the network's default among them), else asks which (the
// TUI's followLinkTo). Accounts kithd does not name as in it leave the first chat.
func (u *ui) pickLinked(ctx context.Context, uri string, chats []domain.Room) {
	accounts, err := u.backend.Accounts(ctx)
	if err != nil {
		u.say("Could not tell which account to use: " + err.Error())
		return
	}
	var owners []domain.RoomOwner
	for i := range chats {
		owners = append(owners, domain.OwnerOf(chats[i].ID))
	}
	network := domain.NetworkOf(string(chats[0].ID))
	picked, ask := domain.PickAccount(accounts, network, owners)
	as := func(on domain.RoomOwner) int {
		return slices.IndexFunc(chats, func(r domain.Room) bool { return domain.OwnerOf(r.ID) == on })
	}
	if len(ask) == 0 {
		u.openLinked(ctx, uri, chats[max(as(picked.On), 0)].ID)
		return
	}
	names := make([]string, len(ask))
	for i, a := range ask {
		names[i] = a.Name
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	defer u.w.Invalidate()
	u.linking = &linkChoice{title: network.String() + ": which account?", links: names, btns: make([]widget.Clickable, len(names)), take: func(name string) {
		go u.openLinked(ctx, uri, chats[max(as(ask[slices.Index(names, name)].On), 0)].ID)
	}}
}

// openLinked opens room, at the message the link uri names in it, if any.
func (u *ui) openLinked(ctx context.Context, uri string, room domain.RoomID) {
	event := domain.LinkedMessage(uri, room)
	u.mu.Lock()
	open := u.current != room || event != ""
	u.mu.Unlock()
	if open {
		u.open(ctx, room)
	}
	u.mu.Lock()
	u.timeline.jump, u.roomAt = event, room
	u.mu.Unlock()
	u.w.Invalidate()
}
