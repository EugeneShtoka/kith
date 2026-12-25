package proxy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/clientstore"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// readsBridge is a bridge as a late read meets it: each room's unread state now, and
// what it answers a read, with every read it was sent written down.
type readsBridge struct {
	backendv1connect.BackendServiceHandler

	mu     sync.Mutex
	unread map[string]*v1.Unread
	// down has CachedUnread unavailable; refuse and gone are what a read is answered.
	down, refuse, gone bool
	sent               []sentRead
	// onRead, when set, runs as each read arrives.
	onRead func()
}

// sentRead is one read a bridge was sent: Event "" for MarkRoomsRead.
type sentRead struct {
	room, event, profile string
	private              bool
}

func (b *readsBridge) CachedUnread(_ context.Context, r *connect.Request[v1.CachedUnreadRequest]) (*connect.Response[v1.CachedUnreadResponse], error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.down {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("down"))
	}
	res := &v1.CachedUnreadResponse{}
	for _, u := range b.unread {
		res.Unread = append(res.Unread, proto.CloneOf(u))
	}
	return connect.NewResponse(res), nil
}

// answer writes s down and is what the bridge answers it.
func (b *readsBridge) answer(s sentRead) error {
	b.mu.Lock()
	b.sent = append(b.sent, s)
	on := b.onRead
	refuse, gone := b.refuse, b.gone
	b.mu.Unlock()
	if on != nil {
		on()
	}
	switch {
	case gone:
		return connect.NewError(connect.CodeUnavailable, errors.New("gone"))
	case refuse:
		return connect.NewError(connect.CodeNotFound, errors.New("left"))
	}
	return nil
}

func (b *readsBridge) MarkRead(_ context.Context, r *connect.Request[v1.MarkReadRequest]) (*connect.Response[v1.MarkReadResponse], error) {
	err := b.answer(sentRead{r.Msg.GetRoomId(), r.Msg.GetEventId(), r.Header().Get(profileHeader), r.Msg.GetPrivate()})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.MarkReadResponse{}), nil
}

// MarkRoomsRead answers a refusal as kithd does, counted in the answer.
func (b *readsBridge) MarkRoomsRead(_ context.Context, r *connect.Request[v1.MarkRoomsReadRequest]) (*connect.Response[v1.MarkRoomsReadResponse], error) {
	res := &v1.MarkRoomsReadResponse{}
	for _, room := range r.Msg.GetRoomIds() {
		err := b.answer(sentRead{room, "", r.Header().Get(profileHeader), r.Msg.GetPrivate()})
		switch {
		case connect.CodeOf(err) == connect.CodeUnavailable:
			return nil, err
		case err != nil:
			res.Failed++
			res.FirstError = err.Error()
		default:
			res.Marked++
		}
	}
	return connect.NewResponse(res), nil
}

