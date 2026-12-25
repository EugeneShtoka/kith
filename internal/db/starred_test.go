package db

import (
	"slices"
	"testing"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// Clients hear a room's starred set changed exactly when it did: from every set to
// every set (in any order), a write of the same set is silent, so a sync repeating the
// account data sends nothing. AllStarred lists every room's stars.
func TestAStarredSetChangeIsHeardOnce(t *testing.T) {
	t.Parallel()
	cache, ctx := openTemp(t), t.Context()
	heard := 0
	cache.OnStarredChange(func() { heard++ })
	const room = domain.RoomID(mx + "!r:x")
	sets := [][]domain.EventID{nil, {mx + "$1"}, {mx + "$1", mx + "$2"}, {mx + "$2", mx + "$1"}, {mx + "$2"}}
	same := func(a, b []domain.EventID) bool {
		a, b = slices.Clone(a), slices.Clone(b)
		slices.Sort(a)
		slices.Sort(b)
		return slices.Equal(a, b)
	}
	for _, from := range sets {
		for _, to := range sets {
			if err := cache.SetStarred(ctx, room, from, 1); err != nil {
				t.Fatal(err)
			}
			heard = 0
			if err := cache.SetStarred(ctx, room, to, 2); err != nil {
				t.Fatal(err)
			}
			if want := map[bool]int{true: 0, false: 1}[same(from, to)]; heard != want {
				t.Errorf("%v → %v: heard %d, want %d", from, to, heard, want)
			}
		}
	}

	const other = domain.RoomID(mx + "!o:x")
	if err := cache.SetStarred(ctx, other, []domain.EventID{mx + "$3"}, 3); err != nil {
		t.Fatal(err)
	}
	got, err := cache.AllStarred(ctx)
	want := []domain.Star{{Room: other, Event: mx + "$3"}, {Room: room, Event: mx + "$2"}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("AllStarred = %v, %v; want %v", got, err, want)
	}
}
