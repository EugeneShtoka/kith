package route

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/EugeneShtoka/kith/internal/api"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// Every call about one room goes to that room's network.

// MarkRead sends a receipt in roomID.
func (r *Router) MarkRead(ctx context.Context, roomID domain.RoomID, eventID domain.EventID, private bool) error {
	return doOnRoom(r, roomID, "read state", func(c ReadState) error { return c.MarkRead(ctx, roomID, eventID, private) })
}

// MarkRoomUnread sets or clears a room's marked-unread flag.
func (r *Router) MarkRoomUnread(ctx context.Context, roomID domain.RoomID, unread bool) error {
	return doOnRoom(r, roomID, "read state", func(c ReadState) error { return c.MarkRoomUnread(ctx, roomID, unread) })
}

// SetRoomArchived archives or unarchives a chat on its network.
func (r *Router) SetRoomArchived(ctx context.Context, roomID domain.RoomID, archived bool) error {
	return doOnRoom(r, roomID, "archive", func(c Archiver) error { return c.SetArchived(ctx, roomID, archived) })
}

// MergeRoom merges from into into on from's network, as another bridge did.
func (r *Router) MergeRoom(ctx context.Context, from, into domain.RoomID) error {
	return doOnRoom(r, from, "merging chats", func(c Merger) error { return c.MergeRoom(ctx, from, into) })
}

// StarMessage adds or removes a bookmark.
func (r *Router) StarMessage(ctx context.Context, roomID domain.RoomID, eventID domain.EventID, starred bool) error {
	return doOnRoom(r, roomID, "bookmarks", func(c Stars) error { return c.StarMessage(ctx, roomID, eventID, starred) })
}

// verdictKeeper is where a room's or person's moves are kept.
type verdictKeeper interface {
	MarkTag(ctx context.Context, verdict domain.TagVerdict) error
	MarkPerson(ctx context.Context, verdict domain.PersonVerdict) error
}

// keeperFor is the network id is on when it keeps its own moves, else the store.
func (r *Router) keeperFor(id, what string) (verdictKeeper, error) {
	a, err := r.adapterFor(id)
	if err != nil {
		return nil, err
	}
	if c, ok := a.(TagMoves); ok {
		return c, nil
	}
	if r.verdicts == nil {
		return nil, fmt.Errorf("%w: %s on %s (%s)", api.ErrNotOnNetwork, what, domain.NetworkOf(id), id)
	}
	return r.verdicts, nil
}

// KeepsVerdicts reports whether the network id is on keeps its own moves (TagMoves),
// which the store then only mirrors.
func (r *Router) KeepsVerdicts(id string) bool {
	a, err := r.adapterFor(id)
	_, own := a.(TagMoves)
	return err == nil && own
}

// MarkTag records a move or a release on its room.
func (r *Router) MarkTag(ctx context.Context, verdict domain.TagVerdict) error {
	k, err := r.keeperFor(string(verdict.Room), "tag moves")
	if err != nil {
		return err
	}
	return k.MarkTag(ctx, verdict)
}

// MarkPerson records a mark or a release on the network the person's ID is on.
func (r *Router) MarkPerson(ctx context.Context, verdict domain.PersonVerdict) error {
	k, err := r.keeperFor(verdict.Person, "person marks")
	if err != nil {
		return err
	}
	return k.MarkPerson(ctx, verdict)
}

// BlockPerson adds userID to its network's server-side block list.
func (r *Router) BlockPerson(ctx context.Context, userID string) error {
	a, err := r.adapterFor(userID)
	if err != nil {
		return err
	}
	b, ok := a.(Blocker)
	if !ok {
		return fmt.Errorf("%w: block in %s has no server-side counterpart (%s)",
			api.ErrNotOnNetwork, domain.NetworkOf(userID), userID)
	}
	if err := b.BlockPerson(ctx, userID); err != nil {
		return fmt.Errorf("block %s: %w", userID, err)
	}
	return nil
}

// UnblockPerson is BlockPerson's inverse.
func (r *Router) UnblockPerson(ctx context.Context, userID string) error {
	a, err := r.adapterFor(userID)
	if err != nil {
		return err
	}
	b, ok := a.(Blocker)
	if !ok {
		return fmt.Errorf("%w: unblock in %s has no server-side counterpart (%s)",
			api.ErrNotOnNetwork, domain.NetworkOf(userID), userID)
	}
	if err := b.UnblockPerson(ctx, userID); err != nil {
		return fmt.Errorf("unblock %s: %w", userID, err)
	}
	return nil
}