// readsStore is a store holding profile Home with rooms, and Home's unread answer.
func readsStore(t *testing.T, rooms []string, unread ...*v1.Unread) *clientstore.Store {
	t.Helper()
	ctx := t.Context()
	store := openTestStore(t, filepath.Join(t.TempDir(), "proxy.db"), newKey(t))
	t.Cleanup(func() { _ = store.Close() })
	key, err := requestKey(&v1.CachedUnreadRequest{})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := proto.Marshal(&v1.CachedUnreadResponse{Unread: unread})
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{
		store.PutMeta(ctx, profilesKey, `["Home"]`),
		store.SetRooms(ctx, "Home", rooms),
		store.PutAnswer(ctx, "CachedUnread", "Home", key, answer),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return store
}

// readsProxy is a proxy of bridge over store, not run: the test switches it.
func readsProxy(t *testing.T, rb *readsBridge, store *clientstore.Store) *proxy {
	t.Helper()
	_, h := backendv1connect.NewBackendServiceHandler(rb)
	log := slog.New(slog.DiscardHandler)
	times, _ := setup.Failover(config.Failover{})
	rt := newRoutes([]*bridge{newBridge(config.Bridge{Name: "one", ID: "one"}, serveHandler(t, h).upstream(), log)}, times, log)
	return newProxy(t.Context(), rt, store, "", log)
}

// TestALateReadUndoesNothingDoneElsewhere sends one read made offline into every state
// the bridge can hold its room in when it answers again, and every answer it can give.
// Whatever happened meanwhile, the read never takes away a mark made elsewhere since,
// never goes out behind what the bridge holds read, goes out otherwise, and is kept
// only while the bridge has not taken or refused it.
func TestALateReadUndoesNothingDoneElsewhere(t *testing.T) {
	ctx := t.Context()
	const room = "!r"
	store := readsStore(t, []string{room})
	for i, ev := range []string{"$1", "$2", "$3"} {
		msg := clientstore.Message{Event: ev, At: time.UnixMilli(int64(1000 * (i + 1))), Message: []byte(ev)}
		if err := store.PutStream(ctx, room, []clientstore.Message{msg}, "m", "e", int64(i+1)); err != nil {
			t.Fatal(err)
		}
	}
	bridge := &readsBridge{BackendServiceHandler: backendv1connect.UnimplementedBackendServiceHandler{}}
	p := readsProxy(t, bridge, store)

	// Where the bridge holds the room read when it answers; the read made offline is
	// through $2 (or the whole room).
	positions := []struct {
		name string
		u    *v1.Unread // nil: the profile holds the room no more
		// mainRead: nothing unread on the main timeline; atOrPast: read through $2 or later.
		mainRead, threads, atOrPast bool
	}{
		{"left", nil, false, false, false},
		{"all read", &v1.Unread{ReadEvent: "$3"}, true, false, true},
		{"threads unread", &v1.Unread{ReadEvent: "$3", Threads: []*v1.ThreadUnread{{Root: "$1", Unread: 1}}}, true, true, true},
		{"behind", &v1.Unread{ReadEvent: "$1", Notifications: 2, Messages: 2}, false, false, false},
		{"at", &v1.Unread{ReadEvent: "$2", Notifications: 1, Messages: 1}, false, false, true},
		{"past", &v1.Unread{ReadEvent: "$3", Notifications: 1, Messages: 1}, false, false, true},
		{"unknown", &v1.Unread{ReadEvent: "$9", Notifications: 1, Messages: 1}, false, false, false},
		{"counted not", &v1.Unread{ReadEvent: "$1", Notifications: 1}, false, false, false},
	}
	answers := []string{"takes", "refuses", "gone", "down"}

	for _, whole := range []bool{false, true} {
		for _, storeMarked := range []bool{false, true} {
			for _, bridgeMarked := range []bool{false, true} {
				for _, pos := range positions {
					for _, answer := range answers {
						name := fmt.Sprintf("whole=%v/storeMarked=%v/bridgeMarked=%v/%s/%s", whole, storeMarked, bridgeMarked, pos.name, answer)
						read := clientstore.Read{Room: room, Profile: "Home", Event: "$2", Private: true, Marked: storeMarked}
						if whole {
							read.Event = ""
						}
						if err := store.PutRead(ctx, read); err != nil {
							t.Fatal(err)
						}
						bridge.mu.Lock()
						bridge.unread, bridge.sent = map[string]*v1.Unread{}, nil
						if pos.u != nil {
							u := proto.CloneOf(pos.u)
							u.RoomId, u.Marked = room, bridgeMarked
							bridge.unread[room] = u
						}
						bridge.down, bridge.refuse, bridge.gone = answer == "down", answer == "refuses", answer == "gone"
						bridge.mu.Unlock()

						p.sendReads(ctx)

						newerMark := bridgeMarked && !storeMarked
						readThere := !bridgeMarked && ((pos.mainRead && (!whole || !pos.threads)) || (!whole && pos.atOrPast))
						wantSent := answer != "down" && pos.u != nil && !newerMark && !readThere
						wantKept := answer == "down" || (wantSent && answer == "gone")

						bridge.mu.Lock()
						sent := bridge.sent
						bridge.mu.Unlock()
						switch want := (sentRead{room, read.Event, "Home", true}); {
						case wantSent && !slices.Equal(sent, []sentRead{want}):
							t.Errorf("%s: sent %v, want only %v", name, sent, want)
						case !wantSent && len(sent) > 0:
							t.Errorf("%s: sent %v, want nothing (newer mark %v, read there %v)", name, sent, newerMark, readThere)
						}
						reads, err := store.Reads(ctx)
						if err != nil {
							t.Fatal(err)
						}
						if kept := len(reads) > 0; kept != wantKept {
							t.Errorf("%s: kept %v, want %v", name, kept, wantKept)
						}
						if err := store.DropRead(ctx, read); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
		}
	}
}

// TestAReadMadeOfflineShowsTheRoomRead reads rooms with the bridge out of reach, as
// opening a room and `m` do: every client sees each read at once on its unread stream
// and in CachedUnread, the store keeps it with the mark it held, a room outside the
// profile is refused, and marking unread stays refused.
func TestAReadMadeOfflineShowsTheRoomRead(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := readsStore(t, []string{"!a", "!b"},
		&v1.Unread{RoomId: "!a", Notifications: 3, Messages: 3, Mentions: 1, Marked: true},
		&v1.Unread{RoomId: "!b", Notifications: 1, Messages: 1, Threads: []*v1.ThreadUnread{{Root: "$t", Unread: 2}}})
	c := heldView(t, store)
	streamReq := connect.NewRequest(&v1.UnreadStreamRequest{})
	streamReq.Header().Set(profileHeader, "Home")
	st, err := c.UnreadStream(ctx, streamReq)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	st.ResponseHeader() // the stream is open: every read from here on is told
	frames := make(chan *v1.Unread, 4)
	go func() {
		for st.Receive() {
			frames <- st.Msg().GetUnread()
		}
	}()
	frame := func() *v1.Unread {
		t.Helper()
		select {
		case u := <-frames:
			return u
		case <-ctx.Done():
			t.Fatal("no frame on the unread stream")
			return nil
		}
	}

	read := connect.NewRequest(&v1.MarkReadRequest{RoomId: "!a", EventId: "$5", Private: true})
	read.Header().Set(profileHeader, "Home")
	if _, err = c.MarkRead(ctx, read); err != nil {
		t.Fatal(err)
	}
	wantA := &v1.Unread{RoomId: "!a", ReadEvent: "$5"}
	if u := frame(); !proto.Equal(u, wantA) {
		t.Errorf("stream said %v after reading !a, want %v", u, wantA)
	}

	rooms := connect.NewRequest(&v1.MarkRoomsReadRequest{RoomIds: []string{"!b", "!z"}})
	rooms.Header().Set(profileHeader, "Home")
	res, err := c.MarkRoomsRead(ctx, rooms)
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.GetMarked() != 1 || res.Msg.GetSkipped() != 1 {
		t.Errorf("marking !b and !z read: %v, want one marked and one skipped", res.Msg)
	}
	wantB := &v1.Unread{RoomId: "!b"}
	if u := frame(); !proto.Equal(u, wantB) {
		t.Errorf("stream said %v after marking !b read, want %v", u, wantB)
	}

	unreadReq := connect.NewRequest(&v1.CachedUnreadRequest{})
	unreadReq.Header().Set(profileHeader, "Home")
	got, err := c.CachedUnread(ctx, unreadReq)
	if err != nil {
		t.Fatal(err)
	}
	if want := (&v1.CachedUnreadResponse{Unread: []*v1.Unread{wantA, wantB}}); !proto.Equal(got.Msg, want) {
		t.Errorf("CachedUnread %v, want %v", got.Msg, want)
	}

	reads, err := store.Reads(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantReads := []clientstore.Read{
		{Room: "!a", Profile: "Home", Event: "$5", Private: true, Marked: true},
		{Room: "!b", Profile: "Home"},
	}
	if !slices.Equal(reads, wantReads) {
		t.Errorf("kept %v, want %v", reads, wantReads)
	}

	outside := connect.NewRequest(&v1.MarkReadRequest{RoomId: "!z", EventId: "$1"})
	outside.Header().Set(profileHeader, "Home")
	if _, err := c.MarkRead(ctx, outside); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("reading a room outside the profile: %v, want not found", err)
	}
	if _, err := c.MarkRead(ctx, connect.NewRequest(&v1.MarkReadRequest{RoomId: "!a"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a read naming no message: %v, want invalid argument", err)
	}
	if _, err := c.MarkRoomUnread(ctx, connect.NewRequest(&v1.MarkRoomUnreadRequest{RoomId: "!a"})); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Errorf("marking unread offline: %v, want unavailable", err)
	}
}

// TestReadsMadeOfflineGoOutBeforeTheProxyGoesLive starts a proxy over a store holding
// a read made offline, as one restarted offline does: once the bridge has answered
// for liveAfter, the read reaches it while the clients are still held, and a read
// kept as that one went out reaches it too, though the proxy is live by then.
func TestReadsMadeOfflineGoOutBeforeTheProxyGoesLive(t *testing.T) {
	ctx := t.Context()
	store := readsStore(t, []string{"!a"}, &v1.Unread{RoomId: "!a", Notifications: 1, Messages: 1})
	first := clientstore.Read{Room: "!a", Profile: "Home", Event: "$1"}
	if err := store.PutRead(ctx, first); err != nil {
		t.Fatal(err)
	}
	f := newFakeBridge(map[string][]string{"Home": {"!a"}}, "Home")
	f.say("!a", "hello")
	bridge := &readsBridge{BackendServiceHandler: f, unread: map[string]*v1.Unread{"!a": {RoomId: "!a", Notifications: 1, Messages: 1}}}
	_, h := backendv1connect.NewBackendServiceHandler(bridge)
	sp := serveProxyOf(t, serveHandler(t, h), store, filepath.Join(t.TempDir(), "proxy.db"), true)

	var mu sync.Mutex
	var heldAtRead []bool
	bridge.mu.Lock()
	bridge.onRead = func() {
		isHeld, _ := sp.p.state.now()
		mu.Lock()
		defer mu.Unlock()
		heldAtRead = append(heldAtRead, isHeld)
		if len(heldAtRead) == 1 { // a held call keeping a read as this one goes out
			if err := store.PutRead(context.Background(), clientstore.Read{Room: "!a", Profile: "Home", Event: "$2"}); err != nil {
				t.Error(err)
			}
		}
	}
	bridge.mu.Unlock()

	eventually(t, liveAfter+15*time.Second, "both reads sent", func() error {
		if isHeld, _ := sp.p.state.now(); isHeld {
			return errors.New("still held")
		}
		reads, err := store.Reads(ctx)
		if err != nil || len(reads) > 0 {
			return fmt.Errorf("still kept: %v: %w", reads, err)
		}
		return nil
	})
	bridge.mu.Lock()
	sent := bridge.sent
	bridge.mu.Unlock()
	want := []sentRead{{"!a", "$1", "Home", false}, {"!a", "$2", "Home", false}}
	if !slices.Equal(sent, want) {
		t.Errorf("sent %v, want %v", sent, want)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(heldAtRead) == 0 || !heldAtRead[0] {
		t.Errorf("held as each read arrived: %v, want the first read before the proxy went live", heldAtRead)
	}
}
