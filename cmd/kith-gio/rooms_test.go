//go:build gio

package main

import (
	"testing"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// Reads of the rooms overlap when changes come in a burst. The list is the newest
// read's: one begun earlier that answers last is dropped, so a room joined meanwhile
// does not vanish again; reads that do not overlap each take their list.
func TestTheNewestRoomReadLists(t *testing.T) {
	t.Parallel()
	a := domain.Room{ID: "matrix:4f1c9e2a7b3d5c60/!a:example.org"}
	b := domain.Room{ID: "matrix:4f1c9e2a7b3d5c60/!b:example.org"}
	u := &ui{}

	u.takeRooms(u.beginRoomRead(), []domain.Room{a})
	u.takeRooms(u.beginRoomRead(), []domain.Room{a, b})
	if len(u.rooms) != 2 || len(u.roomBtns) != 2 {
		t.Fatalf("reads in turn: %d rooms, %d buttons, want 2", len(u.rooms), len(u.roomBtns))
	}

	older := u.beginRoomRead() // asked before b left
	newer := u.beginRoomRead()
	u.takeRooms(newer, []domain.Room{a})
	u.takeRooms(older, []domain.Room{a, b}) // answers last
	if len(u.rooms) != 1 {
		t.Errorf("an older read replaced the newer list: %d rooms, want 1", len(u.rooms))
	}
}
