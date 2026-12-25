package proxy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/clientstore"
)

// Reads made offline (design-desktop-cache.md decision 9): held keeps each in the store
// and shows its room read; the proxy sends them once a bridge answers, before it goes
// live, so a room read offline never shows unread again for a moment. Marking unread
// stays refused offline: a mark is newest-wins, and a late one could undo a newer one.

// readWait is how long the bridge may take over one read sent late.
const readWait = probeWait

// bell wakes those waiting on it each time it rings.
type bell struct {
	mu sync.Mutex
	ch chan struct{}
}

func (b *bell) wait() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ch == nil {
		b.ch = make(chan struct{})
	}
	return b.ch
}

func (b *bell) ring() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ch != nil {
		close(b.ch)
		b.ch = nil
	}
}

func (h *held) MarkRead(ctx context.Context, r *connect.Request[v1.MarkReadRequest]) (*connect.Response[v1.MarkReadResponse], error) {
	if r.Msg.GetEventId() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("kith-proxy: a read names the message it reads through"))
	}
	if err := h.keepRead(ctx, r.Header(), r.Msg.GetRoomId(), r.Msg.GetEventId(), r.Msg.GetPrivate()); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.MarkReadResponse{}), nil
}

// MarkRoomsRead keeps each room read as a whole; a room the profile does not hold is
// skipped.
func (h *held) MarkRoomsRead(ctx context.Context, r *connect.Request[v1.MarkRoomsReadRequest]) (*connect.Response[v1.MarkRoomsReadResponse], error) {
	res := &v1.MarkRoomsReadResponse{}
	for _, room := range r.Msg.GetRoomIds() {
		switch err := h.keepRead(ctx, r.Header(), room, "", r.Msg.GetPrivate()); {
		case err == nil:
			res.Marked++
		case connect.CodeOf(err) == connect.CodeNotFound:
			res.Skipped++
		default:
			return nil, err
		}
	}
	return connect.NewResponse(res), nil
}

// keepRead keeps room read through event ("" for the whole room) in the profile header
// names, with whether the store held it marked unread then.
func (h *held) keepRead(ctx context.Context, header http.Header, room, event string, private bool) error {
	if err := h.admit(ctx, header.Get(profileHeader), room); err != nil {
		return err
	}
	profile, _, err := h.profile(ctx, header.Get(profileHeader))
	if err != nil {
		return err
	}
	kept, _, err := h.keptUnread(ctx, profile)
	if err != nil {
		return connect.NewError(connect.CodeUnavailable, err)
	}
	marked := false
	for _, u := range kept.GetUnread() {
		if u.GetRoomId() == room {
			marked = u.GetMarked()
		}
	}
	read := clientstore.Read{Room: room, Profile: profile, Event: event, Private: private, Marked: marked}
	if err := h.store.PutRead(ctx, read); err != nil {
		return connect.NewError(connect.CodeUnavailable, err)
	}
	h.kept.ring()
	return nil
}

// keptUnread is profile's CachedUnread answer as the bridge last gave it; ok is false,
// and the answer empty, when none is kept.
func (h *held) keptUnread(ctx context.Context, profile string) (res *v1.CachedUnreadResponse, ok bool, err error) {
	key, err := requestKey(&v1.CachedUnreadRequest{})
	if err != nil {
		return nil, false, err
	}
	res = &v1.CachedUnreadResponse{}
	b, ok, err := h.store.Answer(ctx, "CachedUnread", profile, key)
	if err != nil || !ok {
		return res, false, err
	}
	if err := proto.Unmarshal(b, res); err != nil {
		return nil, false, fmt.Errorf("kith-proxy: a kept answer: %w", err)
	}
	return res, true, nil
}

