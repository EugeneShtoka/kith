//go:build gio

package main

import (
	"slices"
	"testing"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// Typing in Go to finds rooms by each word in their name, members or ID, those with
// unread first, then the places it names; in This place, that place's rooms alone.
func TestGoToFindsRoomsByEveryWordAndPlaces(t *testing.T) {
	u := &ui{
		local: true,
		rooms: []domain.Room{
			{ID: "!a:x", Name: "Climbing", Members: []string{"Ann Lee"}},
			{ID: "!b:x", Name: "Ann Lee", Members: []string{"Ann Lee"}},
			{ID: "!c:x", Name: "Lee family", Members: []string{"Bo Lee"}},
		},
		unread: map[domain.RoomID]domain.Unread{"!c:x": {Messages: 2, Counted: true}},
		rail: rail{
			rows:  []domain.RailRow{{Key: "tag:family", Label: "Family"}, {Key: "Work", Label: "Work"}},
			holds: []map[domain.RoomID]bool{{"!c:x": true}, {"!a:x": true}},
			sel:   1,
		},
	}
	for _, tc := range []struct {
		scope searchScope
		typed string
		want  []string
	}{
		{scopeAll, "lee", []string{"Lee family", "Climbing", "Ann Lee"}},                  // members match; the unread room first
		{scopeAll, "ann climb", []string{"Climbing"}},                                     // every word, in any field
		{scopeAll, "!b", []string{"Ann Lee"}},                                             // the ID
		{scopeAll, "FAMILY", []string{"Lee family", "Family"}},                            // a place by its label, after the room
		{scopeAll, "work", []string{"Work"}},                                              // only a place
		{scopeAll, "  ", []string{"Lee family", "Climbing", "Ann Lee", "Family", "Work"}}, // nothing typed: all
		{scopeRow, "lee", []string{"Climbing"}},
		{scopeRoom, "lee", nil}, // its people alone
	} {
		s := &goToView{scope: tc.scope}
		s.query.SetText(tc.typed)
		var got []string
		for _, row := range u.goToRows(s) {
			got = append(got, row.label)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%q in %s: %q, want %q", tc.typed, scopeNames[tc.scope], got, tc.want)
		}
	}
}

// A sticky row keeps the open room listed after it leaves the row, until another room
// is opened: Unread keeps the room read on opening. A row that is not sticky does not.
func TestAStickyRowKeepsTheOpenRoomListed(t *testing.T) {
	const a, b, c = domain.RoomID("matrix:!a:x"), domain.RoomID("matrix:!b:x"), domain.RoomID("matrix:!c:x")
	for _, tc := range []struct {
		name    string
		sticky  bool
		current domain.RoomID
		want    []int
	}{
		{"sticky, the open room read", true, a, []int{0, 2}},
		{"sticky, another room opened", true, b, []int{1, 2}},
		{"sticky, the open room still unread", true, c, []int{2}},
		{"sticky, no room open", true, "", []int{2}},
		{"not sticky", false, a, []int{2}},
	} {
		u := &ui{
			rooms:   []domain.Room{{ID: a}, {ID: b}, {ID: c}},
			current: tc.current,
			rail: rail{
				rows:  []domain.RailRow{{Key: "tag:Unread", Label: "Unread", Sticky: tc.sticky}},
				holds: []map[domain.RoomID]bool{{c: true}},
			},
		}
		if got := u.filtered(); !slices.Equal(got, tc.want) {
			t.Errorf("%s: rooms %v, want %v", tc.name, got, tc.want)
		}
	}
}
