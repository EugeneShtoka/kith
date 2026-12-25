package proxy

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/clientstore"
)

// searchLists is whom each profile hides and the starred messages, as a bridge has them.
type searchLists struct {
	hidden map[string][]string
	stars  []*v1.StarredMessage
}

// Enforces scope: held, a search leaves out whom the profile hides and narrows starred
// to the stars kept, as kithd's does, for every header (each profile, another case,
// none, one the bridge does not have) and every search (terms, starred, starred with
// terms, senders). Lists the bridge changed are followed; an empty star list is no
// starred message, not every one; and lists never kept refuse the search rather than
// show whom the profile hides.
func TestAHeldSearchLeavesOutWhomTheProfileHides(t *testing.T) {
	t.Parallel()
	first := searchLists{
		hidden: map[string][]string{"Home": {"@spam:x"}, "Work": {"@eve:x"}},
		stars: []*v1.StarredMessage{{RoomId: "!a", EventId: "$zaa"}, {RoomId: "!b", EventId: "$zb"}, {RoomId: "!c", EventId: "$zc"},
			{RoomId: "!a", EventId: "$zcc"}}, // $zcc is in !c: a star names its room too
	}
	second := searchLists{hidden: map[string][]string{"Home": {"@spam:x", "@carol:x"}}, stars: []*v1.StarredMessage{}}
	for _, tc := range []struct {
		name    string
		steps   []searchLists
		noLists bool
	}{
		{name: "kept", steps: []searchLists{first}},
		{name: "kept, then changed", steps: []searchLists{first, second}},
		{name: "never kept", steps: []searchLists{first}, noLists: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.f.noLists.Store(tc.noLists)
			for _, m := range []*v1.Message{
				{Id: "$za", RoomId: "!a", Sender: "@spam:x", Body: "zebra a"},
				{Id: "$zaa", RoomId: "!a", Sender: "@carol:x", Body: "zebra aa"},
				{Id: "$zb", RoomId: "!b", Sender: "@eve:x", Body: "zebra b"},
				{Id: "$zc", RoomId: "!c", Sender: "@spam:x", Body: "zebra c"},
				{Id: "$zcc", RoomId: "!c", Sender: "@carol:x", Body: "zebra cc"},
			} {
				w.f.deliver(m)
			}
			for _, step := range tc.steps {
				w.f.lists(step.hidden, step.stars)
				eventually(t, settle, "the store settled", func() error {
					if tc.noLists {
						return storeHolds(t.Context(), w.store, "zebra", 5)
					}
					return heldSame(t.Context(), w)
				})
			}
			last := tc.steps[len(tc.steps)-1]
			for _, header := range []string{"Home", "home", "Work", "", "Nobody"} {
				for _, q := range []string{"zebra", "starred", "starred zebra", "senders"} {
					got, gotErr := heldSearch(t.Context(), w, header, q)
					want, wantErr := modelSearch(w.f, last, header, q, tc.noLists)
					if connect.CodeOf(gotErr) != connect.CodeOf(wantErr) || (gotErr == nil) != (wantErr == nil) || !slices.Equal(got, want) {
						t.Errorf("%s in %q = %v, %v; want %v, %v", q, header, got, gotErr, want, wantErr)
					}
				}
			}
		})
	}
}

// storeHolds waits for the store to hold n messages matching term, read unfiltered.
func storeHolds(ctx context.Context, store *clientstore.Store, term string, n int) error {
	hits, err := store.Search(ctx, clientstore.Search{Match: term, AllRooms: true, Limit: 100})
	if err != nil || len(hits) != n {
		return fmt.Errorf("the store holds %d of %q, want %d: %w", len(hits), term, n, err)
	}
	return nil
}

// heldSearch is q asked of the held view in header's profile: the hits' room and event,
// or for senders their IDs, sorted.
func heldSearch(ctx context.Context, w *world, header, q string) ([]string, error) {
	var out []string
	if q == "senders" {
		res, err := w.view.SearchSenders(ctx, inProfile(&v1.SearchSendersRequest{AllRooms: true}, header))
		if err != nil {
			return nil, err
		}
		for _, m := range res.Msg.GetMembers() {
			out = append(out, m.GetUserId())
		}
	} else {
		req := &v1.SearchMessagesRequest{AllRooms: true, Limit: searchLimit, Starred: q != "zebra"}
		if q != "starred" {
			req.Query = "zebra"
		}
		res, err := w.view.SearchMessages(ctx, inProfile(req, header))
		if err != nil {
			return nil, err
		}
		for _, h := range res.Msg.GetHits() {
			out = append(out, h.GetRoomId()+" "+h.GetEventId())
		}
	}
	slices.Sort(out)
	return out, nil
}

// modelSearch is what kithd answers q in header's profile with lists: the rooms the
// profile holds (all of them for no header), whom it hides left out and starred
// narrowed to the stars in its rooms (for no header the first profile's, as every kept
// answer). Lists never kept are unavailable.
func modelSearch(f *fakeBridge, lists searchLists, header, q string, noLists bool) ([]string, error) {
	p, named, err := f.profile(header)
	if err != nil {
		return nil, err
	}
	if noLists {
		return nil, connect.NewError(connect.CodeUnavailable, errOffline)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	starred := func(room, event string) bool {
		return slices.Contains(f.sets[p], room) && slices.ContainsFunc(lists.stars, func(s *v1.StarredMessage) bool {
			return s.GetRoomId() == room && s.GetEventId() == event
		})
	}
	var out []string
	for room, msgs := range f.msgs {
		if named && !slices.Contains(f.sets[p], room) {
			continue
		}
		for _, m := range msgs {
			if slices.Contains(lists.hidden[p], m.GetSender()) {
				continue
			}
			switch {
			case q == "senders":
				if !slices.Contains(out, m.GetSender()) {
					out = append(out, m.GetSender())
				}
			case q != "zebra" && !starred(room, m.GetId()):
			case q != "starred" && !hasWordFrom(m.GetBody(), "zebra"):
			default:
				out = append(out, room+" "+m.GetId())
			}
		}
	}
	slices.Sort(out)
	return out, nil
}