// RetagVerdicts moves (or drops) one tag's verdicts on every network keeping its own,
// then in the store for every other network's. The store leaves those networks' alone
// even while they are logged out: theirs are mirrors, and the network's copy wins.
func (r *Router) RetagVerdicts(ctx context.Context, from, to string) error {
	var errs []error
	var own []domain.Protocol
	for _, network := range slices.Sorted(maps.Keys(r.adapters)) {
		c, ok := r.adapters[network].(TagMoves)
		if !ok {
			continue
		}
		own = append(own, network)
		if on(r.adapters[network]) {
			errs = append(errs, c.RetagVerdicts(ctx, from, to))
		}
	}
	if r.verdicts != nil {
		errs = append(errs, r.verdicts.RetagVerdicts(ctx, from, to, own))
	}
	return errors.Join(errs...)
}

// CanonicalParent is the space a room names as its parent; none on a network without
// homes.
func (r *Router) CanonicalParent(ctx context.Context, roomID domain.RoomID) (domain.SpaceID, error) {
	parent, err := onRoom(r, roomID, "homes", func(c Homes) (domain.SpaceID, error) { return c.CanonicalParent(ctx, roomID) })
	if errors.Is(err, api.ErrNotOnNetwork) {
		return "", nil
	}
	return parent, err
}

// MessageHistory is every version of a message.
func (r *Router) MessageHistory(ctx context.Context, roomID domain.RoomID, eventID domain.EventID) ([]domain.Revision, domain.Deletion, error) {
	type history struct {
		versions []domain.Revision
		deletion domain.Deletion
	}
	got, err := onRoom(r, roomID, "history", func(c History) (history, error) {
		versions, deletion, err := c.MessageHistory(ctx, roomID, eventID)
		return history{versions, deletion}, err
	})
	return got.versions, got.deletion, err
}

// Timeline fetches one page of a room's history.
func (r *Router) Timeline(ctx context.Context, roomID domain.RoomID, from string, limit int) (domain.TimelinePage, error) {
	return onRoom(r, roomID, "history", func(c History) (domain.TimelinePage, error) { return c.Timeline(ctx, roomID, from, limit) })
}

// FetchEvent fetches one message.
func (r *Router) FetchEvent(ctx context.Context, roomID domain.RoomID, eventID domain.EventID) (domain.Message, error) {
	return onRoom(r, roomID, "history", func(c History) (domain.Message, error) { return c.FetchEvent(ctx, roomID, eventID) })
}

// Redact deletes a message.
func (r *Router) Redact(ctx context.Context, roomID domain.RoomID, eventID domain.EventID, reason string) error {
	return doOnRoom(r, roomID, "deleting", func(c Redactor) error { return c.Redact(ctx, roomID, eventID, reason) })
}

// Send posts a message.
func (r *Router) Send(ctx context.Context, roomID domain.RoomID, draft domain.Draft) (domain.EventID, error) {
	return onRoom(r, roomID, "sending", func(c Sender) (domain.EventID, error) { return c.Send(ctx, roomID, draft) })
}

// SendTyping sets or clears the typing notice.
func (r *Router) SendTyping(ctx context.Context, roomID domain.RoomID, typing bool, timeout time.Duration) error {
	return doOnRoom(r, roomID, "typing", func(c Typist) error { return c.SendTyping(ctx, roomID, typing, timeout) })
}

// SendFile posts a file.
func (r *Router) SendFile(ctx context.Context, roomID domain.RoomID, path, name, caption, txn string) (domain.EventID, error) {
	return onRoom(r, roomID, "files", func(c Uploader) (domain.EventID, error) { return c.SendFile(ctx, roomID, path, name, caption, txn) })
}

// SendVoice posts a recording as a voice note: the network's voice message, or where it
// has none, an audio file named as voice notes are.
func (r *Router) SendVoice(ctx context.Context, roomID domain.RoomID, path string, length time.Duration, txn string) (domain.EventID, error) {
	a, err := r.adapterFor(string(roomID))
	if err != nil {
		return "", err
	}
	if v, ok := a.(VoiceSender); ok {
		return v.SendVoice(ctx, roomID, path, length, txn)
	}
	return r.SendFile(ctx, roomID, path, domain.VoiceMessage+".ogg", "", txn)
}

// PollVoters is who chose what in a message's poll.
func (r *Router) PollVoters(ctx context.Context, roomID domain.RoomID, eventID domain.EventID) (domain.PollVoters, error) {
	return onRoom(r, roomID, "poll voters", func(c PollReader) (domain.PollVoters, error) { return c.PollVoters(ctx, roomID, eventID) })
}

// VotePoll votes in a message's poll.
func (r *Router) VotePoll(ctx context.Context, roomID domain.RoomID, eventID domain.EventID, options []string) error {
	return doOnRoom(r, roomID, "polls", func(c Voter) error { return c.VotePoll(ctx, roomID, eventID, options) })
}

// CreatePoll asks a poll in a room.
func (r *Router) CreatePoll(ctx context.Context, roomID domain.RoomID, question string, options []string, multiple bool) (domain.EventID, error) {
	return onRoom(r, roomID, "creating polls", func(c PollCreator) (domain.EventID, error) {
		return c.CreatePoll(ctx, roomID, question, options, multiple)
	})
}

