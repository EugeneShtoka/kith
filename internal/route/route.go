// Package route serves the chat networks as one: a room call goes to that room's
// adapter, a list joins every adapter's, and a stream merges their events. Matrix is
// optional; it alone has spaces, membership, threads, verification and key backup.
package route

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/EugeneShtoka/kith/internal/api"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// Adapter is one chat network: it runs, streams events and knows who the person is on
// it. Everything else is an optional capability; a room's network lacking one refuses
// with api.ErrNotOnNetwork. Cache-only answers are internal/local's.
type Adapter interface {
	// Start connects and runs until ctx ends or Stop is called. It blocks.
	Start(ctx context.Context) error
	Stop()
	Messages() <-chan domain.Message
	Activity() <-chan domain.Activity
	Unread() <-chan domain.Unread
	Reactions() <-chan domain.ReactionUpdate
	// Me is every ID on the network that is this person; a network may know none
	// before a session.
	Me() []string
}

// The capabilities an adapter may have.
type (
	// Session is a network that exists before it is usable: until LoggedIn turns true
	// (once, before anything reaches it), the router treats it as off, except for the
	// lists its cache answers (cached), which it serves logged in or not.
	Session interface{ LoggedIn() bool }
	// Resync refills an emptied cache from the start.
	Resync interface {
		RewindSync(ctx context.Context) error
	}
	// RoomLister is a network's rooms and their unread state.
	RoomLister interface {
		Rooms(ctx context.Context) ([]domain.Room, error)
		RefreshRooms(ctx context.Context) ([]domain.Room, error)
		CachedUnread(ctx context.Context) ([]domain.Unread, error)
	}
	// Recounter counts rooms' unread again from the cache and streams them, for when
	// the cache counts them differently (who is hidden changed).
	Recounter interface {
		RecountUnread(ctx context.Context, rooms []domain.RoomID)
	}
	// Homes is the space a room names as its parent.
	Homes interface {
		CanonicalParent(ctx context.Context, roomID domain.RoomID) (domain.SpaceID, error)
	}
	// ReadState is read positions and the marked-unread flag.
	ReadState interface {
		MarkRead(ctx context.Context, roomID domain.RoomID, eventID domain.EventID, private bool) error
		MarkRoomsRead(ctx context.Context, roomIDs []domain.RoomID, private bool) (domain.ReadResult, error)
		MarkRoomUnread(ctx context.Context, roomID domain.RoomID, unread bool) error
	}
	// Leaver is a network whose rooms can be left (or an invitation to one declined).
	Leaver interface {
		LeaveRoom(ctx context.Context, roomID domain.RoomID) error
	}
	// ChatDeleter is a network whose private chats are deleted, not left (Telegram's).
	ChatDeleter interface {
		DeleteChat(ctx context.Context, roomID domain.RoomID, forEveryone bool) error
	}
	// SignOuter is a network whose accounts can be signed out from kith.
	SignOuter interface {
		SignOut(ctx context.Context, space domain.SpaceID, forget bool) error
	}
	// Archiver is a network with an archive of its own (Telegram's Archived folder,
	// WhatsApp's archived chats).
	Archiver interface {
		SetArchived(ctx context.Context, roomID domain.RoomID, archived bool) error
	}
	// Merger is a network whose rooms can be found to be one chat (WhatsApp's by a LID,
	// then by the number): it merges a room another bridge merged (domain.RoomMerge).
	Merger interface {
		MergeRoom(ctx context.Context, from, into domain.RoomID) error
	}
	// Groupings is a network whose people group their chats themselves (Telegram's
	// folders), copied into tags when asked.
	Groupings interface {
		// Groupings is one account's current groupings and the rooms it sees (what a copy
		// may change in a tag).
		Groupings(ctx context.Context, account string) (domain.RoomOwner, []domain.Grouping, error)
	}
	// Stars is bookmarks.
	Stars interface {
		StarMessage(ctx context.Context, roomID domain.RoomID, eventID domain.EventID, starred bool) error
	}
	// Blocker is a network with its own server-side block list (WhatsApp, Telegram,
	// Meta's family). The homeserver stops delivering a blocked user's messages,
	// calls and presence. Matrix uses m.ignored_user_list separately (see
	// api.Backend.Ignore). Blocked is pulled on connect and after a BlocklistChange
	// event; the local mirror follows the server, never the other way around.
	Blocker interface {
		BlockPerson(ctx context.Context, userID string) error
		UnblockPerson(ctx context.Context, userID string) error
		// Blocked lists the user IDs this account currently has blocked on the
		// network, server copy.
		Blocked(ctx context.Context) ([]string, error)
	}
	// TagMoves is filters' moves into tags, and releases from them: of rooms, and of
	// the people whose IDs are the network's, for a network that keeps them itself
	// (Matrix, in account data). Every other network's are the router's VerdictStore's.
	TagMoves interface {
		MarkTag(ctx context.Context, verdict domain.TagVerdict) error
		MarkPerson(ctx context.Context, verdict domain.PersonVerdict) error
		RetagVerdicts(ctx context.Context, from, to string) error
	}
	// History is a room's past: pages, one message, a message's versions.
	History interface {
		Timeline(ctx context.Context, roomID domain.RoomID, from string, limit int) (domain.TimelinePage, error)
		FetchEvent(ctx context.Context, roomID domain.RoomID, eventID domain.EventID) (domain.Message, error)
		MessageHistory(ctx context.Context, roomID domain.RoomID, eventID domain.EventID) ([]domain.Revision, domain.Deletion, error)
	}
	// Sender posts a message into a room.
	Sender interface {
		Send(ctx context.Context, roomID domain.RoomID, draft domain.Draft) (domain.EventID, error)
	}
	// Typist says one is typing.
	Typist interface {
		SendTyping(ctx context.Context, roomID domain.RoomID, typing bool, timeout time.Duration) error
	}
	// Uploader posts a file.
	Uploader interface {
		SendFile(ctx context.Context, roomID domain.RoomID, path, name, caption, txn string) (domain.EventID, error)
	}
	// VoiceSender posts a recording as the network's voice message.
	VoiceSender interface {
		SendVoice(ctx context.Context, roomID domain.RoomID, path string, length time.Duration, txn string) (domain.EventID, error)
	}
	// Reactor reacts to a message.
	Reactor interface {
		SendReaction(ctx context.Context, roomID domain.RoomID, target domain.EventID, key string) error
	}
	// Voter votes in a message's poll.
	Voter interface {
		VotePoll(ctx context.Context, roomID domain.RoomID, eventID domain.EventID, options []string) error
	}
	// ChatMaker makes a chat (group, forum, channel, community) on the account spec.On
	// names, of the kinds its connected accounts offer.
	ChatMaker interface {
		CreateRoom(ctx context.Context, spec domain.NewRoom) (domain.RoomID, error)
		ChatOffers(ctx context.Context) ([]domain.ChatOffer, error)
	}
	// AccountLister names its network's connected accounts, for a call that names
	// none to pick from (domain.PickAccount); the router marks no default.
	AccountLister interface {
		Accounts() []domain.Account
	}
	// LinkFollower looks up the chats its network's links name (domain.LinkNetwork),
	// and joins them.
	LinkFollower interface {
		ResolveLink(ctx context.Context, uri string, on domain.RoomOwner) (domain.LinkTarget, error)
		JoinLink(ctx context.Context, uri string, on domain.RoomOwner) (domain.RoomID, error)
	}
	// PollReader names who chose what in a message's poll.
	PollReader interface {
		PollVoters(ctx context.Context, roomID domain.RoomID, eventID domain.EventID) (domain.PollVoters, error)
	}
	// PollCreator asks a poll in a room.
	PollCreator interface {
		CreatePoll(ctx context.Context, roomID domain.RoomID, question string, options []string, multiple bool) (domain.EventID, error)
	}
	// Redactor deletes a message.
	Redactor interface {
		Redact(ctx context.Context, roomID domain.RoomID, eventID domain.EventID, reason string) error
	}
	// People is who is in a room, and whom a message may reach.
	People interface {
		Members(ctx context.Context, roomID domain.RoomID, limit int) ([]domain.Member, error)
		RefreshMembers(ctx context.Context, roomID domain.RoomID) ([]domain.Member, error)
		MentionCandidates(ctx context.Context, roomID domain.RoomID, limit int) ([]domain.Member, error)
		DirectCandidates(ctx context.Context, limit int) ([]domain.Member, error)
	}
	// Media is an attachment's bytes.
	Media interface {
		LoadImage(ctx context.Context, roomID domain.RoomID, eventID domain.EventID) ([]byte, error)
	}
	// Thumbnails is a network that hands over the thumbnail of a video, the picture its
	// sender's app or its servers made: nil and no error for an attachment that is no
	// video, whose own bytes are its picture; domain.ErrNoThumbnail for a video without.
	Thumbnails interface {
		LoadThumbnail(ctx context.Context, roomID domain.RoomID, eventID domain.EventID) ([]byte, error)
	}
	// Encryption says which rooms are end-to-end encrypted. A network without it counts
	// as encrypting every room: agent scope depends on it and must not widen by omission.
	Encryption interface {
		RoomEncryption(ctx context.Context, roomIDs []domain.RoomID) (map[domain.RoomID]bool, error)
	}
	// SpaceLister is a network with spaces: Matrix's hierarchy, WhatsApp's communities.
	SpaceLister interface {
		Spaces(ctx context.Context) ([]domain.Space, error)
		RefreshSpaces(ctx context.Context) ([]domain.Space, error)
	}
	// SpaceEditor files rooms into spaces (Matrix only: a WhatsApp community is its
	// admins' to fill).
	SpaceEditor interface {
		AddToSpace(ctx context.Context, spaceID domain.SpaceID, roomID domain.RoomID) error
		RemoveFromSpace(ctx context.Context, spaceID domain.SpaceID, roomID domain.RoomID) error
	}
	// Threads is a network whose rooms have threads.
	Threads interface {
		api.Threads
		// ThreadParticipant reports whether we sent a thread's root or any reply in it.
		ThreadParticipant(ctx context.Context, roomID domain.RoomID, root domain.EventID) bool
	}
)