// unread is profile's kept CachedUnread answer with each read kept since shown, and
// those reads by room; ok is false when no answer is kept.
func (h *held) unread(ctx context.Context, profile string) (res *v1.CachedUnreadResponse, shown map[string]clientstore.Read, ok bool, err error) {
	if res, ok, err = h.keptUnread(ctx, profile); err != nil || !ok {
		return nil, nil, false, err
	}
	reads, err := h.store.Reads(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	byRoom := make(map[string]clientstore.Read, len(reads))
	for _, r := range reads {
		byRoom[r.Room] = r
	}
	shown = map[string]clientstore.Read{}
	for _, u := range res.GetUnread() {
		if r, ok := byRoom[u.GetRoomId()]; ok {
			readThrough(u, r)
			shown[r.Room] = r
		}
	}
	return res, shown, true, nil
}

// readThrough shows u read as r reads it: the main timeline through its message, or the
// whole room with its threads.
func readThrough(u *v1.Unread, r clientstore.Read) {
	u.Notifications, u.Highlights, u.Messages, u.Mentions, u.Marked = 0, 0, 0, 0, false
	if r.Event == "" {
		u.Threads = nil
		return
	}
	u.ReadEvent = r.Event
}

func (h *held) CachedUnread(ctx context.Context, r *connect.Request[v1.CachedUnreadRequest]) (*connect.Response[v1.CachedUnreadResponse], error) {
	profile, _, err := h.profile(ctx, r.Header().Get(profileHeader))
	if err != nil {
		return nil, err
	}
	res, _, ok, err := h.unread(ctx, profile)
	if err != nil || !ok {
		return nil, connect.NewError(connect.CodeUnavailable, errors.Join(errOffline, err))
	}
	return connect.NewResponse(res), nil
}

// UnreadStream says each room read here while the stream is open, as the bridge's says
// a read; nothing else changes while the bridge is out of reach.
func (h *held) UnreadStream(ctx context.Context, r *connect.Request[v1.UnreadStreamRequest], st *connect.ServerStream[v1.UnreadStreamResponse]) error {
	profile, _, err := h.profile(ctx, r.Header().Get(profileHeader))
	if err != nil {
		return err
	}
	said := map[string]clientstore.Read{} // the reads kept before the stream opened are in the answer
	if reads, err := h.store.Reads(ctx); err == nil {
		for _, r := range reads {
			said[r.Room] = r
		}
	}
	// Opened only once said is taken: a read kept after the client sees the stream open is told.
	if err := st.Send(nil); err != nil {
		return fmt.Errorf("kith-proxy: open a stream: %w", err)
	}
	for {
		wake := h.kept.wait()
		if res, shown, ok, err := h.unread(ctx, profile); err == nil && ok {
			for _, u := range res.GetUnread() {
				r, read := shown[u.GetRoomId()]
				if !read || said[r.Room] == r {
					continue
				}
				if err := st.Send(&v1.UnreadStreamResponse{Unread: u}); err != nil {
					return fmt.Errorf("kith-proxy: say a read: %w", err)
				}
				said[r.Room] = r
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-wake:
		}
	}
}

// sendReads sends the reads kept while no bridge answered, each to the bridge its
// room's account is served from. A read is first checked against what that bridge
// holds now, so a late one undoes nothing done elsewhere meanwhile: a room marked
// unread there since stays marked (the mark is newer), and a room it holds read at or
// past this read gets no receipt again (none behind the network's). A read the bridge
// refuses is dropped; one it does not answer is kept for the next time, and ends the
// round.
func (p *proxy) sendReads(ctx context.Context) {
	reads, err := p.store.Reads(ctx)
	if err != nil {
		p.log.Warn("the reads made offline", "err", err)
		return
	}
	nows := map[nowKey]map[string]*v1.Unread{}
	for _, r := range reads {
		err := p.sendRead(ctx, r, nows)
		if code := connect.CodeOf(err); code == connect.CodeUnavailable || code == connect.CodeDeadlineExceeded ||
			code == connect.CodeCanceled || ctx.Err() != nil {
			p.log.Info("a read made offline waits for the bridge", "room", r.Room, "err", err)
			return
		}
		if err != nil {
			p.log.Warn("the bridge refused a read made offline: it is dropped", "room", r.Room, "err", err)
		}
		if err := p.store.DropRead(ctx, r); err != nil {
			p.log.Warn("forgetting a read made offline", "room", r.Room, "err", err)
		}
	}
}

// nowKey is a bridge and a profile, whose unread state sendReads asks once a round.
type nowKey struct {
	bridge  int
	profile string
}

// errNotHeld is a read of a room its profile no longer holds on the bridge.
var errNotHeld = errors.New("kith-proxy: the profile holds the room no more")

// sendRead sends r unless the bridge's unread state now says it must not: nil when
// sent or not needed.
func (p *proxy) sendRead(ctx context.Context, r clientstore.Read, nows map[nowKey]map[string]*v1.Unread) error {
	b := p.routes.bridgeFor(ownerOf(r.Room))
	c := p.routes.bridges[b].client
	k := nowKey{b, r.Profile}
	if nows[k] == nil {
		now, err := unreadAt(ctx, c, r.Profile)
		if err != nil {
			return err
		}
		nows[k] = now
	}
	u, ok := nows[k][r.Room]
	switch {
	case !ok:
		return errNotHeld
	case u.GetMarked() && !r.Marked:
		return nil // marked unread elsewhere since this read: the newer mark stands
	}
	if past, err := p.readPast(ctx, u, r); err != nil || past {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, readWait)
	defer cancel()
	var err error
	if r.Event == "" {
		req := connect.NewRequest(&v1.MarkRoomsReadRequest{RoomIds: []string{r.Room}, Private: r.Private})
		req.Header().Set(profileHeader, r.Profile)
		var res *connect.Response[v1.MarkRoomsReadResponse]
		if res, err = c.MarkRoomsRead(ctx, req); err == nil && res.Msg.GetFailed() > 0 {
			err = errors.New(res.Msg.GetFirstError())
		}
	} else {
		req := connect.NewRequest(&v1.MarkReadRequest{RoomId: r.Room, EventId: r.Event, Private: r.Private})
		req.Header().Set(profileHeader, r.Profile)
		_, err = c.MarkRead(ctx, req)
	}
	if err != nil {
		return fmt.Errorf("kith-proxy: send a read made offline: %w", err)
	}
	return nil
}

// unreadAt is the unread state of profile's rooms on the bridge c, by room.
func unreadAt(ctx context.Context, c backendv1connect.BackendServiceClient, profile string) (map[string]*v1.Unread, error) {
	ctx, cancel := context.WithTimeout(ctx, readWait)
	defer cancel()
	req := connect.NewRequest(&v1.CachedUnreadRequest{})
	req.Header().Set(profileHeader, profile)
	res, err := c.CachedUnread(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("kith-proxy: how the bridge holds the rooms read: %w", err)
	}
	now := make(map[string]*v1.Unread, len(res.Msg.GetUnread()))
	for _, u := range res.Msg.GetUnread() {
		now[u.GetRoomId()] = u
	}
	return now, nil
}

// readPast reports whether the bridge holds r's room read at least as far as r reads
// it: nothing unread, or (r naming its message) read through it or a newer one. A room
// still marked unread is not: the read takes the mark away.
func (p *proxy) readPast(ctx context.Context, u *v1.Unread, r clientstore.Read) (bool, error) {
	if u.GetMarked() {
		return false, nil
	}
	if u.GetNotifications() == 0 && u.GetMessages() == 0 && (r.Event != "" || len(u.GetThreads()) == 0) {
		return true, nil
	}
	if r.Event == "" || u.GetReadEvent() == "" {
		return false, nil
	}
	past, err := p.store.AtOrAfter(ctx, r.Room, u.GetReadEvent(), r.Event)
	if err != nil {
		return false, connect.NewError(connect.CodeUnavailable, err)
	}
	return past, nil
}