// SendReaction reacts to a message.
func (r *Router) SendReaction(ctx context.Context, roomID domain.RoomID, target domain.EventID, key string) error {
	return doOnRoom(r, roomID, "reactions", func(c Reactor) error { return c.SendReaction(ctx, roomID, target, key) })
}

// LoadImage is a message's media bytes.
func (r *Router) LoadImage(ctx context.Context, roomID domain.RoomID, eventID domain.EventID) ([]byte, error) {
	return onRoom(r, roomID, "media", func(c Media) ([]byte, error) { return c.LoadImage(ctx, roomID, eventID) })
}

// LoadThumbnail is a video's thumbnail, as Thumbnails says; nil for every attachment of
// a network that hands over none.
func (r *Router) LoadThumbnail(ctx context.Context, roomID domain.RoomID, eventID domain.EventID) ([]byte, error) {
	data, err := onRoom(r, roomID, "thumbnails", func(c Thumbnails) ([]byte, error) { return c.LoadThumbnail(ctx, roomID, eventID) })
	if errors.Is(err, api.ErrNotOnNetwork) {
		return nil, nil
	}
	return data, err
}

// Members is who is in a room.
func (r *Router) Members(ctx context.Context, roomID domain.RoomID, limit int) ([]domain.Member, error) {
	return onRoom(r, roomID, "members", func(c People) ([]domain.Member, error) { return c.Members(ctx, roomID, limit) })
}

// RefreshMembers refetches who is in a room.
func (r *Router) RefreshMembers(ctx context.Context, roomID domain.RoomID) ([]domain.Member, error) {
	return onRoom(r, roomID, "members", func(c People) ([]domain.Member, error) { return c.RefreshMembers(ctx, roomID) })
}

// MentionCandidates orders a room's members for the mention dropdown. A room with no
// members cached has them fetched first, once a run, so no client need remember to.
func (r *Router) MentionCandidates(ctx context.Context, roomID domain.RoomID, limit int) ([]domain.Member, error) {
	return onRoom(r, roomID, "mentions", func(c People) ([]domain.Member, error) {
		known, err := c.Members(ctx, roomID, 1)
		if err != nil {
			return nil, err
		}
		if len(known) == 0 {
			r.fetchMembersOnce(ctx, c, roomID)
		}
		return c.MentionCandidates(ctx, roomID, limit)
	})
}

// fetchMembersOnce refreshes a room's members unless this run already did, or is
// doing so (then it waits for that). A failure is logged, not kept: the room is
// fetched again at its next mention, and this one answers from the cache.
func (r *Router) fetchMembersOnce(ctx context.Context, c People, roomID domain.RoomID) {
	r.membersMu.Lock()
	done, asked := r.membersFetched[roomID]
	if !asked {
		done = make(chan struct{})
		r.membersFetched[roomID] = done
	}
	r.membersMu.Unlock()
	if asked {
		select {
		case <-done:
		case <-ctx.Done():
		}
		return
	}
	defer close(done)
	if _, err := c.RefreshMembers(ctx, roomID); err != nil {
		r.membersMu.Lock()
		delete(r.membersFetched, roomID)
		r.membersMu.Unlock()
		slog.WarnContext(ctx, "fetch a room's members for mentions failed; trying again at its next mention", "room", roomID, "err", err)
	}
}

// Spaces is every network's cached spaces (Matrix hierarchy, WhatsApp communities),
// sorted by name.
func (r *Router) Spaces(ctx context.Context) ([]domain.Space, error) {
	return r.allSpaces(func(s SpaceLister) ([]domain.Space, error) { return s.Spaces(ctx) })
}

// RefreshSpaces refetches every network's spaces.
func (r *Router) RefreshSpaces(ctx context.Context) ([]domain.Space, error) {
	return r.allSpaces(func(s SpaceLister) ([]domain.Space, error) { return s.RefreshSpaces(ctx) })
}

// allSpaces reads every network with spaces, logged in or not (cached); one failure
// fails the read, as in gather.
func (r *Router) allSpaces(read func(SpaceLister) ([]domain.Space, error)) ([]domain.Space, error) {
	out, err := cached(r, read)
	if err != nil {
		return nil, err
	}
	domain.SortSpaces(out)
	return out, nil
}

// Groupings is one account's groupings (Telegram folders) and the rooms it sees.
func (r *Router) Groupings(ctx context.Context, network domain.Protocol, account string) (domain.RoomOwner, []domain.Grouping, error) {
	a, ok := r.adapters[network]
	if !ok || !on(a) {
		return "", nil, fmt.Errorf("%w: %s", api.ErrNetworkOff, network)
	}
	g, ok := a.(Groupings)
	if !ok {
		return "", nil, fmt.Errorf("%w: groupings on %s", api.ErrNotOnNetwork, network)
	}
	return g.Groupings(ctx, account)
}