// VerdictStore keeps the moves and releases of the networks with nowhere of their own
// to keep them (the cache).
type VerdictStore interface {
	MarkTag(ctx context.Context, verdict domain.TagVerdict) error
	MarkPerson(ctx context.Context, verdict domain.PersonVerdict) error
	// RetagVerdicts moves (or drops) one tag's verdicts of every room and person but
	// those on the networks in except, which keep their own.
	RetagVerdicts(ctx context.Context, from, to string, except []domain.Protocol) error
}

// Router is every network served as one. Build it with New.
type Router struct {
	// adapters are the networks, by the network their IDs name.
	adapters map[domain.Protocol]Adapter
	// all is every adapter in network order, logged in or not.
	all []Adapter
	// verdicts keeps the moves of networks without TagMoves; nil refuses them.
	verdicts VerdictStore

	// noInvites and noVerifications stand in for streams no network has: never sent on,
	// closed by Stop.
	noInvites       chan []domain.Room
	noVerifications chan domain.Verification

	// done ends the merged streams' pumps on Stop, so a departed reader cannot leave one
	// blocked on a send.
	done     chan struct{}
	stopOnce sync.Once

	streamsOnce   sync.Once
	messages      <-chan domain.Message
	activity      <-chan domain.Activity
	unread        <-chan domain.Unread
	reactions     <-chan domain.ReactionUpdate
	invites       <-chan []domain.Room
	verifications <-chan domain.Verification

	// me is Me as last built, from the adapters in meLive, at meAt, in meOf. meGen
	// counts ForgetMe.
	meMu   sync.Mutex
	me     []string
	meLive []Adapter
	meAt   time.Time
	meGen  uint64
	meOf   uint64 // the gen me was built in

	// membersFetched is each room whose members MentionCandidates fetched this run, or
	// is fetching: its channel closes when the fetch ends. A failed one is dropped.
	membersMu      sync.Mutex
	membersFetched map[domain.RoomID]chan struct{}
}

