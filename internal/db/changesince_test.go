package db

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// ChangeSince resumes before the first change committed at or after the time, takes a
// message changed again at its new time, and does not reach before the oldest change
// it holds, nor into an empty cache.
func TestChangeSinceResumesBeforeTheFirstChangeAtTheTime(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cache := openTemp(t)
	if _, _, ok, err := cache.ChangeSince(ctx, time.UnixMilli(1)); err != nil || ok {
		t.Fatalf("an empty cache: ok %v, err %v; want not ok", ok, err)
	}
	const room = domain.RoomID(mx + "!r:x")
	commit := func(id, body string, at int64) {
		t.Helper()
		mustSave(t, cache, room, domain.Message{ID: domain.EventID(mx + id), Sender: "matrix:@a:x", Body: body, Timestamp: time.UnixMilli(1)})
		// A commit stamps with the machine's clock, far above the test's times.
		if _, err := cache.db.ExecContext(ctx, "UPDATE message_change_times SET at_ms = ? WHERE at_ms > 1e9", at); err != nil {
			t.Fatal(err)
		}
	}
	commit("$a", "a", 1000)
	commit("$b", "b", 2000)
	commit("$c", "c", 3000)
	commit("$a", "a edited", 4000)

	for _, tc := range []struct {
		since int64
		want  []string
	}{
		{2000, []string{"b", "c", "a edited"}},
		{2001, []string{"c", "a edited"}},
		{3500, []string{"a edited"}},
		{4001, nil},
	} {
		_, after, ok, err := cache.ChangeSince(ctx, time.UnixMilli(tc.since))
		if err != nil || !ok {
			t.Fatalf("since %d: ok %v, err %v", tc.since, ok, err)
		}
		var got []string
		for _, c := range changedAfter(t, cache, after) {
			got = append(got, c.Message.Body)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("since %d replays %v, want %v", tc.since, got, tc.want)
		}
	}
	if _, _, ok, _ := cache.ChangeSince(ctx, time.UnixMilli(1999)); ok {
		t.Error("since 1999, before the oldest change (b, at 2000, since a moved): ok, want read again")
	}
}

// A cache upgraded to change times takes the upgrade's time for what it numbered before:
// a resume from before the upgrade reads again rather than trusting a message's own
// time, which an edit since could be newer than.
func TestAnUpgradeTimesEarlierChangesAtTheUpgrade(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "cache.db")
	old, err := open(ctx, path, testKey, newSchemaPlan(migrations[:3]))
	if err != nil {
		t.Fatal(err)
	}
	mustSave(t, old, mx+"!r:x", domain.Message{ID: mx + "$old", Sender: "matrix:@a:x", Body: "old", Timestamp: time.UnixMilli(1)})
	if _, err = old.db.ExecContext(ctx, "DROP TABLE message_change_times"); err != nil { // as v4 had none
		t.Fatal(err)
	}
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	upgrade := time.Now().Truncate(time.Second)
	cache, err := Open(ctx, path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cache.Close() })
	var at int64
	if err = cache.db.QueryRowContext(ctx, "SELECT at_ms FROM message_change_times").Scan(&at); err != nil {
		t.Fatal(err)
	}
	if at < upgrade.UnixMilli() || at > time.Now().UnixMilli() {
		t.Errorf("the earlier change is timed %v, want the upgrade's, from %v", time.UnixMilli(at), upgrade)
	}
	if _, _, before, beforeErr := cache.ChangeSince(ctx, time.UnixMilli(at-1)); beforeErr != nil || before {
		t.Errorf("since before the upgrade: ok %v, err %v; want read again", before, beforeErr)
	}
	_, after, ok, err := cache.ChangeSince(ctx, time.UnixMilli(at))
	if err != nil || !ok {
		t.Fatalf("since the upgrade: ok %v, err %v", ok, err)
	}
	if got := changedAfter(t, cache, after); len(got) != 1 || got[0].Message.Body != "old" {
		t.Errorf("since the upgrade replays %v, want the message numbered before it", got)
	}
}
