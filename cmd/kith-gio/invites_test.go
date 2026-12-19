//go:build gio

package main

import (
	"testing"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// The list is the newest said: a read answers the whole list as it was when asked, so
// a stream frame taken meanwhile is newer and the read's answer is dropped; a read with
// no frame since is taken.
func TestInvitationsKeepTheNewestList(t *testing.T) {
	t.Parallel()
	a := []domain.Room{{ID: "!a:x"}}
	ab := []domain.Room{{ID: "!a:x"}, {ID: "!b:x"}}
	var iv invitations

	begun := iv.begin()
	iv.read(begun, a)
	if len(iv.rooms) != 1 {
		t.Fatalf("a read with no frame since: %v", iv.rooms)
	}
	begun = iv.begin()
	iv.frame(ab)      // the stream says b arrived
	iv.read(begun, a) // then the read asked before it answers
	if len(iv.rooms) != 2 {
		t.Errorf("a read older than a frame replaced it: %v", iv.rooms)
	}
	iv.frame(nil) // accepted elsewhere: none left
	if len(iv.rooms) != 0 {
		t.Errorf("an empty frame kept %v", iv.rooms)
	}
}

// The invitation says who sent it by the name the room shows them, else kithd's name for
// them, else their ID.
func TestInviterByShownName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		room domain.Room
		want string
	}{
		{domain.Room{InvitedBy: "@ann:x", InvitedByKnownAs: "Ann Lee", InvitedByShownAs: "Ann"}, "Ann"},
		{domain.Room{InvitedBy: "@ann:x", InvitedByKnownAs: "Ann Lee"}, "Ann Lee"},
		{domain.Room{InvitedBy: "@ann:x"}, "@ann:x"},
		{domain.Room{}, ""},
	} {
		if got := inviter(tc.room); got != tc.want {
			t.Errorf("inviter(%+v) = %q, want %q", tc.room, got, tc.want)
		}
	}
}