// New routes adapters keyed by the network their IDs name. None at all is a daemon
// with no account yet, answering nothing until :login sets one up.
func New(adapters map[domain.Protocol]Adapter) *Router {
	r := &Router{
		adapters: maps.Clone(adapters), done: make(chan struct{}),
		noInvites: make(chan []domain.Room), noVerifications: make(chan domain.Verification),
		membersFetched: map[domain.RoomID]chan struct{}{},
	}
	for _, network := range slices.Sorted(maps.Keys(adapters)) {
		r.all = append(r.all, adapters[network])
	}
	return r
}

// UseVerdicts sets where the moves of networks without TagMoves are kept. Call before
// Start.
func (r *Router) UseVerdicts(store VerdictStore) { r.verdicts = store }

// on reports whether a can be asked: it has no session, or a logged-in one.
func on(a Adapter) bool {
	s, ok := a.(Session)
	return !ok || s.LoggedIn()
}

// adapterFor is the adapter for a room, event or person's network.
func (r *Router) adapterFor(id string) (Adapter, error) {
	network := domain.NetworkOf(id)
	a, ok := r.adapters[network]
	switch {
	case !ok:
		return nil, fmt.Errorf("%w: %s (%s)", api.ErrNetworkOff, network, id)
	case !on(a):
		return nil, fmt.Errorf("%w: %s (not logged in) (%s)", api.ErrNetworkOff, network, id)
	}
	return a, nil
}

