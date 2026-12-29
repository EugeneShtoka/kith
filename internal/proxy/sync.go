package proxy

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/clientstore"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// profileHeader names the profile a call is asked in (kithd's profileGate).
const profileHeader = "Kith-Profile"

const (
	// messagesStream, then "/" and a bridge's ID, is the store's position in that
	// bridge's Messages stream, asked in no profile, so it carries every room this
	// device may read; alone, the one bridge's before the proxy followed several.
	messagesStream = "messages"
	// profilesKey keeps the bridge's profiles, in its config's order, as JSON.
	profilesKey = "profiles"
)

// refreshAfter is how long a profile's answers wait after the frame that dirtied them,
// so a burst of frames is read once.
const refreshAfter = 3 * time.Second

// retryAfter is how long a stream that ended waits before it is opened again.
const retryAfter = 2 * time.Second

// msg is a generated message type and its pointer.
type msg[T any] interface {
	*T
	proto.Message
}

// keptCall is a call whose answer the store keeps per profile: asked with an empty
// request, as every client asks it.
type keptCall struct {
	method string
	fetch  func(ctx context.Context, profile string) ([]byte, error)
}

// keep is call as a keptCall named method.
func keep[Q, R any, PQ msg[Q], PR msg[R]](method string, call func(context.Context, *connect.Request[Q]) (*connect.Response[R], error)) keptCall {
	return keptCall{method: method, fetch: func(ctx context.Context, profile string) ([]byte, error) {
		req := connect.NewRequest(new(Q))
		req.Header().Set(profileHeader, profile)
		res, err := call(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", method, err)
		}
		b, err := proto.Marshal(PR(res.Msg))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", method, err)
		}
		return b, nil
	}}
}

