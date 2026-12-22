package db

import (
	"context"
	"testing"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// A room's member count is its network's last: a listing writes it, a room learned
// from one message (no count) leaves it as it was, a later listing replaces it, and a
// room the network no longer lists takes it along; a room never counted reads 0.
func TestARoomsMemberCountIsItsNetworksLast(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := openTemp(t)
	owner := domain.AccountRooms(domain.ProtocolTelegram, "42")
	big := domain.Room{ID: "telegram:42/-7", Name: "Bazaar", MemberCount: 52000}
	small := domain.Room{ID: "telegram:42/-8", Name: "Book club"}
	counts := func(when string, want map[domain.RoomID]int) {
		t.Helper()
		rooms, err := c.Rooms(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := map[domain.RoomID]int{}
		for _, r := range rooms {
			got[r.ID] = r.MemberCount
		}
		for id, n := range want {
			if got[id] != n {
				t.Errorf("%s: %s counts %d, want %d", when, id, got[id], n)
			}
		}
	}
	if err := c.SaveRooms(ctx, owner, []domain.Room{big, small}); err != nil {
		t.Fatal(err)
	}
	counts("listed", map[domain.RoomID]int{big.ID: 52000, small.ID: 0})

	if err := c.AddRooms(ctx, owner, []domain.Room{{ID: big.ID, Name: "Bazaar"}}); err != nil {
		t.Fatal(err)
	}
	counts("learned from a message", map[domain.RoomID]int{big.ID: 52000})

	big.MemberCount = 51000
	if err := c.SaveRooms(ctx, owner, []domain.Room{big, small}); err != nil {
		t.Fatal(err)
	}
	counts("listed again", map[domain.RoomID]int{big.ID: 51000})

	if err := c.SaveRooms(ctx, owner, []domain.Room{small}); err != nil {
		t.Fatal(err)
	}
	if err := c.AddRooms(ctx, owner, []domain.Room{{ID: big.ID, Name: "Bazaar"}}); err != nil {
		t.Fatal(err)
	}
	counts("left, then back with no count", map[domain.RoomID]int{big.ID: 0})
}
