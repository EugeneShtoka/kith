package proxy

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
)

// filled is how long a bounded world's whole deep history may take to fill: under the
// race detector, beside the package's other parallel tests, CI's runners take past settle.
const filled = 4 * settle

// boundedWorld is startWorld with !a deep too, its proxy over a store held to bound
// bytes.
func boundedWorld(t *testing.T, bound int64) *world {
	t.Helper()
	w := &world{f: startWorld(), path: filepath.Join(t.TempDir(), "proxy.db"), key: newKey(t)}
	w.f.history("!a", deep)
	w.r = serveFake(t, w.f)
	w.store = openTestStore(t, w.path, w.key)
	if err := w.store.SetBound(t.Context(), bound); err != nil {
		t.Fatal(err)
	}
	w.view = heldView(t, w.store)
	t.Cleanup(func() { _ = w.store.Close() })
	return w
}

// heldBytes is the bytes of every message the store holds of rooms.
func heldBytes(ctx context.Context, w *world, rooms ...string) (int64, error) {
	var n int64
	for _, room := range rooms {
		rows, err := w.store.Timeline(ctx, room, 1<<30)
		if err != nil {
			return 0, err
		}
		for _, b := range rows {
			n += int64(len(b))
		}
	}
	return n, nil
}

// Caches a derived result: a store held to a bound smaller than the bridge's history
// keeps the newest of it, every room's history held back to one time and nothing
// before, under the bound; and the fill comes to rest rather than filling back what the
// trim takes again.
func TestTheBoundKeepsTheNewestHistoryAndTheFillRests(t *testing.T) {
	t.Parallel()
	const bound = 150_000
	w := boundedWorld(t, bound)
	w.sp = serveProxyOf(t, w.r, w.store, w.path, true)
	ctx := t.Context()
	eventually(t, filled, "the fill came to rest", func() error {
		if rooms, err := w.store.Unfilled(ctx); err != nil || len(rooms) > 0 {
			return fmt.Errorf("rooms still to fill: %v %w", rooms, err)
		}
		if room, _, behind, err := w.store.Behind(ctx); err != nil || behind {
			return fmt.Errorf("%s's history still to fill back: %w", room, err)
		}
		if w.f.arounds.Load() == 0 {
			return errors.New("no room filled back yet")
		}
		return nil
	})
	asked := w.f.arounds.Load()
	time.Sleep(3 * retryAfter)
	if more := w.f.arounds.Load() - asked; more > 0 {
		t.Errorf("the fill asked %d more pages once at rest: it fills back what the bound trims", more)
	}
	held, err := heldBytes(ctx, w, "!a", "!b", "!c")
	if err != nil {
		t.Fatal(err)
	}
	if held > bound || held == 0 {
		t.Errorf("the store holds %d bytes of messages, bound to %d", held, bound)
	}
	// Every message the store holds is newer than every one it does not.
	var kept, dropped []time.Time
	for room, profile := range map[string]string{"!a": "Home", "!b": "Home", "!c": "Work"} {
		got, err := history(ctx, w.view, profile, room)
		if err != nil {
			t.Fatal(err)
		}
		w.f.mu.Lock()
		all := slices.Clone(w.f.msgs[room])
		w.f.mu.Unlock()
		if len(got) > 0 && !proto.Equal(got[len(got)-1], all[len(all)-1]) {
			t.Errorf("%s's newest held is %v, the bridge's %v", room, got[len(got)-1], all[len(all)-1])
		}
		suffix := all[len(all)-len(got):]
		for i := range got {
			if !proto.Equal(got[i], suffix[i]) {
				t.Fatalf("%s's held history is not the bridge's newest %d: message %d is %v, want %v", room, len(got), i, got[i], suffix[i])
			}
		}
		for _, m := range got {
			kept = append(kept, m.GetTimestamp().AsTime())
		}
		for _, m := range all[:len(all)-len(got)] {
			dropped = append(dropped, m.GetTimestamp().AsTime())
		}
	}
	if len(dropped) == 0 {
		t.Fatal("the bound trimmed nothing: make it smaller than the history")
	}
	if oldestKept, newestDropped := slices.MinFunc(kept, time.Time.Compare), slices.MaxFunc(dropped, time.Time.Compare); !newestDropped.Before(oldestKept) {
		t.Errorf("the store dropped a message of %v and kept one of %v: the oldest go first", newestDropped, oldestKept)
	}
}

// Every room's newest page is filled before any room's older history, so every room
// opens offline early in a first fill.
func TestEveryRoomOpensBeforeAnyIsFilledBack(t *testing.T) {
	t.Parallel()
	w := boundedWorld(t, 1<<30)
	var mu sync.Mutex
	var early []string
	w.f.onAround = func(room string, _ []*v1.Message) {
		rooms, err := w.store.Unfilled(context.Background())
		mu.Lock()
		defer mu.Unlock()
		if err != nil || len(rooms) > 0 {
			early = append(early, fmt.Sprintf("%s filled back before %v opened: %v", room, rooms, err))
		}
	}
	w.sp = serveProxyOf(t, w.r, w.store, w.path, true)
	eventually(t, filled, "the fill came to rest", func() error {
		room, _, behind, err := w.store.Behind(t.Context())
		if behind {
			err = errors.Join(err, fmt.Errorf("%s's history still to fill back", room))
		}
		if w.f.arounds.Load() == 0 {
			err = errors.Join(err, errors.New("no room filled back yet"))
		}
		return err
	})
	mu.Lock()
	defer mu.Unlock()
	for _, e := range early {
		t.Error(e)
	}
}