// requestKey is how the store keys a request: its deterministic encoding, in hex.
func requestKey(m proto.Message) (string, error) {
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("encode the request: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// emptyKey is the key of every keptCall's request.
const emptyKey = ""

// syncer keeps the store current with the bridges while one is reachable: each
// bridge's Messages stream into the store's rows, for the accounts served from it;
// each profile's kept answers, merged as a client is answered live, read again on each
// frame that may change them; and each room's history filled newest first from the
// bridge its account is served from.
type syncer struct {
	store  *clientstore.Store
	routes *routes
	merged *merged
	log    *slog.Logger

	mu    sync.Mutex
	dirty map[string]bool
	wake  chan struct{}
	// asked is the rooms no profile held when a message came for them, whose profiles'
	// rooms were read again then.
	asked map[string]bool
}

func newSyncer(store *clientstore.Store, rt *routes, log *slog.Logger) *syncer {
	return &syncer{
		store: store, routes: rt, merged: &merged{routes: rt}, log: log,
		dirty: map[string]bool{}, wake: make(chan struct{}, 1), asked: map[string]bool{},
	}
}

// primary is the client of the bridge asked what names no account.
func (s *syncer) primary() backendv1connect.BackendServiceClient {
	return s.routes.bridges[s.routes.primary()].client
}

// of is the client of the bridge room's account is served from.
func (s *syncer) of(room string) backendv1connect.BackendServiceClient {
	return s.routes.bridges[s.routes.bridgeFor(ownerOf(room))].client
}

// atPrimary is call asked of the primary bridge.
func atPrimary[Q, R any](s *syncer, call clientCall[Q, R]) func(context.Context, *connect.Request[Q]) (*connect.Response[R], error) {
	return func(ctx context.Context, r *connect.Request[Q]) (*connect.Response[R], error) {
		return call(s.primary(), ctx, r)
	}
}

// calls is every keptCall.
func (s *syncer) calls() []keptCall {
	m := s.merged
	return []keptCall{
		keep("Rooms", m.Rooms), keep("Spaces", m.Spaces), keep("Rail", m.Rail),
		keep("CachedUnread", m.CachedUnread), keep("LastMessages", m.LastMessages),
		keep("CachedInvites", m.CachedInvites), keep("Drafts", m.Drafts), keep("Selves", m.Selves),
		keep("GetConfig", atPrimary(s, backendv1connect.BackendServiceClient.GetConfig)),
		keep("ThemeFiles", atPrimary(s, backendv1connect.BackendServiceClient.ThemeFiles)),
		keep("ConfigSettings", atPrimary(s, backendv1connect.BackendServiceClient.ConfigSettings)),
		keep("Accounts", m.Accounts), keep("Identities", m.Identities),
		keep("TagVerdicts", atPrimary(s, backendv1connect.BackendServiceClient.TagVerdicts)),
		keep("PersonVerdicts", atPrimary(s, backendv1connect.BackendServiceClient.PersonVerdicts)),
		keep("Status", m.Status), keep("Starred", m.Starred),
		keep("HiddenSenders", atPrimary(s, backendv1connect.BackendServiceClient.HiddenSenders)),
	}
}

// run keeps the store current until ctx ends: the profiles the bridge's config names,
// each one's answers, its streams, and the fill. A config naming other profiles starts
// it over.
func (s *syncer) run(ctx context.Context) {
	for ctx.Err() == nil {
		profiles, err := s.profiles(ctx)
		if err != nil {
			s.log.Debug("reading the bridge's profiles", "err", err)
			sleep(ctx, retryAfter)
			continue
		}
		s.runProfiles(ctx, profiles)
	}
}

// profiles is the bridge's profiles as its config names them now, kept in the store.
func (s *syncer) profiles(ctx context.Context) ([]string, error) {
	res, err := s.primary().GetConfig(ctx, connect.NewRequest(&v1.GetConfigRequest{}))
	if err != nil {
		return nil, fmt.Errorf("GetConfig: %w", err)
	}
	names, err := profileNames(res.Msg.GetConfig())
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(names)
	if err != nil {
		return nil, fmt.Errorf("encode the profiles: %w", err)
	}
	if err := s.store.PutMeta(ctx, profilesKey, string(b)); err != nil {
		return nil, err
	}
	return names, nil
}

// profileNames is the profiles a bridge's config names, in its order.
func profileNames(text string) ([]string, error) {
	cfg, err := config.Decode(text)
	if err != nil {
		return nil, fmt.Errorf("the bridge's config: %w", err)
	}
	profiles, err := setup.Profiles(cfg)
	if err != nil {
		return nil, fmt.Errorf("the bridge's profiles: %w", err)
	}
	names := make([]string, len(profiles))
	for i, p := range profiles {
		names[i] = p.Name
	}
	return names, nil
}

// runProfiles keeps the store current for profiles until ctx ends or the config names
// others.
func (s *syncer) runProfiles(ctx context.Context, profiles []string) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	for i := range s.routes.bridges {
		at := func(stream func(context.Context, string, int) error) func(context.Context, string) error {
			return func(ctx context.Context, p string) error { return stream(ctx, p, i) }
		}
		for _, p := range profiles {
			s.markDirty(p)
			wg.Go(func() { s.follow(ctx, p, at(s.changed)) })
			wg.Go(func() { s.follow(ctx, p, at(s.unread)) })
			wg.Go(func() { s.follow(ctx, p, at(s.invites)) })
		}
		wg.Go(func() { s.follow(ctx, "", at(s.messages)) })
		wg.Go(func() { s.follow(ctx, "", at(s.reactions)) })
	}
	wg.Go(func() { s.refresh(ctx, profiles) })
	wg.Go(func() { s.fill(ctx) })
	wg.Go(func() { s.previews(ctx) })
	wg.Go(func() {
		if err := s.configChanged(ctx, profiles); err == nil {
			cancel() // the profiles changed: start over with the new ones
		}
	})
	wg.Wait()
}

// follow runs stream in profile until ctx ends, opening it again each time it ends.
// A stream says only what changes once it is open, so each opening has profile's
// answers read again: what changed while it was closed is in them.
func (s *syncer) follow(ctx context.Context, profile string, stream func(context.Context, string) error) {
	for ctx.Err() == nil {
		if profile != "" {
			s.markDirty(profile)
		}
		if err := stream(ctx, profile); err != nil && ctx.Err() == nil {
			s.log.Debug("a stream from the bridge ended", "profile", profile, "err", err)
		}
		sleep(ctx, retryAfter)
	}
}

// markDirty has profile's answers read again soon.
func (s *syncer) markDirty(profiles ...string) {
	s.mu.Lock()
	for _, p := range profiles {
		s.dirty[p] = true
	}
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// refresh reads the dirty profiles' answers again, refreshAfter after they were
// dirtied, until ctx ends.
func (s *syncer) refresh(ctx context.Context, profiles []string) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		}
		sleep(ctx, refreshAfter)
		s.mu.Lock()
		dirty := s.dirty
		s.dirty = map[string]bool{}
		s.mu.Unlock()
		for _, p := range profiles {
			if dirty[p] {
				if err := s.read(ctx, p); err != nil && ctx.Err() == nil {
					s.log.Debug("reading a profile's answers", "profile", p, "err", err)
					s.markDirty(p)
					sleep(ctx, retryAfter)
				}
			}
		}
		if err := s.keepIcons(ctx, profiles); err != nil && ctx.Err() == nil {
			s.log.Debug("keeping the rails' icons", "err", err)
		}
	}
}