// onRoom runs call on roomID's network as capability C; what names C in the refusal.
func onRoom[C, T any](r *Router, roomID domain.RoomID, what string, call func(C) (T, error)) (T, error) {
	var zero T
	a, err := r.adapterFor(string(roomID))
	if err != nil {
		return zero, err
	}
	c, ok := a.(C)
	if !ok {
		return zero, fmt.Errorf("%w: %s in %s rooms (%s)", api.ErrNotOnNetwork, what, domain.NetworkOf(string(roomID)), roomID)
	}
	return call(c)
}

// doOnRoom is onRoom for a call that returns only an error.
func doOnRoom[C any](r *Router, roomID domain.RoomID, what string, call func(C) error) error {
	_, err := onRoom(r, roomID, what, func(c C) (struct{}, error) { return struct{}{}, call(c) })
	return err
}

// live is every adapter that may be asked.
func (r *Router) live() []Adapter {
	live := make([]Adapter, 0, len(r.all))
	for _, a := range r.all {
		if on(a) {
			live = append(live, a)
		}
	}
	return live
}

// having is every live adapter with capability C.
func having[C any](r *Router) []C {
	var out []C
	for _, a := range r.live() {
		if c, ok := a.(C); ok {
			out = append(out, c)
		}
	}
	return out
}

// gather concatenates every live answer of the networks with C, in order. One failure
// fails the read: a partial list would read as complete.
func gather[C, T any](r *Router, read func(C) ([]T, error)) ([]T, error) {
	return join(having[C](r), read)
}

// cached is gather for a list the cache answers (rooms, unread, spaces): every network
// with C is asked, logged in or not, so what was kept stays listed while a session is
// gone; one that is logged out answers from its cache alone.
func cached[C, T any](r *Router, read func(C) ([]T, error)) ([]T, error) {
	var all []C
	for _, a := range r.all {
		if c, ok := a.(C); ok {
			all = append(all, c)
		}
	}
	return join(all, read)
}

// join concatenates read's answers from each of cs, in order; one failure fails it.
func join[C, T any](cs []C, read func(C) ([]T, error)) ([]T, error) {
	var out []T
	for _, c := range cs {
		got, err := read(c)
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
	}
	return out, nil
}

// byNetwork splits rooms by the adapter serving them with C, keeping order; rooms on
// no such network are returned apart, with why.
func byNetwork[C any](r *Router, rooms []domain.RoomID, what string) (map[Adapter][]domain.RoomID, map[domain.RoomID]error) {
	parts := make(map[Adapter][]domain.RoomID)
	off := map[domain.RoomID]error{}
	for _, room := range rooms {
		a, err := r.adapterFor(string(room))
		if err == nil {
			if _, ok := a.(C); !ok {
				err = fmt.Errorf("%w: %s in %s rooms (%s)", api.ErrNotOnNetwork, what, domain.NetworkOf(string(room)), room)
			}
		}
		if err != nil {
			off[room] = err
			continue
		}
		parts[a] = append(parts[a], room)
	}
	return parts, off
}

