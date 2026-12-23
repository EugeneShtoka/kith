package db

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// ID lists longer than SQLite's 32,766 bound variables still answer; each reader is
// asked with one, plus the one room that matters.
func TestLongIDListsStillAnswer(t *testing.T) {
	t.Parallel()
	cache, ctx := openTemp(t), context.Background()
	const room = domain.RoomID(mx + "!r:x")
	if err := cache.SaveRooms(ctx, mxRooms, []domain.Room{{ID: room, Name: "R"}}); err != nil {
		t.Fatal(err)
	}
	if err := cache.SaveMembers(ctx, room, []domain.Member{{UserID: "matrix:@d:x", DisplayName: "Dana"}}); err != nil {
		t.Fatal(err)
	}
	if err := cache.SaveMessages(ctx, room, []domain.Message{{ID: mx + "$m", Sender: "matrix:@d:x", Body: "hello there"}}); err != nil {
		t.Fatal(err)
	}
	const n = 40000
	rooms := make([]domain.RoomID, 0, n+1)
	events := make([]domain.EventID, 0, n+1)
	for i := range n {
		rooms = append(rooms, domain.RoomID(fmt.Sprintf(mx+"!%d:x", i)))
		events = append(events, domain.EventID(fmt.Sprintf(mx+"$%d", i)))
	}
	rooms = append(rooms, room)
	events = append(events, mx+"$m")

	for name, ask := range map[string]func() (int, error){
		"RoomsWith": func() (int, error) {
			got, err := cache.RoomsWith(ctx, []string{"matrix:@d:x"}, domain.TheseRooms(rooms), 10)
			return len(got), err
		},
		"SearchMessages": func() (int, error) {
			got, err := cache.SearchMessages(ctx, domain.SearchRequest{Filter: domain.SearchFilter{Terms: "hello"}, Rooms: domain.TheseRooms(rooms), Limit: 10})
			return len(got), err
		},
		"SearchSenders": func() (int, error) {
			got, err := cache.SearchSenders(ctx, domain.TheseRooms(rooms), 10)
			return len(got), err
		},
		"RecentBodies": func() (int, error) {
			got, err := cache.RecentBodies(ctx, domain.TheseRooms(rooms), nil, 10)
			return len(got), err
		},
		"SetStarred": func() (int, error) {
			if err := cache.SetStarred(ctx, room, events, 1); err != nil {
				return 0, err
			}
			ok, err := cache.IsStarred(ctx, room, mx+"$m")
			if ok {
				return 1, err
			}
			return 0, err
		},
		"EmojiScores": func() (int, error) {
			_, err := cache.EmojiScores(ctx, domain.EmojiReaction, room, rooms, []string{"matrix:@me:x"}, "")
			return 1, err
		},
	} {
		if got, err := ask(); err != nil || got == 0 {
			t.Errorf("%s over %d IDs = %d results, %v; want an answer", name, len(rooms), got, err)
		}
	}
}

// A room snapshot over SQLite's variable limit still sweeps rooms it omits.
func TestAVeryLongRoomSnapshotStillSweeps(t *testing.T) {
	t.Parallel()
	cache, ctx := openTemp(t), context.Background()
	if err := cache.SaveRooms(ctx, mxRooms, []domain.Room{{ID: mx + "!gone:x", Name: "Gone"}}); err != nil {
		t.Fatal(err)
	}
	rooms := make([]domain.Room, 33_000)
	for i := range rooms {
		rooms[i] = domain.Room{ID: domain.RoomID(fmt.Sprintf(mx+"!r%d:x", i)), Name: "R"}
	}
	if err := cache.SaveRooms(ctx, mxRooms, rooms); err != nil {
		t.Fatalf("SaveRooms(33,000) = %v", err)
	}
	got, err := cache.Rooms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(rooms) {
		t.Fatalf("%d rooms after the sweep, want %d (the gone room swept)", len(got), len(rooms))
	}
}

// Sweeping a room with a long history stays inside SQLite's memory cap: its messages
// go a batch per statement, not in one statement whose journal is held in memory.
func TestSweepingALongHistoryStaysInsideTheMemoryCap(t *testing.T) {
	t.Parallel()
	ctx := sqlite3.WithMaxMemory(context.Background(), 16<<20)
	cache, err := Open(ctx, filepath.Join(t.TempDir(), "cache.db"), testKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cache.Close() })
	const gone, kept = domain.RoomID(mx + "!gone:x"), domain.RoomID(mx + "!kept:x")
	if err := cache.SaveRooms(ctx, mxRooms, []domain.Room{{ID: gone}, {ID: kept}}); err != nil {
		t.Fatal(err)
	}
	const n = 20 * deleteBatch
	for start := 0; start < n; start += deleteBatch {
		page := make([]domain.Message, deleteBatch)
		for i := range page {
			page[i] = domain.Message{
				ID:        domain.EventID(fmt.Sprintf(mx+"$%d", start+i)),
				Sender:    "matrix:@d:x",
				Body:      fmt.Sprintf("message %d of a long and chatty history, words enough to index", start+i),
				Timestamp: time.UnixMilli(int64(start + i)),
			}
		}
		if err := cache.SaveMessages(ctx, gone, page); err != nil {
			t.Fatal(err)
		}
	}
	mustSave(t, cache, kept, domain.Message{ID: mx + "$kept", Sender: "matrix:@d:x", Body: "stays"})

	if err := cache.SaveRooms(ctx, mxRooms, []domain.Room{{ID: kept}}); err != nil {
		t.Fatalf("SaveRooms() sweeping %d messages = %v", n, err)
	}
	if got, err := cache.Messages(ctx, gone, 10); err != nil || len(got) != 0 {
		t.Errorf("the swept room's messages = %d, %v; want none", len(got), err)
	}
	if got, err := cache.Messages(ctx, kept, 10); err != nil || len(got) != 1 {
		t.Errorf("the kept room's messages = %d, %v; want its one", len(got), err)
	}
}
