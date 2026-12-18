package local

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/db"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// seedRoom registers a room, which every other table references.
func seedRoom(t *testing.T, cache *db.Cache, roomID domain.RoomID) {
	t.Helper()
	if err := cache.SaveRooms(context.Background(), mxRooms, []domain.Room{{ID: roomID, Name: "Room"}}); err != nil {
		t.Fatalf("SaveRooms: %v", err)
	}
}

func TestRecordEmojiFeedsTheRanking(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	b := backendWithCache(t, "matrix:@me:example.org")
	seedRoom(t, b.cache, mx+"!r:x")

	for range 3 {
		if err := b.RecordEmoji(ctx, domain.EmojiComposed, mx+"!r:x", "🎉"); err != nil {
			t.Fatalf("RecordEmoji: %v", err)
		}
	}
	if err := b.RecordEmoji(ctx, domain.EmojiComposed, mx+"!r:x", "👍"); err != nil {
		t.Fatalf("RecordEmoji: %v", err)
	}

	got, err := b.EmojiScores(ctx, domain.EmojiComposed, mx+"!r:x", nil, "room")
	if err != nil {
		t.Fatalf("EmojiScores: %v", err)
	}
	if got["🎉"] <= got["👍"] {
		t.Errorf("scores = %v, want the most-used ranked highest", got)
	}
	// Composed and reaction emoji are ranked separately.
	other, err := b.EmojiScores(ctx, domain.EmojiReaction, mx+"!r:x", nil, "room")
	if err != nil {
		t.Fatalf("EmojiScores(reaction): %v", err)
	}
	if len(other) != 0 {
		t.Errorf("react ranking = %v, want nothing — those were composed", other)
	}
}

// Each named room's latest message is its newest cached one; a room with none cached,
// or one kith does not know, is left out.
func TestLatestMessagesIsEachRoomsNewest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b := backendWithCache(t, "matrix:@me:example.org")
	talk, quiet := domain.RoomID(mx+"!talk:x"), domain.RoomID(mx+"!quiet:x")
	if err := b.cache.SaveRooms(ctx, mxRooms, []domain.Room{{ID: talk, Name: "Talk"}, {ID: quiet, Name: "Quiet"}}); err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1_700_000_000, 0)
	if err := b.cache.SaveMessages(ctx, talk, []domain.Message{
		{ID: mx + "$new", RoomID: talk, Sender: "matrix:@dana:x", Body: "see you then", Timestamp: at.Add(time.Minute)},
		{ID: mx + "$old", RoomID: talk, Sender: "matrix:@dana:x", Body: "lunch?", Timestamp: at},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := b.LatestMessages(ctx, []domain.RoomID{talk, quiet, mx + "!unknown:x"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[talk].Body != "see you then" {
		t.Errorf("LatestMessages = %+v, want only Talk's newest", got)
	}
}

// A service without a cache answers every read with nothing rather than failing.
func TestCachelessReadsAnswerNothing(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	b := New(nil, nil)

	if got, err := b.CachedTimeline(ctx, mx+"!r:x"); err != nil || got != nil {
		t.Errorf("CachedTimeline = (%v, %v), want nothing", got, err)
	}
	if got, err := b.LatestMessages(ctx, []domain.RoomID{mx + "!r:x"}); err != nil || got != nil {
		t.Errorf("LatestMessages = (%v, %v), want nothing", got, err)
	}
	if got, err := b.CachedReactions(ctx, mx+"!r:x"); err != nil || got != nil {
		t.Errorf("CachedReactions = (%v, %v), want nothing", got, err)
	}
	if got, err := b.SenderSlots(ctx, mx+"!r:x"); err != nil || got != nil {
		t.Errorf("SenderSlots = (%v, %v), want nothing", got, err)
	}
	if err := b.SaveSenderSlots(ctx, mx+"!r:x", map[string]int{"matrix:@a:x": 1}); err != nil {
		t.Errorf("SaveSenderSlots with no cache: %v", err)
	}
	if got, err := b.SearchSenders(ctx, domain.EveryRoom(), 10); err != nil || got != nil {
		t.Errorf("SearchSenders = (%v, %v), want nothing", got, err)
	}
	if got, err := b.EmojiScores(ctx, domain.EmojiReaction, mx+"!r:x", nil, "room"); err != nil || got != nil {
		t.Errorf("EmojiScores = (%v, %v), want nothing", got, err)
	}
	if err := b.RecordEmoji(ctx, domain.EmojiReaction, mx+"!r:x", "👍"); err != nil {
		t.Errorf("RecordEmoji with no cache: %v", err)
	}
}

func TestRecordReactionRefusalFromTheClient(t *testing.T) {
	t.Parallel()

	b := backendWithCache(t, "matrix:@eugene:example.org")
	ctx := context.Background()
	if err := b.RecordReactionRefusal(ctx, "RCS", "🤯"); err != nil {
		t.Fatal(err)
	}
	refusals, err := b.ReactionRefusals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(refusals) != 1 || refusals[0].Protocol != "RCS" || refusals[0].Emoji != "🤯" {
		t.Errorf("refusals = %+v, want one RCS/🤯", refusals)
	}
}

// Clearing empties the cache and has the network refill it from the start.
func TestClearCacheEmptiesItAndRewinds(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	net := &fakeNetwork{me: []string{"matrix:@me:x"}}
	s := New(testCache(t), net)
	seedRoom(t, s.cache, mx+"!r:x")
	if err := s.ClearCache(ctx); err != nil {
		t.Fatalf("ClearCache: %v", err)
	}
	if rooms, err := s.cache.Rooms(ctx); err != nil || len(rooms) != 0 {
		t.Errorf("rooms after clearing = (%v, %v), want none", rooms, err)
	}
	if net.rewinds != 1 {
		t.Errorf("rewinds = %d, want 1: an emptied cache nobody refills stays empty", net.rewinds)
	}
}

// Clearing with no cache open says so: success would read as done.
func TestClearingWithNoCacheIsAnError(t *testing.T) {
	t.Parallel()
	if err := New(nil, nil).ClearCache(context.Background()); !errors.Is(err, errNoCache) {
		t.Fatalf("ClearCache() with no cache = %v, want errNoCache", err)
	}
}

// A read another bridge made is kept in the cache and the room counted again, so its
// badge clears; nothing reaches a network. One the cache holds as far moves nothing.
func TestAReadMadeElsewhereIsKeptAndCounted(t *testing.T) {
	t.Parallel()
	net := &fakeNetwork{}
	cache := testCache(t)
	s := New(cache, net)
	const room = domain.RoomID("matrix:0123456789abcdef/!kept:example.org")
	seedRoom(t, cache, room)
	read := domain.ReadPosition{Room: room, Event: "$e5", At: 5000}
	for range 2 {
		if err := s.KeepReads(t.Context(), []domain.ReadPosition{read}, nil); err != nil {
			t.Fatal(err)
		}
	}
	held, err := s.HeldReads(t.Context(), []domain.ReadPosition{{Room: room}})
	if err != nil || len(held) != 1 || held[0] != read {
		t.Errorf("HeldReads = %+v, %v; want %+v", held, err, read)
	}
	if len(net.recounted) != 1 || net.recounted[0] != room {
		t.Errorf("counted again %v, want the room once", net.recounted)
	}
}
