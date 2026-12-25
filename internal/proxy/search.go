package proxy

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/clientstore"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// snippetTokens is how long a hit's excerpt is, as kithd's (internal/db).
const snippetTokens = 12

// SearchMessages searches the messages the store holds, in the rooms the profile asked
// holds, as kithd searches its cache: whom the profile hides left out, and starred
// messages by the stars kept. Neither kept yet refuses the search, rather than show
// whom the profile hides.
func (h *held) SearchMessages(ctx context.Context, r *connect.Request[v1.SearchMessagesRequest]) (*connect.Response[v1.SearchMessagesResponse], error) {
	q := r.Msg
	header := r.Header().Get(profileHeader)
	scope, err := h.scope(ctx, header)
	if err != nil {
		return nil, err
	}
	filter := domain.SearchFilter{
		Terms: q.GetQuery(), Sender: q.GetSender(), Senders: q.GetSenders(), Mentioned: q.GetMentioned(),
		HasFile: q.GetHasFile(), Tracked: q.GetTracked(), Words: q.GetWords(), Starred: q.GetStarred(),
		Since: atMillis(q.GetSince()), Until: atMillis(q.GetUntil()),
	}
	match := domain.MatchQuery(filter.Terms)
	if match == "" && filter.Empty() {
		return connect.NewResponse(&v1.SearchMessagesResponse{}), nil
	}
	hidden, err := h.hidden(ctx, header)
	if err != nil {
		return nil, err
	}
	var stars []clientstore.Star
	if filter.Starred {
		if stars, err = h.stars(ctx, header); err != nil {
			return nil, err
		}
	}
	found, err := h.store.Search(ctx, clientstore.Search{
		Match: match, Rooms: q.GetRoomIds(), AllRooms: q.GetAllRooms(), Profile: scope,
		Sender: filter.Sender, Senders: filter.Senders, Mentioned: filter.Mentioned, File: filter.HasFile,
		Tracked: filter.Tracked, Words: filter.Words, Since: filter.Since, Until: filter.Until,
		Hidden: hidden, Starred: stars,
		Limit: int(q.GetLimit()), Start: domain.HighlightStart, End: domain.HighlightEnd, Tokens: snippetTokens,
	})
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}
	words := domain.Tracked{Words: filter.Words}
	tracked := filter.Tracked && words.Any()
	hits := make([]*v1.SearchHit, 0, len(found))
	for _, f := range found {
		m := new(v1.Message)
		if err := proto.Unmarshal(f.Message, m); err != nil {
			return nil, connect.NewError(connect.CodeUnavailable, err)
		}
		hit := &v1.SearchHit{
			RoomId: m.GetRoomId(), EventId: m.GetId(), Sender: m.GetSender(), SenderName: m.GetSenderName(),
			SenderKnownAs: m.GetSenderKnownAs(), SenderShownAs: m.GetSenderShownAs(), Timestamp: m.GetTimestamp(),
			Snippet: f.Snippet, FileName: m.GetMedia().GetName(), Mentions: m.GetMentions(),
		}
		if tracked {
			// As kithd's: the body's first tracked word, and no hit the word rule rejects.
			found := words.Find(m.GetBody())
			if len(found) == 0 {
				continue
			}
			hit.Word = found[0].Word
		}
		hits = append(hits, hit)
	}
	return connect.NewResponse(&v1.SearchMessagesResponse{Hits: hits}), nil
}

// SearchSenders is who wrote in the rooms asked that the profile holds, whom it hides
// left out, as kithd ranks them, each by the name on their newest message held.
func (h *held) SearchSenders(ctx context.Context, r *connect.Request[v1.SearchSendersRequest]) (*connect.Response[v1.SearchSendersResponse], error) {
	header := r.Header().Get(profileHeader)
	scope, err := h.scope(ctx, header)
	if err != nil {
		return nil, err
	}
	hidden, err := h.hidden(ctx, header)
	if err != nil {
		return nil, err
	}
	senders, err := h.store.Senders(ctx, r.Msg.GetRoomIds(), r.Msg.GetAllRooms(), scope, hidden, int(r.Msg.GetLimit()))
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}
	members := make([]*v1.Member, 0, len(senders))
	for _, s := range senders {
		members = append(members, &v1.Member{UserId: s.ID, DisplayName: s.Name})
	}
	return connect.NewResponse(&v1.SearchSendersResponse{Members: members}), nil
}

// hidden is whom the profile header names hides, as kept (HiddenSenders); a client
// naming none is given the first profile's, as every kept answer.
func (h *held) hidden(ctx context.Context, header string) ([]string, error) {
	req := connect.NewRequest(&v1.HiddenSendersRequest{})
	req.Header().Set(profileHeader, header)
	res, err := h.HiddenSenders(ctx, req)
	if err != nil {
		return nil, err
	}
	return res.Msg.GetUserIds(), nil
}

// stars is the starred messages kept (Starred), never nil.
func (h *held) stars(ctx context.Context, header string) ([]clientstore.Star, error) {
	req := connect.NewRequest(&v1.StarredRequest{})
	req.Header().Set(profileHeader, header)
	res, err := h.Starred(ctx, req)
	if err != nil {
		return nil, err
	}
	out := make([]clientstore.Star, 0, len(res.Msg.GetMessages()))
	for _, m := range res.Msg.GetMessages() {
		out = append(out, clientstore.Star{Room: m.GetRoomId(), Event: m.GetEventId()})
	}
	return out, nil
}

// scope is the profile a search is narrowed to: the one header names, or "" when it
// names none, which kithd narrows nothing for.
func (h *held) scope(ctx context.Context, header string) (string, error) {
	profile, named, err := h.profile(ctx, header)
	if err != nil || !named {
		return "", err
	}
	return profile, nil
}

// atMillis is Unix milliseconds as a time, the zero time for 0.
func atMillis(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}