// Start runs every adapter until ctx ends and returns when all have, with their errors.
func (r *Router) Start(ctx context.Context) error {
	if len(r.all) == 0 {
		<-ctx.Done() // no network: the daemon still runs, for :login to reach
		return nil
	}
	if len(r.all) == 1 {
		return r.all[0].Start(ctx)
	}
	errs := make([]error, len(r.all))
	var wg sync.WaitGroup
	for i, a := range r.all {
		wg.Go(func() { errs[i] = a.Start(ctx) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

// Stop stops every adapter, then the merged streams.
func (r *Router) Stop() {
	r.stopOnce.Do(func() {
		for _, a := range r.all {
			a.Stop()
		}
		close(r.done)
		close(r.noInvites)
		close(r.noVerifications)
	})
}

// meFresh is how long a built Me is kept when nothing said it changed. A network may
// learn one of your IDs without reporting a status (Google Messages, as its inbox
// fills), so it is short; asking the networks can be dear (Signal reads the keyring).
const meFresh = 5 * time.Second

// Me is every ID on every network that is this person, a logged-out one's too: its
// cached messages are still yours. It is built again when the logged-in networks
// change, after ForgetMe, or once meFresh has passed.
func (r *Router) Me() []string {
	live := r.live()
	r.meMu.Lock()
	if r.meOf == r.meGen && slices.Equal(r.meLive, live) && time.Since(r.meAt) < meFresh {
		me := slices.Clone(r.me)
		r.meMu.Unlock()
		return me
	}
	gen := r.meGen
	r.meMu.Unlock()

	var me []string
	for _, a := range r.all {
		for _, id := range a.Me() {
			if !slices.Contains(me, id) {
				me = append(me, id)
			}
		}
	}

	// Kept under the gen it began in: one a ForgetMe overtook is built again next call.
	r.meMu.Lock()
	r.me, r.meLive, r.meAt, r.meOf = me, live, time.Now(), gen
	r.meMu.Unlock()
	return slices.Clone(me)
}

// ForgetMe has the next Me ask every network again: an account connected, disconnected
// or changed its state.
func (r *Router) ForgetMe() {
	r.meMu.Lock()
	r.meGen++
	r.meMu.Unlock()
}

// Selves is Me as the API serves it (api.Identity).
func (r *Router) Selves(context.Context) ([]string, error) { return r.Me(), nil }

// RewindSync has every network that can refill the emptied cache do so, logged in or not.
func (r *Router) RewindSync(ctx context.Context) error {
	var errs []error
	for _, a := range r.all {
		if c, ok := a.(Resync); ok {
			errs = append(errs, c.RewindSync(ctx))
		}
	}
	return errors.Join(errs...)
}

// Rooms is every network's cached rooms, a logged-out one's too.
func (r *Router) Rooms(ctx context.Context) ([]domain.Room, error) {
	return cached(r, func(c RoomLister) ([]domain.Room, error) { return c.Rooms(ctx) })
}

// RefreshRooms refreshes every network's rooms; a logged-out one answers from its cache.
func (r *Router) RefreshRooms(ctx context.Context) ([]domain.Room, error) {
	return cached(r, func(c RoomLister) ([]domain.Room, error) { return c.RefreshRooms(ctx) })
}

// CachedUnread is every network's unread state, a logged-out one's too.
func (r *Router) CachedUnread(ctx context.Context) ([]domain.Unread, error) {
	return cached(r, func(c RoomLister) ([]domain.Unread, error) { return c.CachedUnread(ctx) })
}

// RecountUnread has each room's network count its unread again; rooms of a network
// that is off or keeps no counts are skipped.
func (r *Router) RecountUnread(ctx context.Context, rooms []domain.RoomID) {
	parts, _ := byNetwork[Recounter](r, rooms, "recounting unread")
	for a, theirs := range parts {
		a.(Recounter).RecountUnread(ctx, theirs)
	}
}

// DirectCandidates is every network's people to message, at most limit.
func (r *Router) DirectCandidates(ctx context.Context, limit int) ([]domain.Member, error) {
	out, err := gather(r, func(c People) ([]domain.Member, error) { return c.DirectCandidates(ctx, limit) })
	if err != nil {
		return nil, err
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// MarkRoomsRead marks each room read through its network. A network refusing outright
// counts its rooms as failed; it is an error only when nothing could be attempted.
func (r *Router) MarkRoomsRead(ctx context.Context, roomIDs []domain.RoomID, private bool) (domain.ReadResult, error) {
	parts, off := byNetwork[ReadState](r, roomIDs, "read state")
	var total domain.ReadResult
	fail := func(n int, why string) {
		total.Failed += n
		if total.FirstError == "" {
			total.FirstError = why
		}
	}
	for _, room := range roomIDs {
		if err, ok := off[room]; ok {
			fail(1, err.Error())
		}
	}
	var refused error
	attempted := false
	for _, a := range r.all {
		rooms := parts[a]
		if len(rooms) == 0 {
			continue
		}
		got, err := a.(ReadState).MarkRoomsRead(ctx, rooms, private)
		if err != nil {
			refused = cmpOr(refused, err)
			fail(len(rooms), err.Error())
			continue
		}
		attempted = true
		total.Marked += got.Marked
		total.Skipped += got.Skipped
		if got.Failed > 0 {
			fail(got.Failed, got.FirstError)
		}
	}
	// Counts cannot tell "nothing attempted": a network may try and fail every room.
	if refused != nil && !attempted {
		return domain.ReadResult{}, refused
	}
	return total, nil
}

// cmpOr is the first non-nil error.
func cmpOr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

// RoomEncryption asks each room's network; a room on no connected network, or one that
// does not say, reports as encrypted.
func (r *Router) RoomEncryption(ctx context.Context, roomIDs []domain.RoomID) (map[domain.RoomID]bool, error) {
	parts, off := byNetwork[Encryption](r, roomIDs, "encryption")
	out := make(map[domain.RoomID]bool, len(roomIDs))
	for room := range off {
		out[room] = true
	}
	for _, a := range r.all {
		rooms := parts[a]
		if len(rooms) == 0 {
			continue
		}
		got, err := a.(Encryption).RoomEncryption(ctx, rooms)
		if err != nil {
			return nil, err
		}
		maps.Copy(out, got)
	}
	return out, nil
}