// read keeps each keptCall's answer in profile, and its room set as Rooms names it.
// One failing leaves the others kept and the profile dirty.
func (s *syncer) read(ctx context.Context, profile string) error {
	var errs []error
	for _, call := range s.calls() {
		b, err := call.fetch(ctx, profile)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if call.method == "Rooms" {
			var rooms v1.RoomsResponse
			if err := proto.Unmarshal(b, &rooms); err != nil {
				errs = append(errs, fmt.Errorf("Rooms: %w", err))
				continue
			}
			if err := s.keepRooms(ctx, profile, &rooms); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if err := s.store.PutAnswer(ctx, call.method, profile, emptyKey, b); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// messages writes bridge b's Messages stream into the store from where it stood with
// b, the messages of the accounts served from b; of the rest only where it stands. An
// account moved to b has it resumed from when its last bridge was last heard holding
// it (design-failover.md, step 3), so what that bridge missed comes from b. A stream
// that cannot resume (read_again) has every room filled again and every profile's
// answers read again.
func (s *syncer) messages(ctx context.Context, _ string, b int) error {
	stream := messagesStream + "/" + s.routes.bridges[b].conf.ID
	req, resume, kick, err := s.resumeFrom(ctx, b, stream)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-kick:
			cancel()
		case <-ctx.Done():
		}
	}()
	st, err := s.routes.bridges[b].client.Messages(ctx, connect.NewRequest(req))
	if err != nil {
		s.routes.again(b, resume)
		return fmt.Errorf("Messages: %w", err)
	}
	defer func() { _ = st.Close() }()
	heard := false
	for st.Receive() {
		heard = true
		if err := s.keepFrame(ctx, b, stream, st.Msg()); err != nil {
			return err
		}
	}
	if !heard {
		s.routes.again(b, resume)
	}
	return fmt.Errorf("Messages: %w", st.Err())
}

// resumeFrom is where bridge b's stream, kept as stream, resumes: from the time an
// account moved to b was last heard at its last bridge (resume, which the stream
// failing before its first frame asks for again), else where it stood with b, else
// from when the store last heard any bridge; and a channel closed when an account
// moves to b.
func (s *syncer) resumeFrom(ctx context.Context, b int, stream string) (req *v1.MessagesRequest, resume time.Time, kick <-chan struct{}, err error) {
	epoch, change, err := s.store.Position(ctx, stream)
	if err == nil && epoch == "" && b == 0 {
		// Where the one bridge's stream stood before there were several.
		epoch, change, err = s.store.Position(ctx, messagesStream)
	}
	if err != nil {
		return nil, time.Time{}, nil, err
	}
	resume, kick = s.routes.replay(b)
	req = &v1.MessagesRequest{SinceEpoch: epoch, SinceChange: change}
	switch {
	case !resume.IsZero():
		req = &v1.MessagesRequest{SinceUnixMs: resume.UnixMilli()}
	case epoch == "":
		if v, merr := s.store.Meta(ctx, heardKey); merr == nil && v != "" {
			if t, perr := time.Parse(time.RFC3339Nano, v); perr == nil {
				req.SinceUnixMs = t.UnixMilli()
			}
		}
	}
	return req, resume, kick, nil
}

// keepFrame writes a frame of bridge b's stream into the store: its message when its
// account is served from b, and where the stream stands.
func (s *syncer) keepFrame(ctx context.Context, b int, stream string, m *v1.MessagesResponse) error {
	if m.GetReadAgain() {
		// What the stream skipped may have moved any answer, not only the rooms'.
		if err := s.store.Unfill(ctx); err != nil {
			return err
		}
		s.markDirtyAll(ctx)
	}
	var rows []clientstore.Message
	room := ""
	if msg := m.GetMessage(); msg != nil && s.routes.serves(ownerOf(msg.GetRoomId()), b) {
		bytes, err := proto.Marshal(msg)
		if err != nil {
			return fmt.Errorf("encode a message: %w", err)
		}
		room = msg.GetRoomId()
		rows = []clientstore.Message{rowOf(msg, bytes)}
		s.knowRoom(ctx, room)
	}
	if err := s.store.PutStream(ctx, room, rows, stream, m.GetEpoch(), m.GetChange()); err != nil {
		return err
	}
	if room != "" {
		s.markDirtyAll(ctx)
	}
	return nil
}

// knowRoom has the profiles' rooms read again before the first message of a room none
// of them holds is written: a client's stream in a profile carries only the rooms its
// set holds, and would pass over the message for good.
func (s *syncer) knowRoom(ctx context.Context, room string) {
	s.mu.Lock()
	asked := s.asked[room]
	s.asked[room] = true
	s.mu.Unlock()
	if asked {
		return
	}
	if known, err := s.store.Known(ctx, room); err != nil || known {
		return
	}
	names, err := s.knownProfiles(ctx)
	if err != nil {
		return
	}
	for _, p := range names {
		if err := s.readRooms(ctx, p); err != nil {
			s.log.Debug("reading a profile's rooms for a new room", "profile", p, "err", err)
		}
	}
}

// readRooms keeps profile's rooms and its room set.
func (s *syncer) readRooms(ctx context.Context, profile string) error {
	req := connect.NewRequest(&v1.RoomsRequest{})
	req.Header().Set(profileHeader, profile)
	res, err := s.merged.Rooms(ctx, req)
	if err != nil {
		return err
	}
	b, err := proto.Marshal(res.Msg)
	if err != nil {
		return fmt.Errorf("Rooms: %w", err)
	}
	if err := s.keepRooms(ctx, profile, res.Msg); err != nil {
		return err
	}
	return s.store.PutAnswer(ctx, "Rooms", profile, emptyKey, b)
}

// keepRooms makes rooms profile's set.
func (s *syncer) keepRooms(ctx context.Context, profile string, rooms *v1.RoomsResponse) error {
	ids := make([]string, 0, len(rooms.GetRooms()))
	for _, r := range rooms.GetRooms() {
		ids = append(ids, r.GetId())
	}
	return s.store.SetRooms(ctx, profile, ids)
}

// markDirtyAll dirties every profile the store knows: a message moves unread counts
// and last messages wherever its room is.
func (s *syncer) markDirtyAll(ctx context.Context) {
	names, err := s.knownProfiles(ctx)
	if err != nil {
		return
	}
	s.markDirty(names...)
}

func (s *syncer) knownProfiles(ctx context.Context) ([]string, error) {
	return knownProfiles(ctx, s.store)
}

// knownProfiles is the profiles the store last read from the bridge's config.
func knownProfiles(ctx context.Context, store *clientstore.Store) ([]string, error) {
	text, err := store.Meta(ctx, profilesKey)
	if err != nil || text == "" {
		return nil, err
	}
	var names []string
	if err := json.Unmarshal([]byte(text), &names); err != nil {
		return nil, fmt.Errorf("the profiles kept: %w", err)
	}
	return names, nil
}

// changed dirties profile on each frame of its Changed stream; names changing has
// every room filled again, its messages carrying names.
func (s *syncer) changed(ctx context.Context, profile string, b int) error {
	req := connect.NewRequest(&v1.ChangedRequest{})
	req.Header().Set(profileHeader, profile)
	st, err := s.routes.bridges[b].client.Changed(ctx, req)
	if err != nil {
		return fmt.Errorf("Changed: %w", err)
	}
	defer func() { _ = st.Close() }()
	for st.Receive() {
		if st.Msg().GetChange() == v1.Change_CHANGE_NAMES {
			if err := s.store.Unfill(ctx); err != nil {
				return err
			}
		}
		s.markDirty(profile)
	}
	return fmt.Errorf("Changed: %w", st.Err())
}

// unread dirties profile on each frame of its UnreadStream.
func (s *syncer) unread(ctx context.Context, profile string, b int) error {
	req := connect.NewRequest(&v1.UnreadStreamRequest{})
	req.Header().Set(profileHeader, profile)
	st, err := s.routes.bridges[b].client.UnreadStream(ctx, req)
	if err != nil {
		return fmt.Errorf("UnreadStream: %w", err)
	}
	defer func() { _ = st.Close() }()
	for st.Receive() {
		s.markDirty(profile)
	}
	return fmt.Errorf("UnreadStream: %w", st.Err())
}

// invites dirties profile on each frame of its Invites stream.
func (s *syncer) invites(ctx context.Context, profile string, b int) error {
	req := connect.NewRequest(&v1.InvitesRequest{})
	req.Header().Set(profileHeader, profile)
	st, err := s.routes.bridges[b].client.Invites(ctx, req)
	if err != nil {
		return fmt.Errorf("Invites: %w", err)
	}
	defer func() { _ = st.Close() }()
	for st.Receive() {
		s.markDirty(profile)
	}
	return fmt.Errorf("Invites: %w", st.Err())
}

// reactions reads a room's reactions again on each of bridge b's frames naming a room
// whose account is served from b.
//
// shortcut: a reaction made while this stream was closed is read only at the room's
// next fill; read the held rooms' reactions again at each opening if that shows.
func (s *syncer) reactions(ctx context.Context, _ string, b int) error {
	st, err := s.routes.bridges[b].client.Reactions(ctx, connect.NewRequest(&v1.ReactionsRequest{}))
	if err != nil {
		return fmt.Errorf("Reactions: %w", err)
	}
	defer func() { _ = st.Close() }()
	for st.Receive() {
		if room := st.Msg().GetUpdate().GetReaction().GetRoomId(); room != "" && s.routes.serves(ownerOf(room), b) {
			if err := s.keepRoom(ctx, room, roomCalls[:1]); err != nil {
				s.log.Debug("reading a room's reactions", "room", room, "err", err)
			}
		}
	}
	return fmt.Errorf("Reactions: %w", st.Err())
}

// configChanged returns nil when the bridge's config names other profiles than
// profiles, and an error when its stream ends first.
func (s *syncer) configChanged(ctx context.Context, profiles []string) error {
	st, err := s.primary().ConfigChanged(ctx, connect.NewRequest(&v1.ConfigChangedRequest{}))
	if err != nil {
		return fmt.Errorf("ConfigChanged: %w", err)
	}
	defer func() { _ = st.Close() }()
	for st.Receive() {
		names, err := profileNames(st.Msg().GetConfig())
		if err != nil {
			continue
		}
		if !slices.Equal(names, profiles) {
			return nil
		}
		s.markDirty(profiles...)
	}
	return fmt.Errorf("ConfigChanged: %w", st.Err())
}

// roomCalls are the answers the store keeps about each room, whichever profile asks.
var roomCalls = []string{"CachedReactions", "SenderSlots", "SenderPictures"}

// olderPage is how many messages a page of a room's older history asks for.
const olderPage = 500

// fill fills the rooms' history a page at a time until ctx ends, trimming the store to
// its bound after each, and looks again a while after there is none left or a page
// fails.
func (s *syncer) fill(ctx context.Context) {
	for ctx.Err() == nil {
		more, err := s.fillPage(ctx)
		if err == nil && more {
			err = s.store.Trim(ctx)
		}
		if err != nil {
			s.log.Debug("filling the rooms' history", "err", err)
		}
		if err != nil || !more {
			sleep(ctx, retryAfter)
		}
	}
}

// fillPage fills one page: the newest page of the room with the newest message whose
// newest page is not held, so every room opens early in a first fill; else the next
// older page of the room with the newest message whose history is held only part of
// the way back. False when there is none.
func (s *syncer) fillPage(ctx context.Context) (bool, error) {
	rooms, err := s.store.Unfilled(ctx)
	if err != nil {
		return false, err
	}
	if len(rooms) > 0 {
		return true, s.fillRoom(ctx, rooms[0])
	}
	room, back, ok, err := s.store.Behind(ctx)
	if err != nil || !ok {
		return false, err
	}
	return true, s.fillBack(ctx, room, back)
}

// fillRoom keeps room's newest history as the bridge's cache holds it, and its other
// answers.
func (s *syncer) fillRoom(ctx context.Context, room string) error {
	asked, err := s.store.Ask(ctx)
	if err != nil {
		return err
	}
	res, err := s.of(room).CachedTimeline(ctx, connect.NewRequest(&v1.CachedTimelineRequest{RoomId: room}))
	if err != nil {
		return fmt.Errorf("CachedTimeline: %w", err)
	}
	rows, err := rowsOf(res.Msg.GetMessages(), "")
	if err != nil {
		return err
	}
	if err := s.keepRoom(ctx, room, roomCalls); err != nil {
		return err
	}
	// A newest page short of kithd's is all the bridge's cache holds of the room.
	return s.store.PutPage(ctx, room, rows, asked, len(rows) < timelineLimit)
}

// fillBack keeps the page of room's history before back as the bridge's cache holds it.
func (s *syncer) fillBack(ctx context.Context, room, back string) error {
	asked, err := s.store.Ask(ctx)
	if err != nil {
		return err
	}
	res, err := s.of(room).MessagesAround(ctx, connect.NewRequest(&v1.MessagesAroundRequest{
		RoomId: room, EventId: back, Before: olderPage,
	}))
	if err != nil {
		return fmt.Errorf("MessagesAround: %w", err)
	}
	// The answer ends with back itself; none at all is a bridge that holds it no more,
	// trimmed with all before it, or the room merged into another: either way a page
	// short of full is the end of what it holds.
	rows, err := rowsOf(res.Msg.GetMessages(), back)
	if err != nil {
		return err
	}
	return s.store.PutPage(ctx, room, rows, asked, len(rows) < olderPage)
}

// rowsOf is msgs as the store keeps them, less the message skip.
func rowsOf(msgs []*v1.Message, skip string) ([]clientstore.Message, error) {
	rows := make([]clientstore.Message, 0, len(msgs))
	for _, m := range msgs {
		if m.GetId() == skip {
			continue
		}
		b, err := proto.Marshal(m)
		if err != nil {
			return nil, fmt.Errorf("encode a message: %w", err)
		}
		rows = append(rows, rowOf(m, b))
	}
	return rows, nil
}

// rowOf is m, encoded as b, as the store keeps it: with what search reads of it, and
// the picture it carries.
func rowOf(m *v1.Message, b []byte) clientstore.Message {
	return clientstore.Message{Event: m.GetId(), At: m.GetTimestamp().AsTime(), Order: m.GetSeq(), Message: b,
		Image: imageOf(m),
		Searched: clientstore.Searched{
			Body: m.GetBody(), Sender: m.GetSender(), SenderName: m.GetSenderName(),
			Mentioned: m.GetMentioned(), File: m.GetMedia() != nil, Redacted: m.GetRedacted(),
		}}
}

// keepRoom keeps the answers named methods (of roomCalls) give about room.
func (s *syncer) keepRoom(ctx context.Context, room string, methods []string) error {
	for _, method := range methods {
		var res proto.Message
		var err error
		switch method {
		case "CachedReactions":
			var r *connect.Response[v1.CachedReactionsResponse]
			r, err = s.of(room).CachedReactions(ctx, connect.NewRequest(&v1.CachedReactionsRequest{RoomId: room}))
			if err == nil {
				res = r.Msg
			}
		case "SenderSlots":
			var r *connect.Response[v1.SenderSlotsResponse]
			r, err = s.of(room).SenderSlots(ctx, connect.NewRequest(&v1.SenderSlotsRequest{RoomId: room}))
			if err == nil {
				res = r.Msg
			}
		case "SenderPictures":
			var r *connect.Response[v1.SenderPicturesResponse]
			r, err = s.of(room).SenderPictures(ctx, connect.NewRequest(&v1.SenderPicturesRequest{RoomId: room}))
			if err == nil {
				res = r.Msg
			}
		}
		if err != nil {
			return fmt.Errorf("%s: %w", method, err)
		}
		b, err := proto.Marshal(res)
		if err != nil {
			return fmt.Errorf("%s: %w", method, err)
		}
		if err := s.store.PutRoomAnswer(ctx, method, room, b); err != nil {
			return err
		}
	}
	return nil
}

// sleep waits d, or until ctx ends.
func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
