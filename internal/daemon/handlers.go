package daemon

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/EugeneShtoka/kith/internal/api"
	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	pc "github.com/EugeneShtoka/kith/internal/api/backend/v1/protoconv"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/devicekey"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/notify"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// server implements BackendService over d.Backend, the stream fan-out and daemon state.
type server struct {
	*Daemon
	// lifetime is the daemon's context, for committed work that must outlive the
	// request; nil falls back to the request's.
	lifetime context.Context //nolint:containedctx // the process's lifetime, deliberately held
	// windows are the windows listening for links, in every profile.
	windows *windows
	// answers is which verification steps a client has answered.
	answers answers
	// drafts paces the drafts written into the mesh (followDrafts).
	drafts *draftPace
	// verdicts wakes followVerdicts.
	verdicts chan struct{}
}

var _ backendv1connect.BackendServiceHandler = (*server)(nil)

type (
	req[T any]  = connect.Request[T]
	resp[T any] = connect.Response[T]
)

// Reload re-reads and applies the daemon's configuration, or changes nothing and
// returns the error.
type Reload func(ctx context.Context) error

// CheckConfig reports whether the daemon would run with cfg, changing nothing.
type CheckConfig func(ctx context.Context, cfg config.Config) error

func roomID(id string) domain.RoomID   { return domain.RoomID(id) }
func eventID(id string) domain.EventID { return domain.EventID(id) }

// ── Room ──

func (s *server) Rooms(ctx context.Context, _ *req[v1.RoomsRequest]) (*resp[v1.RoomsResponse], error) {
	rooms, err := s.Backend.Rooms(ctx)
	return reply(&v1.RoomsResponse{Rooms: pc.RoomsToProto(s.profileRooms(ctx, rooms))}, err)
}

func (s *server) RefreshRooms(ctx context.Context, _ *req[v1.RefreshRoomsRequest]) (*resp[v1.RefreshRoomsResponse], error) {
	rooms, err := s.Backend.RefreshRooms(ctx)
	if err == nil {
		s.Notifications.rails.bump() // the cache's rooms were written again
	}
	return reply(&v1.RefreshRoomsResponse{Rooms: pc.RoomsToProto(s.profileRooms(ctx, rooms))}, err)
}

func (s *server) CanonicalParent(ctx context.Context, r *req[v1.CanonicalParentRequest]) (*resp[v1.CanonicalParentResponse], error) {
	parent, err := s.Backend.CanonicalParent(ctx, roomID(r.Msg.GetRoomId()))
	return reply(&v1.CanonicalParentResponse{SpaceId: string(parent)}, err)
}

func (s *server) LastMessages(ctx context.Context, _ *req[v1.LastMessagesRequest]) (*resp[v1.LastMessagesResponse], error) {
	latest, err := s.Backend.LastMessages(ctx)
	holds := s.profileHolds(ctx)
	at := make(map[string]int64, len(latest))
	for id, when := range latest {
		if holds == nil || holds(id) {
			at[string(id)] = when.UnixMilli()
		}
	}
	return reply(&v1.LastMessagesResponse{At: at}, err)
}

// LatestMessages reads the named rooms the request's profile holds.
func (s *server) LatestMessages(ctx context.Context, r *req[v1.LatestMessagesRequest]) (*resp[v1.LatestMessagesResponse], error) {
	rooms, err := s.profileSet(ctx, pc.ProtoToRoomSet(r.Msg.GetRoomIds(), false))
	if err != nil {
		return nil, rpcErr(err)
	}
	latest, err := s.Backend.LatestMessages(ctx, rooms.IDs)
	ids := make([]domain.RoomID, 0, len(latest))
	msgs := make([]domain.Message, 0, len(latest))
	for id := range latest {
		ids, msgs = append(ids, id), append(msgs, latest[id])
	}
	out := make(map[string]*v1.Message, len(msgs))
	named := s.Names.messages(ctx, msgs)
	for i := range named {
		out[string(ids[i])] = pc.MessageToProto(named[i])
	}
	return reply(&v1.LatestMessagesResponse{Latest: out}, err)
}

func (s *server) SetRoomArchived(ctx context.Context, r *req[v1.SetRoomArchivedRequest]) (*resp[v1.SetRoomArchivedResponse], error) {
	return reply(&v1.SetRoomArchivedResponse{}, s.Backend.SetRoomArchived(ctx, roomID(r.Msg.GetRoomId()), r.Msg.GetArchived()))
}

func (s *server) MarkRoomUnread(ctx context.Context, r *req[v1.MarkRoomUnreadRequest]) (*resp[v1.MarkRoomUnreadResponse], error) {
	room := roomID(r.Msg.GetRoomId())
	err := s.Backend.MarkRoomUnread(ctx, room, r.Msg.GetUnread())
	if err == nil {
		s.markInMesh(ctx, room, r.Msg.GetUnread())
	}
	return reply(&v1.MarkRoomUnreadResponse{}, err)
}

func (s *server) StarMessage(ctx context.Context, r *req[v1.StarMessageRequest]) (*resp[v1.StarMessageResponse], error) {
	err := s.Backend.StarMessage(ctx, roomID(r.Msg.GetRoomId()), eventID(r.Msg.GetEventId()), r.Msg.GetStarred())
	return reply(&v1.StarMessageResponse{}, err)
}

func (s *server) StarredIn(ctx context.Context, r *req[v1.StarredInRequest]) (*resp[v1.StarredInResponse], error) {
	ids, err := s.Backend.StarredIn(ctx, roomID(r.Msg.GetRoomId()))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, string(id))
	}
	return reply(&v1.StarredInResponse{EventIds: out}, err)
}

func (s *server) TagVerdicts(ctx context.Context, _ *req[v1.TagVerdictsRequest]) (*resp[v1.TagVerdictsResponse], error) {
	verdicts, err := s.Backend.TagVerdicts(ctx)
	verdicts = profileKeeps(s.profileHolds(ctx), verdicts, func(v domain.TagVerdict) domain.RoomID { return v.Room })
	return reply(&v1.TagVerdictsResponse{Verdicts: pc.VerdictsToProto(verdicts)}, err)
}

func (s *server) MarkTag(ctx context.Context, r *req[v1.MarkTagRequest]) (*resp[v1.MarkTagResponse], error) {
	if err := s.Backend.MarkTag(ctx, pc.ProtoToVerdict(r.Msg.GetVerdict())); err != nil {
		return nil, rpcErr(err)
	}
	s.Notifications.TagMarked(ctx)
	s.pokeVerdicts()
	return reply(&v1.MarkTagResponse{}, nil)
}

func (s *server) Starred(ctx context.Context, _ *req[v1.StarredRequest]) (*resp[v1.StarredResponse], error) {
	stars, err := s.Backend.Starred(ctx)
	stars = profileKeeps(s.profileHolds(ctx), stars, func(st domain.Star) domain.RoomID { return st.Room })
	return reply(&v1.StarredResponse{Messages: pc.StarsToProto(stars)}, err)
}

func (s *server) HiddenSenders(ctx context.Context, _ *req[v1.HiddenSendersRequest]) (*resp[v1.HiddenSendersResponse], error) {
	ids, err := s.Backend.HiddenSenders(ctx)
	return reply(&v1.HiddenSendersResponse{UserIds: ids}, err)
}

func (s *server) PersonVerdicts(ctx context.Context, _ *req[v1.PersonVerdictsRequest]) (*resp[v1.PersonVerdictsResponse], error) {
	verdicts, err := s.Backend.PersonVerdicts(ctx)
	return reply(&v1.PersonVerdictsResponse{Verdicts: pc.PersonVerdictsToProto(verdicts)}, err)
}

func (s *server) MarkPerson(ctx context.Context, r *req[v1.MarkPersonRequest]) (*resp[v1.MarkPersonResponse], error) {
	err := s.Backend.MarkPerson(ctx, pc.ProtoToPersonVerdict(r.Msg.GetVerdict()))
	s.pokeVerdicts()
	return reply(&v1.MarkPersonResponse{}, err)
}

func (s *server) Ignore(ctx context.Context, r *req[v1.IgnoreRequest]) (*resp[v1.IgnoreResponse], error) {
	return reply(&v1.IgnoreResponse{}, s.Backend.Ignore(ctx, r.Msg.GetMxid()))
}

func (s *server) Unignore(ctx context.Context, r *req[v1.UnignoreRequest]) (*resp[v1.UnignoreResponse], error) {
	return reply(&v1.UnignoreResponse{}, s.Backend.Unignore(ctx, r.Msg.GetMxid()))
}

func (s *server) Ignored(ctx context.Context, _ *req[v1.IgnoredRequest]) (*resp[v1.IgnoredResponse], error) {
	ids, err := s.Backend.Ignored(ctx)
	return reply(&v1.IgnoredResponse{Mxids: ids}, err)
}

func (s *server) RetagVerdicts(ctx context.Context, r *req[v1.RetagVerdictsRequest]) (*resp[v1.RetagVerdictsResponse], error) {
	s.retagInMesh(ctx, r.Msg.GetFrom(), r.Msg.GetTo()) // first: a retag cut off here is finished from the mesh
	return reply(&v1.RetagVerdictsResponse{}, s.Backend.RetagVerdicts(ctx, r.Msg.GetFrom(), r.Msg.GetTo()))
}

func (s *server) MarkRead(ctx context.Context, r *req[v1.MarkReadRequest]) (*resp[v1.MarkReadResponse], error) {
	room := roomID(r.Msg.GetRoomId())
	err := s.Backend.MarkRead(ctx, room, eventID(r.Msg.GetEventId()), r.Msg.GetPrivate())
	if err == nil {
		s.readInMesh(ctx, []domain.ReadPosition{{Room: room}})
	}
	return reply(&v1.MarkReadResponse{}, err)
}

// MarkRoomsRead runs under the daemon's lifetime: net/http cancels the request on
// client disconnect, which would leave the space half cleared.
func (s *server) MarkRoomsRead(ctx context.Context, r *req[v1.MarkRoomsReadRequest]) (*resp[v1.MarkRoomsReadResponse], error) {
	if s.lifetime != nil {
		ctx = s.lifetime
	}
	rooms := pc.StringsToRoomIDs(r.Msg.GetRoomIds())
	res, err := s.Backend.MarkRoomsRead(ctx, rooms, r.Msg.GetPrivate())
	if err == nil {
		of := make([]domain.ReadPosition, 0, len(rooms))
		for _, room := range rooms {
			of = append(of, domain.ReadPosition{Room: room})
		}
		s.readInMesh(ctx, of)
	}
	return reply(&v1.MarkRoomsReadResponse{
		Marked:     pc.ClampInt32(res.Marked),
		Skipped:    pc.ClampInt32(res.Skipped),
		Failed:     pc.ClampInt32(res.Failed),
		FirstError: res.FirstError,
	}, err)
}

// ── Space ──

func (s *server) Spaces(ctx context.Context, _ *req[v1.SpacesRequest]) (*resp[v1.SpacesResponse], error) {
	spaces, err := s.Backend.Spaces(ctx)
	return reply(&v1.SpacesResponse{Spaces: pc.SpacesToProto(s.profileSpaces(ctx, spaces))}, err)
}

func (s *server) RefreshSpaces(ctx context.Context, _ *req[v1.RefreshSpacesRequest]) (*resp[v1.RefreshSpacesResponse], error) {
	spaces, err := s.Backend.RefreshSpaces(ctx)
	if err == nil {
		s.Notifications.rails.bump() // the cache's spaces were written again
	}
	return reply(&v1.RefreshSpacesResponse{Spaces: pc.SpacesToProto(s.profileSpaces(ctx, spaces))}, err)
}

func (s *server) AddToSpace(ctx context.Context, r *req[v1.AddToSpaceRequest]) (*resp[v1.AddToSpaceResponse], error) {
	err := s.Backend.AddToSpace(ctx, domain.SpaceID(r.Msg.GetSpaceId()), roomID(r.Msg.GetRoomId()))
	return reply(&v1.AddToSpaceResponse{}, err)
}

func (s *server) RemoveFromSpace(ctx context.Context, r *req[v1.RemoveFromSpaceRequest]) (*resp[v1.RemoveFromSpaceResponse], error) {
	err := s.Backend.RemoveFromSpace(ctx, domain.SpaceID(r.Msg.GetSpaceId()), roomID(r.Msg.GetRoomId()))
	return reply(&v1.RemoveFromSpaceResponse{}, err)
}

// ── Timeline ──

func (s *server) MessageHistory(ctx context.Context, r *req[v1.MessageHistoryRequest]) (*resp[v1.MessageHistoryResponse], error) {
	revs, deletion, err := s.Backend.MessageHistory(ctx, roomID(r.Msg.GetRoomId()), eventID(r.Msg.GetEventId()))
	return reply(&v1.MessageHistoryResponse{
		Revisions: pc.RevisionsToProto(revs),
		Deletion:  pc.DeletionToProto(deletion),
	}, err)
}

func (s *server) CachedTimeline(ctx context.Context, r *req[v1.CachedTimelineRequest]) (*resp[v1.CachedTimelineResponse], error) {
	msgs, err := s.Backend.CachedTimeline(ctx, roomID(r.Msg.GetRoomId()))
	return reply(&v1.CachedTimelineResponse{Messages: pc.MessagesToProto(s.Names.messages(ctx, msgs))}, err)
}

func (s *server) Timeline(ctx context.Context, r *req[v1.TimelineRequest]) (*resp[v1.TimelineResponse], error) {
	page, err := s.Backend.Timeline(ctx, roomID(r.Msg.GetRoomId()), r.Msg.GetFrom(), int(r.Msg.GetLimit()))
	return reply(&v1.TimelineResponse{Page: pc.TimelinePageToProto(s.Names.page(ctx, page))}, err)
}

func (s *server) FetchEvent(ctx context.Context, r *req[v1.FetchEventRequest]) (*resp[v1.FetchEventResponse], error) {
	msg, err := s.Backend.FetchEvent(ctx, roomID(r.Msg.GetRoomId()), eventID(r.Msg.GetEventId()))
	return reply(&v1.FetchEventResponse{Message: pc.MessageToProto(s.Names.message(ctx, msg))}, err)
}

func (s *server) FetchEventSource(ctx context.Context, r *req[v1.FetchEventSourceRequest]) (*resp[v1.FetchEventSourceResponse], error) {
	src, err := s.Backend.FetchEventSource(ctx, roomID(r.Msg.GetRoomId()), eventID(r.Msg.GetEventId()))
	return reply(&v1.FetchEventSourceResponse{Source: src}, err)
}

func (s *server) Send(ctx context.Context, r *req[v1.SendRequest]) (*resp[v1.SendResponse], error) {
	id, err := s.Backend.Send(ctx, roomID(r.Msg.GetRoomId()), pc.ProtoToDraft(r.Msg.GetDraft()))
	return reply(&v1.SendResponse{EventId: string(id)}, err)
}

func (s *server) Redact(ctx context.Context, r *req[v1.RedactRequest]) (*resp[v1.RedactResponse], error) {
	err := s.Backend.Redact(ctx, roomID(r.Msg.GetRoomId()), eventID(r.Msg.GetEventId()), r.Msg.GetReason())
	return reply(&v1.RedactResponse{}, err)
}

func (s *server) SendTyping(ctx context.Context, r *req[v1.SendTypingRequest]) (*resp[v1.SendTypingResponse], error) {
	timeout := time.Duration(r.Msg.GetTimeoutMs()) * time.Millisecond
	return reply(&v1.SendTypingResponse{}, s.Backend.SendTyping(ctx, roomID(r.Msg.GetRoomId()), r.Msg.GetTyping(), timeout))
}

func (s *server) StartUpload(_ context.Context, r *req[v1.StartUploadRequest]) (*resp[v1.StartUploadResponse], error) {
	id, err := s.Uploads.start(r.Msg.GetName(), r.Msg.GetSize())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.StartUploadResponse{UploadId: id}), nil
}

func (s *server) PutUpload(_ context.Context, r *req[v1.PutUploadRequest]) (*resp[v1.PutUploadResponse], error) {
	if err := s.Uploads.put(r.Msg.GetUploadId(), r.Msg.GetOffset(), r.Msg.GetData()); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.PutUploadResponse{}), nil
}

// SendFile hands the backend a complete upload's staged file, under the name asked
// for or else the file's own, and removes the file once it is sent or failed.
func (s *server) SendFile(ctx context.Context, r *req[v1.SendFileRequest]) (*resp[v1.SendFileResponse], error) {
	path, own, done, err := s.Uploads.take(r.Msg.GetUploadId())
	if err != nil {
		return nil, err
	}
	defer done()
	var id domain.EventID
	if ms := r.Msg.GetVoiceMs(); ms > 0 {
		id, err = s.Backend.SendVoice(ctx, roomID(r.Msg.GetRoomId()), path, time.Duration(ms)*time.Millisecond, r.Msg.GetTxnId())
	} else {
		name := cmp.Or(r.Msg.GetName(), own)
		id, err = s.Backend.SendFile(ctx, roomID(r.Msg.GetRoomId()), path, name, r.Msg.GetCaption(), r.Msg.GetTxnId())
	}
	return reply(&v1.SendFileResponse{EventId: string(id)}, err)
}

// SavePicture keeps a complete upload's staged file as a picture, and removes the file.
func (s *server) SavePicture(ctx context.Context, r *req[v1.SavePictureRequest]) (*resp[v1.SavePictureResponse], error) {
	path, _, done, err := s.Uploads.take(r.Msg.GetUploadId())
	if err != nil {
		return nil, err
	}
	defer done()
	picture, err := s.Backend.SavePicture(ctx, path)
	return reply(&v1.SavePictureResponse{Picture: picture}, err)
}

// ── Unread ──

func (s *server) CachedUnread(ctx context.Context, _ *req[v1.CachedUnreadRequest]) (*resp[v1.CachedUnreadResponse], error) {
	unread, err := s.Backend.CachedUnread(ctx)
	if err != nil {
		return nil, rpcErr(err)
	}
	unread = profileKeeps(s.profileHolds(ctx), unread, func(u domain.Unread) domain.RoomID { return u.RoomID })
	unread, err = s.profileUnread(ctx, unread)
	return reply(&v1.CachedUnreadResponse{Unread: pc.UnreadsToProto(unread)}, err)
}

func (s *server) UnreadStream(ctx context.Context, _ *req[v1.UnreadStreamRequest], st *connect.ServerStream[v1.UnreadStreamResponse]) error {
	return serveStream(ctx, s.Streams.unread, st, func(u domain.Unread) *v1.UnreadStreamResponse {
		if holds := s.profileHolds(ctx); holds != nil && !holds(u.RoomID) {
			return nil
		}
		counted, err := s.profileUnread(ctx, []domain.Unread{u})
		if err != nil {
			// The room's count as everyone's hidden people leave it: off by the people
			// only this profile hides until the next count, never a message of theirs.
			s.Log.Warn("count a room's unread for the profile", "room", u.RoomID, "err", err)
			counted = []domain.Unread{u}
		}
		return &v1.UnreadStreamResponse{Unread: pc.UnreadToProto(counted[0])}
	})
}

// profileCounter is a backend that counts unread as a profile does: less what the
// people only it hides wrote (local.Service).
type profileCounter interface {
	ProfileUnread(ctx context.Context, unread []domain.Unread) ([]domain.Unread, error)
}

// profileUnread is unread as the request's profile counts it; a backend that cannot
// count so leaves it as it is.
func (s *server) profileUnread(ctx context.Context, unread []domain.Unread) ([]domain.Unread, error) {
	c, ok := s.Backend.(profileCounter)
	if !ok {
		return unread, nil
	}
	counted, err := c.ProfileUnread(ctx, unread)
	if err != nil {
		return nil, fmt.Errorf("count unread for the profile: %w", err)
	}
	return counted, nil
}

// ── Thread ──

func (s *server) ListThreads(ctx context.Context, r *req[v1.ListThreadsRequest]) (*resp[v1.ListThreadsResponse], error) {
	threads, err := s.Backend.ListThreads(ctx, roomID(r.Msg.GetRoomId()))
	return reply(&v1.ListThreadsResponse{Threads: pc.ThreadsToProto(s.Names.threads(ctx, threads))}, err)
}

func (s *server) ThreadPage(ctx context.Context, r *req[v1.ThreadPageRequest]) (*resp[v1.ThreadPageResponse], error) {
	page, err := s.Backend.ThreadPage(ctx, roomID(r.Msg.GetRoomId()),
		eventID(r.Msg.GetRoot()), r.Msg.GetFrom(), int(r.Msg.GetLimit()))
	return reply(&v1.ThreadPageResponse{Page: pc.TimelinePageToProto(s.Names.page(ctx, page))}, err)
}

func (s *server) MarkThreadRead(ctx context.Context, r *req[v1.MarkThreadReadRequest]) (*resp[v1.MarkThreadReadResponse], error) {
	room, root := roomID(r.Msg.GetRoomId()), eventID(r.Msg.GetRoot())
	err := s.Backend.MarkThreadRead(ctx, room, root, eventID(r.Msg.GetEventId()), r.Msg.GetPrivate())
	if err == nil {
		s.readInMesh(ctx, []domain.ReadPosition{{Room: room, Root: root}})
	}
	return reply(&v1.MarkThreadReadResponse{}, err)
}

// ── Reaction ──

func (s *server) CachedReactions(ctx context.Context, r *req[v1.CachedReactionsRequest]) (*resp[v1.CachedReactionsResponse], error) {
	rs, err := s.Backend.CachedReactions(ctx, roomID(r.Msg.GetRoomId()))
	return reply(&v1.CachedReactionsResponse{Reactions: pc.ReactionsToProto(rs)}, err)
}

// Reactions streams every room's reactions, or, to a client naming a profile, its
// profile's rooms'.
func (s *server) Reactions(ctx context.Context, _ *req[v1.ReactionsRequest], st *connect.ServerStream[v1.ReactionsResponse]) error {
	return serveStream(ctx, s.Streams.reactions, st, func(u domain.ReactionUpdate) *v1.ReactionsResponse {
		if holds := s.streamHolds(ctx); holds != nil && !holds(u.Reaction.RoomID) {
			return nil
		}
		return &v1.ReactionsResponse{Update: pc.ReactionUpdateToProto(u)}
	})
}

func (s *server) PollVoters(ctx context.Context, r *req[v1.PollVotersRequest]) (*resp[v1.PollVotersResponse], error) {
	voters, err := s.Backend.PollVoters(ctx, roomID(r.Msg.GetRoomId()), eventID(r.Msg.GetEventId()))
	return reply(pc.PollVotersToProto(s.Names.voters(ctx, roomID(r.Msg.GetRoomId()), voters)), err)
}

func (s *server) VotePoll(ctx context.Context, r *req[v1.VotePollRequest]) (*resp[v1.VotePollResponse], error) {
	err := s.Backend.VotePoll(ctx, roomID(r.Msg.GetRoomId()), eventID(r.Msg.GetEventId()), r.Msg.GetOptions())
	return reply(&v1.VotePollResponse{}, err)
}

func (s *server) CreatePoll(ctx context.Context, r *req[v1.CreatePollRequest]) (*resp[v1.CreatePollResponse], error) {
	id, err := s.Backend.CreatePoll(ctx, roomID(r.Msg.GetRoomId()), r.Msg.GetQuestion(), r.Msg.GetOptions(), r.Msg.GetMultiple())
	return reply(&v1.CreatePollResponse{EventId: string(id)}, err)
}

func (s *server) SendReaction(ctx context.Context, r *req[v1.SendReactionRequest]) (*resp[v1.SendReactionResponse], error) {
	err := s.Backend.SendReaction(ctx, roomID(r.Msg.GetRoomId()), eventID(r.Msg.GetTarget()), r.Msg.GetKey())
	return reply(&v1.SendReactionResponse{}, err)
}

func (s *server) ReactionRefusals(ctx context.Context, _ *req[v1.ReactionRefusalsRequest]) (*resp[v1.ReactionRefusalsResponse], error) {
	refusals, err := s.Backend.ReactionRefusals(ctx)
	return reply(&v1.ReactionRefusalsResponse{Refusals: pc.ReactionRefusalsToProto(refusals)}, err)
}

func (s *server) RecordReactionRefusal(ctx context.Context, r *req[v1.RecordReactionRefusalRequest]) (*resp[v1.RecordReactionRefusalResponse], error) {
	return reply(&v1.RecordReactionRefusalResponse{}, s.Backend.RecordReactionRefusal(ctx, r.Msg.GetProtocol(), r.Msg.GetEmoji()))
}

// ── Emoji ──

func (s *server) RecordEmoji(ctx context.Context, r *req[v1.RecordEmojiRequest]) (*resp[v1.RecordEmojiResponse], error) {
	err := s.Backend.RecordEmoji(ctx, domain.EmojiKind(r.Msg.GetKind()), roomID(r.Msg.GetRoomId()), r.Msg.GetEmoji())
	return reply(&v1.RecordEmojiResponse{}, err)
}

func (s *server) EmojiScores(ctx context.Context, r *req[v1.EmojiScoresRequest]) (*resp[v1.EmojiScoresResponse], error) {
	scores, err := s.Backend.EmojiScores(ctx, domain.EmojiKind(r.Msg.GetKind()), roomID(r.Msg.GetRoomId()),
		pc.StringsToRoomIDs(r.Msg.GetSpaceRooms()), r.Msg.GetScope())
	out := make(map[string]int32, len(scores))
	for emoji, score := range scores {
		out[emoji] = pc.ClampInt32(score)
	}
	return reply(&v1.EmojiScoresResponse{Scores: out}, err)
}

// ── Media ──

// thumbnails is a backend that hands over videos' thumbnails: kithd's router.
type thumbnails interface {
	LoadThumbnail(ctx context.Context, roomID domain.RoomID, eventID domain.EventID) ([]byte, error)
}

func (s *server) LoadImage(ctx context.Context, r *req[v1.LoadImageRequest]) (*resp[v1.LoadImageResponse], error) {
	room, event, side := roomID(r.Msg.GetRoomId()), eventID(r.Msg.GetEventId()), r.Msg.GetMaxSide()
	if t, ok := s.Backend.(thumbnails); ok && side > 0 {
		// A video's preview is its thumbnail, never the video fetched whole to fail.
		thumb, err := t.LoadThumbnail(ctx, room, event)
		switch {
		case errors.Is(err, domain.ErrNoThumbnail):
			return nil, connect.NewError(connect.CodeInvalidArgument, err)
		case err != nil:
			return reply(&v1.LoadImageResponse{}, err)
		case thumb != nil:
			if thumb, err = s.Preview(thumb, int(side)); err != nil {
				return nil, connect.NewError(connect.CodeInvalidArgument, err)
			}
			return reply(&v1.LoadImageResponse{Data: thumb}, nil)
		}
	}
	data, err := s.Backend.LoadImage(ctx, room, event)
	if err == nil && side > 0 {
		if data, err = s.Preview(data, int(side)); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err)
		}
	}
	return reply(&v1.LoadImageResponse{Data: data}, err)
}

func (s *server) LoadPicture(ctx context.Context, r *req[v1.LoadPictureRequest]) (*resp[v1.LoadPictureResponse], error) {
	data, err := s.Backend.LoadPicture(ctx, roomID(r.Msg.GetRoomId()), r.Msg.GetPerson())
	return reply(&v1.LoadPictureResponse{Data: data}, err)
}

// ── Member ──

func (s *server) Members(ctx context.Context, r *req[v1.MembersRequest]) (*resp[v1.MembersResponse], error) {
	members, err := s.Backend.Members(ctx, roomID(r.Msg.GetRoomId()), int(r.Msg.GetLimit()))
	return reply(&v1.MembersResponse{Members: pc.MembersToProto(s.Names.members(ctx, roomID(r.Msg.GetRoomId()), members))}, err)
}

func (s *server) RefreshMembers(ctx context.Context, r *req[v1.RefreshMembersRequest]) (*resp[v1.RefreshMembersResponse], error) {
	members, err := s.Backend.RefreshMembers(ctx, roomID(r.Msg.GetRoomId()))
	return reply(&v1.RefreshMembersResponse{Members: pc.MembersToProto(s.Names.members(ctx, roomID(r.Msg.GetRoomId()), members))}, err)
}

func (s *server) MentionCandidates(ctx context.Context, r *req[v1.MentionCandidatesRequest]) (*resp[v1.MentionCandidatesResponse], error) {
	members, err := s.Backend.MentionCandidates(ctx, roomID(r.Msg.GetRoomId()), int(r.Msg.GetLimit()))
	return reply(&v1.MentionCandidatesResponse{Members: pc.MembersToProto(s.Names.members(ctx, roomID(r.Msg.GetRoomId()), members))}, err)
}

func (s *server) SearchSenders(ctx context.Context, r *req[v1.SearchSendersRequest]) (*resp[v1.SearchSendersResponse], error) {
	rooms, err := s.profileSet(ctx, pc.ProtoToRoomSet(r.Msg.GetRoomIds(), r.Msg.GetAllRooms()))
	if err != nil {
		return nil, rpcErr(err)
	}
	senders, err := s.Backend.SearchSenders(ctx, rooms, int(r.Msg.GetLimit()))
	return reply(&v1.SearchSendersResponse{Members: pc.MembersToProto(s.Names.members(ctx, "", senders))}, err)
}

func (s *server) DirectCandidates(ctx context.Context, r *req[v1.DirectCandidatesRequest]) (*resp[v1.DirectCandidatesResponse], error) {
	members, err := s.Backend.DirectCandidates(ctx, int(r.Msg.GetLimit()))
	return reply(&v1.DirectCandidatesResponse{Members: pc.MembersToProto(s.Names.members(ctx, "", members))}, err)
}

func (s *server) SenderSlots(ctx context.Context, r *req[v1.SenderSlotsRequest]) (*resp[v1.SenderSlotsResponse], error) {
	slots, err := s.Backend.SenderSlots(ctx, roomID(r.Msg.GetRoomId()))
	return reply(&v1.SenderSlotsResponse{Slots: pc.SenderSlotsToProto(slots)}, err)
}

func (s *server) SenderPictures(ctx context.Context, r *req[v1.SenderPicturesRequest]) (*resp[v1.SenderPicturesResponse], error) {
	pictures, err := s.Backend.SenderPictures(ctx, roomID(r.Msg.GetRoomId()))
	return reply(&v1.SenderPicturesResponse{Pictures: pictures}, err)
}

func (s *server) SaveSenderSlots(ctx context.Context, r *req[v1.SaveSenderSlotsRequest]) (*resp[v1.SaveSenderSlotsResponse], error) {
	err := s.Backend.SaveSenderSlots(ctx, roomID(r.Msg.GetRoomId()), pc.ProtoToSenderSlots(r.Msg.GetSlots()))
	return reply(&v1.SaveSenderSlotsResponse{}, err)
}

// ── Membership ──

func (s *server) CachedInvites(ctx context.Context, _ *req[v1.CachedInvitesRequest]) (*resp[v1.CachedInvitesResponse], error) {
	invites, err := s.Backend.CachedInvites(ctx)
	return reply(&v1.CachedInvitesResponse{Invites: pc.RoomsToProto(s.Names.invites(ctx, s.profileRooms(ctx, invites)))}, err)
}

// Invites sends every frame, empty included: an empty set means the last
// invitation was answered.
func (s *server) Invites(ctx context.Context, _ *req[v1.InvitesRequest], st *connect.ServerStream[v1.InvitesResponse]) error {
	return serveStream(ctx, s.Streams.invites, st, func(rooms []domain.Room) *v1.InvitesResponse {
		return &v1.InvitesResponse{Invites: pc.RoomsToProto(s.Names.invites(ctx, s.profileRooms(ctx, rooms)))}
	})
}

func (s *server) JoinRoom(ctx context.Context, r *req[v1.JoinRoomRequest]) (*resp[v1.JoinRoomResponse], error) {
	id, err := s.Backend.JoinRoom(ctx, r.Msg.GetRoomIdOrAlias(), r.Msg.GetVia())
	return reply(&v1.JoinRoomResponse{RoomId: string(id)}, err)
}

func (s *server) KnockRoom(ctx context.Context, r *req[v1.KnockRoomRequest]) (*resp[v1.KnockRoomResponse], error) {
	id, err := s.Backend.KnockRoom(ctx, r.Msg.GetRoomIdOrAlias(), r.Msg.GetReason(), r.Msg.GetVia())
	return reply(&v1.KnockRoomResponse{RoomId: string(id)}, err)
}

func (s *server) BlockPerson(ctx context.Context, r *req[v1.BlockPersonRequest]) (*resp[v1.BlockPersonResponse], error) {
	return reply(&v1.BlockPersonResponse{}, s.Backend.BlockPerson(ctx, r.Msg.GetUserId()))
}

func (s *server) UnblockPerson(ctx context.Context, r *req[v1.UnblockPersonRequest]) (*resp[v1.UnblockPersonResponse], error) {
	return reply(&v1.UnblockPersonResponse{}, s.Backend.UnblockPerson(ctx, r.Msg.GetUserId()))
}

func (s *server) BlockedPeople(ctx context.Context, _ *req[v1.BlockedPeopleRequest]) (*resp[v1.BlockedPeopleResponse], error) {
	byNetwork, err := s.Backend.BlockedPeople(ctx)
	out := make([]*v1.NetworkBlocklist, 0, len(byNetwork))
	for net, ids := range byNetwork {
		out = append(out, &v1.NetworkBlocklist{Network: net.String(), UserIds: ids})
	}
	return reply(&v1.BlockedPeopleResponse{Lists: out}, err)
}

func (s *server) PublicRooms(ctx context.Context, r *req[v1.PublicRoomsRequest]) (*resp[v1.PublicRoomsResponse], error) {
	page, err := s.Backend.PublicRooms(ctx, domain.RoomOwner(r.Msg.GetOn()), r.Msg.GetServer(), r.Msg.GetSince())
	return reply(&v1.PublicRoomsResponse{
		Rooms:         pc.PublicRoomsToProto(page.Rooms),
		NextSince:     page.NextSince,
		TotalEstimate: pc.ClampInt32(page.TotalEstimate),
	}, err)
}

func (s *server) DeleteChat(ctx context.Context, r *req[v1.DeleteChatRequest]) (*resp[v1.DeleteChatResponse], error) {
	err := s.Backend.DeleteChat(ctx, roomID(r.Msg.GetRoomId()), r.Msg.GetForEveryone())
	return reply(&v1.DeleteChatResponse{}, err)
}

func (s *server) SignOut(ctx context.Context, r *req[v1.SignOutRequest]) (*resp[v1.SignOutResponse], error) {
	err := s.Backend.SignOut(ctx, domain.SpaceID(r.Msg.GetSpaceId()), r.Msg.GetForget())
	return reply(&v1.SignOutResponse{}, err)
}

func (s *server) LeaveRoom(ctx context.Context, r *req[v1.LeaveRoomRequest]) (*resp[v1.LeaveRoomResponse], error) {
	return reply(&v1.LeaveRoomResponse{}, s.Backend.LeaveRoom(ctx, roomID(r.Msg.GetRoomId())))
}

func (s *server) InviteUser(ctx context.Context, r *req[v1.InviteUserRequest]) (*resp[v1.InviteUserResponse], error) {
	return reply(&v1.InviteUserResponse{}, s.Backend.InviteUser(ctx, roomID(r.Msg.GetRoomId()), r.Msg.GetUserId()))
}

func (s *server) KickUser(ctx context.Context, r *req[v1.KickUserRequest]) (*resp[v1.KickUserResponse], error) {
	return reply(&v1.KickUserResponse{}, s.Backend.KickUser(ctx, roomID(r.Msg.GetRoomId()), r.Msg.GetUserId(), r.Msg.GetReason()))
}

func (s *server) BanUser(ctx context.Context, r *req[v1.BanUserRequest]) (*resp[v1.BanUserResponse], error) {
	return reply(&v1.BanUserResponse{}, s.Backend.BanUser(ctx, roomID(r.Msg.GetRoomId()), r.Msg.GetUserId(), r.Msg.GetReason()))
}

func (s *server) UnbanUser(ctx context.Context, r *req[v1.UnbanUserRequest]) (*resp[v1.UnbanUserResponse], error) {
	return reply(&v1.UnbanUserResponse{}, s.Backend.UnbanUser(ctx, roomID(r.Msg.GetRoomId()), r.Msg.GetUserId()))
}

// CreateRoom returns the ID even alongside an error (the room exists but a later step
// failed); Connect cannot carry both, so the error travels as Warning.
func (s *server) CreateRoom(ctx context.Context, r *req[v1.CreateRoomRequest]) (*resp[v1.CreateRoomResponse], error) {
	id, err := s.Backend.CreateRoom(ctx, domain.NewRoom{
		Name:      r.Msg.GetName(),
		Space:     r.Msg.GetSpace(),
		Encrypted: r.Msg.GetEncrypted(),
		Public:    r.Msg.GetPublic(),
		Parent:    domain.SpaceID(r.Msg.GetParent()),
		Invite:    r.Msg.GetInvite(),
		Direct:    r.Msg.GetDirect(),
		On:        domain.RoomOwner(r.Msg.GetOn()),
		Kind:      domain.ChatKind(r.Msg.GetKind()),
	})
	if err != nil && id == "" {
		return nil, rpcErr(err)
	}
	out := &v1.CreateRoomResponse{RoomId: string(id)}
	if err != nil {
		out.Warning = err.Error()
	}
	return connect.NewResponse(out), nil
}

// ── Search ──

func (s *server) SearchMessages(ctx context.Context, r *req[v1.SearchMessagesRequest]) (*resp[v1.SearchMessagesResponse], error) {
	search := pc.ProtoToSearchRequest(r.Msg)
	rooms, err := s.profileSet(ctx, search.Rooms)
	if err != nil {
		return nil, rpcErr(err)
	}
	search.Rooms = rooms
	hits, err := s.Backend.SearchMessages(ctx, search)
	return reply(&v1.SearchMessagesResponse{Hits: pc.SearchHitsToProto(s.Names.hits(ctx, hits))}, err)
}

func (s *server) CompleteWord(ctx context.Context, r *req[v1.CompleteWordRequest]) (*resp[v1.CompleteWordResponse], error) {
	candidates, err := s.Backend.CompleteWord(ctx, pc.ProtoToCompleteRequest(r.Msg))
	return reply(&v1.CompleteWordResponse{Candidates: pc.WordCandidatesToProto(candidates)}, err)
}

func (s *server) ModelTask(ctx context.Context, r *req[v1.ModelTaskRequest]) (*resp[v1.ModelTaskResponse], error) {
	result, err := s.Backend.ModelTask(ctx, pc.ProtoToModelRequest(r.Msg))
	return reply(pc.ModelResultToProto(result), err)
}

func (s *server) ReplaceDraft(ctx context.Context, r *req[v1.ReplaceDraftRequest]) (*resp[v1.ReplaceDraftResponse], error) {
	draft, over := pc.ProtoToStoredDraft(r.Msg.GetDraft()), pc.ProtoToStoredDraft(r.Msg.GetOver())
	var answer v1.ReplaceDraftResponse
	var err error
	s.oweDraft(ctx, draft) // before the save, so a write of it is owed however kithd stops
	if !r.Msg.GetRebase() {
		answer.Saved, err = s.Backend.ReplaceDraft(ctx, draft, over)
	} else {
		// A window's write is rebased here, so every client keeps another writer's words alike.
		var stored domain.StoredDraft
		stored, answer.Added, err = s.Backend.RebaseDraft(ctx, draft, over, pc.ProtoToStoredDrafts(r.Msg.GetUnanswered()))
		answer.Saved = err == nil
		if !stored.Empty() {
			answer.Stored = pc.StoredDraftToProto(stored)
		}
	}
	s.savedDraft(draft)
	if answer.GetSaved() {
		s.Notifications.rails.restate() // a draft is a room's state
		s.Streams.DraftsChanged()       // every window reads it again
	}
	return reply(&answer, err)
}

func (s *server) Accounts(ctx context.Context, _ *req[v1.AccountsRequest]) (*resp[v1.AccountsResponse], error) {
	accounts, err := s.Backend.Accounts(ctx)
	return reply(&v1.AccountsResponse{Accounts: pc.AccountsToProto(accounts)}, err)
}

func (s *server) ChatOffers(ctx context.Context, _ *req[v1.ChatOffersRequest]) (*resp[v1.ChatOffersResponse], error) {
	offers, err := s.Backend.ChatOffers(ctx)
	return reply(&v1.ChatOffersResponse{Offers: pc.ChatOffersToProto(offers)}, err)
}

// ResolveLink answers the chat a link names; to a client naming a profile, only a chat
// the profile holds or one kithd does not (the account is not in it yet).
func (s *server) ResolveLink(ctx context.Context, r *req[v1.ResolveLinkRequest]) (*resp[v1.ResolveLinkResponse], error) {
	target, err := s.Backend.ResolveLink(ctx, r.Msg.GetUri(), domain.RoomOwner(r.Msg.GetOn()))
	if err != nil {
		return nil, rpcErr(err)
	}
	if room := target.Room.ID; room != "" && namedProfile(ctx) {
		if err := s.reachOf(ctx).admit(ctx, naming{aJoin, string(room)}); err != nil {
			return nil, err
		}
	}
	return reply(pc.LinkTargetToProto(target), nil)
}

func (s *server) JoinLink(ctx context.Context, r *req[v1.JoinLinkRequest]) (*resp[v1.JoinLinkResponse], error) {
	id, err := s.Backend.JoinLink(ctx, r.Msg.GetUri(), domain.RoomOwner(r.Msg.GetOn()))
	return reply(&v1.JoinLinkResponse{RoomId: string(id)}, err)
}

func (s *server) LoginNetworks(ctx context.Context, _ *req[v1.LoginNetworksRequest]) (*resp[v1.LoginNetworksResponse], error) {
	networks, err := s.Logins.LoginNetworks(ctx)
	return reply(&v1.LoginNetworksResponse{Networks: loginNetworksToProto(networks)}, err)
}

func (s *server) BeginLogin(ctx context.Context, r *req[v1.BeginLoginRequest]) (*resp[v1.BeginLoginResponse], error) {
	step, err := s.Logins.BeginLogin(ctx, r.Msg.GetNetwork(), r.Msg.GetAccount())
	return reply(&v1.BeginLoginResponse{Step: loginStepToProto(step)}, err)
}

func (s *server) AnswerLogin(ctx context.Context, r *req[v1.AnswerLoginRequest]) (*resp[v1.AnswerLoginResponse], error) {
	step, err := s.Logins.AnswerLogin(ctx, r.Msg.GetLogin(), r.Msg.GetValues())
	return reply(&v1.AnswerLoginResponse{Step: loginStepToProto(step)}, err)
}

func (s *server) CancelLogin(ctx context.Context, r *req[v1.CancelLoginRequest]) (*resp[v1.CancelLoginResponse], error) {
	return reply(&v1.CancelLoginResponse{}, s.Logins.CancelLogin(ctx, r.Msg.GetLogin()))
}

func (s *server) InsteadLogin(ctx context.Context, r *req[v1.InsteadLoginRequest]) (*resp[v1.InsteadLoginResponse], error) {
	return reply(&v1.InsteadLoginResponse{}, s.Logins.InsteadLogin(ctx, r.Msg.GetLogin()))
}

func sendFrame[T any](st *connect.ServerStream[T], frame *T) error {
	if err := st.Send(frame); err != nil {
		return rpcErr(fmt.Errorf("send stream frame: %w", err))
	}
	return nil
}

func (s *server) Drafts(ctx context.Context, _ *req[v1.DraftsRequest]) (*resp[v1.DraftsResponse], error) {
	drafts, err := s.Backend.Drafts(ctx)
	drafts = profileKeeps(s.profileHolds(ctx), drafts, func(d domain.StoredDraft) domain.RoomID { return d.RoomID })
	return reply(&v1.DraftsResponse{Drafts: pc.StoredDraftsToProto(drafts)}, err)
}

func (s *server) RoomsWith(ctx context.Context, r *req[v1.RoomsWithRequest]) (*resp[v1.RoomsWithResponse], error) {
	in, err := s.profileSet(ctx, pc.ProtoToRoomSet(r.Msg.GetRoomIds(), r.Msg.GetAllRooms()))
	if err != nil {
		return nil, rpcErr(err)
	}
	rooms, err := s.Backend.RoomsWith(ctx, r.Msg.GetUserIds(), in, int(r.Msg.GetLimit()))
	return reply(&v1.RoomsWithResponse{Rooms: pc.RoomsToProto(rooms)}, err)
}

func (s *server) MessagesAround(ctx context.Context, r *req[v1.MessagesAroundRequest]) (*resp[v1.MessagesAroundResponse], error) {
	msgs, err := s.Backend.MessagesAround(ctx, roomID(r.Msg.GetRoomId()), eventID(r.Msg.GetEventId()),
		int(r.Msg.GetBefore()), int(r.Msg.GetAfter()))
	return reply(&v1.MessagesAroundResponse{Messages: pc.MessagesToProto(s.Names.messages(ctx, msgs))}, err)
}

func (s *server) MessagesFrom(ctx context.Context, r *req[v1.MessagesFromRequest]) (*resp[v1.MessagesFromResponse], error) {
	said := pc.ProtoToSaidRequest(r.Msg)
	rooms, err := s.profileSet(ctx, said.Rooms)
	if err != nil {
		return nil, rpcErr(err)
	}
	said.Rooms = rooms
	msgs, err := s.Backend.MessagesFrom(ctx, said)
	return reply(&v1.MessagesFromResponse{Messages: pc.MessagesToProto(s.Names.messages(ctx, msgs))}, err)
}

func (s *server) MessageCounts(ctx context.Context, r *req[v1.MessageCountsRequest]) (*resp[v1.MessageCountsResponse], error) {
	people := make([][]string, len(r.Msg.GetPeople()))
	for i, p := range r.Msg.GetPeople() {
		people[i] = p.GetIds()
	}
	counts, err := s.Backend.MessageCounts(ctx, people)
	out := make([]int64, len(counts))
	for i, n := range counts {
		out[i] = int64(n)
	}
	return reply(&v1.MessageCountsResponse{Counts: out}, err)
}

// RoomEncryption answers with the encrypted subset; the backend has already
// reported unknown rooms as encrypted.
func (s *server) RoomEncryption(ctx context.Context, r *req[v1.RoomEncryptionRequest]) (*resp[v1.RoomEncryptionResponse], error) {
	rooms := pc.StringsToRoomIDs(r.Msg.GetRoomIds())
	state, err := s.Backend.RoomEncryption(ctx, rooms)
	var encrypted []string
	for _, room := range rooms {
		if state[room] {
			encrypted = append(encrypted, string(room))
		}
	}
	return reply(&v1.RoomEncryptionResponse{EncryptedRoomIds: encrypted}, err)
}

// ── Sync ──

// Follow hands a link to one window (windows.follow), now if it listens, else when its
// link stream opens. The link's chat is looked for among the cached rooms; one not
// found (an alias, an invite) goes to the window used last. Delivered is false only
// with no window; `kith --open` then starts one. A web link kith does not follow
// (domain.Followable over every cached room, whichever profile holds it) goes to none.
func (s *server) Follow(ctx context.Context, r *req[v1.FollowRequest]) (*resp[v1.FollowResponse], error) {
	uri := r.Msg.GetUri()
	rooms, err := s.Backend.Rooms(ctx)
	if err != nil {
		s.Log.Warn("follow a link: read the rooms failed; it goes to the window used last", "err", err)
	}
	if domain.OpenableLink(uri) && !domain.Followable(uri, rooms) {
		return connect.NewResponse(&v1.FollowResponse{Web: true}), nil
	}
	found := domain.LinkedRooms(uri, rooms)
	linked := make([]domain.RoomID, len(found))
	for i := range found {
		linked[i] = found[i].ID
	}
	holds := func(profile string, room domain.RoomID) bool {
		p, err := s.Notifications.Profile(profile)
		return err == nil && p.Holds(s.Notifications.scope.Facts(ctx, room))
	}
	return connect.NewResponse(&v1.FollowResponse{Delivered: s.windows.follow(uri, s.deviceOf(ctx), linked, holds)}), nil
}

// Present records the room a window has open and that it was used now.
func (s *server) Present(_ context.Context, r *req[v1.PresentRequest]) (*resp[v1.PresentResponse], error) {
	if s.windows.present(r.Msg.GetClient(), roomID(r.Msg.GetOpenRoomId()), time.Now()) {
		s.drafts.poke() // a room left: its draft is written now
	}
	return connect.NewResponse(&v1.PresentResponse{}), nil
}

// Changed streams what changed in the daemon (a network's rooms, an account's state).
func (s *server) Changed(ctx context.Context, _ *req[v1.ChangedRequest], st *connect.ServerStream[v1.ChangedResponse]) error {
	return serveStream(ctx, s.Streams.changes, st, func(c change) *v1.ChangedResponse {
		if c.profile != "" && !strings.EqualFold(c.profile, s.requestProfile(ctx)) {
			return nil // another profile's rail
		}
		return &v1.ChangedResponse{Change: pc.ChangeToProto(c.what)}
	})
}

// FollowStream hands this window the links Follow picks it for, each with the chats it
// names in the window's profile.
func (s *server) FollowStream(ctx context.Context, r *req[v1.FollowStreamRequest], st *connect.ServerStream[v1.FollowStreamResponse]) error {
	wake, take, release := s.windows.listen(r.Msg.GetClient(), s.deviceOf(ctx), s.requestProfile(ctx))
	defer release()
	// Headers now, as serveStream sends them: the client bounds its wait for them.
	if err := st.Send(nil); err != nil {
		return rpcErr(fmt.Errorf("open stream: %w", err))
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-wake:
			if uri := take(); uri != "" {
				if err := sendFrame(st, &v1.FollowStreamResponse{Uri: uri, Chats: s.linkedChats(ctx, uri)}); err != nil {
					return err
				}
			}
		}
	}
}

// linkedChats is the chats uri names among the request's profile's rooms, and the
// message in each it names; none when the rooms cannot be read.
func (s *server) linkedChats(ctx context.Context, uri string) []*v1.LinkedChat {
	rooms, err := s.Backend.Rooms(ctx)
	if err != nil {
		s.Log.Warn("follow a link: read the rooms failed; it names no chat", "err", err)
		return nil
	}
	found := domain.LinkedRooms(uri, s.profileRooms(ctx, rooms))
	chats := make([]*v1.LinkedChat, len(found))
	for i := range found {
		chats[i] = &v1.LinkedChat{RoomId: string(found[i].ID), EventId: string(domain.LinkedMessage(uri, found[i].ID))}
	}
	return chats
}

// ActivityStream streams every room's typing, or, to a client naming a profile, its
// profile's rooms'.
func (s *server) ActivityStream(ctx context.Context, _ *req[v1.ActivityStreamRequest], st *connect.ServerStream[v1.ActivityStreamResponse]) error {
	return serveStream(ctx, s.Streams.activity, st, func(a domain.Activity) *v1.ActivityStreamResponse {
		if holds := s.streamHolds(ctx); holds != nil && !holds(a.RoomID) {
			return nil
		}
		return &v1.ActivityStreamResponse{Activity: pc.ActivityToProto(s.Names.activity(ctx, a))}
	})
}

// ── Verification ──

func (s *server) Verifications(ctx context.Context, _ *req[v1.VerificationsRequest], st *connect.ServerStream[v1.VerificationsResponse]) error {
	return serveStream(ctx, s.Streams.verifications, st, func(v domain.Verification) *v1.VerificationsResponse {
		return &v1.VerificationsResponse{Verification: pc.VerificationToProto(v)}
	})
}

func (s *server) StartVerification(ctx context.Context, r *req[v1.StartVerificationRequest]) (*resp[v1.StartVerificationResponse], error) {
	txnID, err := s.Backend.StartVerification(ctx, domain.RoomOwner(r.Msg.GetOn()))
	return reply(&v1.StartVerificationResponse{TxnId: txnID}, err)
}

func (s *server) VerifyPerson(ctx context.Context, r *req[v1.VerifyPersonRequest]) (*resp[v1.VerifyPersonResponse], error) {
	txnID, err := s.Backend.VerifyPerson(ctx, roomID(r.Msg.GetRoomId()))
	return reply(&v1.VerifyPersonResponse{TxnId: txnID}, err)
}

func (s *server) AcceptVerification(ctx context.Context, r *req[v1.AcceptVerificationRequest]) (*resp[v1.AcceptVerificationResponse], error) {
	txn := r.Msg.GetTxnId()
	return reply(&v1.AcceptVerificationResponse{}, s.answer(txn, domain.VerificationAccepted, func() error {
		return s.Backend.AcceptVerification(ctx, txn)
	}))
}

func (s *server) ConfirmSAS(ctx context.Context, r *req[v1.ConfirmSASRequest]) (*resp[v1.ConfirmSASResponse], error) {
	txn := r.Msg.GetTxnId()
	return reply(&v1.ConfirmSASResponse{}, s.answer(txn, domain.VerificationConfirmed, func() error {
		return s.Backend.ConfirmSAS(ctx, txn)
	}))
}

// answer sends one client's answer to a step of verification txn (step names it:
// accepted or confirmed), unless a client's answer to it came first; given, every
// client is told, so none offers to answer it again. Every client is shown each
// request and its emoji, so a TUI and a desktop window can both answer one, and a
// second answer would be sent too: a second confirm sends a second MAC, which the
// other device cancels the verification on.
func (s *server) answer(txn string, step domain.VerificationKind, send func() error) error {
	if !s.answers.claim(txn, step) {
		return fmt.Errorf("daemon: verification %s: %w", txn, api.ErrAnswered)
	}
	if err := send(); err != nil {
		s.answers.release(txn, step) // not given: it may be sent again
		return err
	}
	s.Streams.verifications.broadcast(domain.Verification{Kind: step, TxnID: txn})
	return nil
}

func (s *server) CancelVerification(ctx context.Context, r *req[v1.CancelVerificationRequest]) (*resp[v1.CancelVerificationResponse], error) {
	return reply(&v1.CancelVerificationResponse{}, s.Backend.CancelVerification(ctx, r.Msg.GetTxnId()))
}

// ── Maintenance ──

// Status answers before the daemon is ready: clients poll it while waiting.
func (s *server) Status(ctx context.Context, _ *req[v1.StatusRequest]) (*resp[v1.StatusResponse], error) {
	return connect.NewResponse(s.status(ctx)), nil
}

func (s *server) status(ctx context.Context) *v1.StatusResponse {
	ready, syncedAt, lastErr := s.State.Snapshot()
	out := &v1.StatusResponse{Ready: ready, LastError: lastErr, Version: s.Version, Priority: s.State.Priority()}
	if !syncedAt.IsZero() {
		out.SyncedAt = timestamppb.New(syncedAt)
	}
	networks := s.State.Networks(ctx, time.Now())
	for i := range networks {
		n := &networks[i]
		row := &v1.NetworkStatus{
			Network: n.Network, Account: n.Account, Phase: phaseToProto(n.Phase), Detail: n.Detail,
			CaughtUp: n.CaughtUp, NotOurs: n.NotOurs, KeysReady: n.KeysReady, Standby: n.Standby, HeldBy: n.HeldBy,
		}
		if !n.At.IsZero() {
			row.OnlineAt = timestamppb.New(n.At)
		}
		if !n.AliveAt.IsZero() {
			row.AliveAt = timestamppb.New(n.AliveAt)
		}
		out.Networks = append(out.Networks, row)
	}
	if dir, why := s.BackupWarning.Current(); dir != "" {
		out.BackupWarning = &v1.BackupWarning{Dir: dir, Why: why}
	}
	return out
}

// beatEvery is how often Beat sends the status when nothing changed (design-clients.md,
// Heartbeat per network).
const beatEvery = 30 * time.Second

// Beat sends the status at once, then every beatEvery and whenever an account changed.
func (s *server) Beat(ctx context.Context, _ *req[v1.BeatRequest], st *connect.ServerStream[v1.BeatResponse]) error {
	id, changes := s.Streams.changes.subscribeWith(subBuffer)
	defer s.Streams.changes.release(id)
	tick := time.NewTicker(beatEvery)
	defer tick.Stop()
	for {
		if err := st.Send(&v1.BeatResponse{Status: s.status(ctx)}); err != nil {
			return rpcErr(fmt.Errorf("send a beat: %w", err))
		}
	beat:
		for {
			select {
			case <-ctx.Done():
				return nil
			case c, ok := <-changes:
				if !ok {
					return nil
				}
				if c.what == domain.ChangeAccounts {
					break beat
				}
			case <-tick.C:
				break beat
			}
		}
	}
}

// DismissBackupWarning stops the backup folder warning for the folder named.
func (s *server) DismissBackupWarning(_ context.Context, r *req[v1.DismissBackupWarningRequest]) (*resp[v1.DismissBackupWarningResponse], error) {
	return reply(&v1.DismissBackupWarningResponse{}, s.BackupWarning.Dismiss(r.Msg.GetDir()))
}

func phaseToProto(p Phase) v1.NetworkPhase {
	switch p {
	case PhaseLoggedOut:
		return v1.NetworkPhase_NETWORK_PHASE_LOGGED_OUT
	case PhaseConnecting:
		return v1.NetworkPhase_NETWORK_PHASE_CONNECTING
	case PhaseOnline:
		return v1.NetworkPhase_NETWORK_PHASE_ONLINE
	case PhaseFailed:
		return v1.NetworkPhase_NETWORK_PHASE_FAILED
	default:
		return v1.NetworkPhase_NETWORK_PHASE_UNSPECIFIED
	}
}

func (s *server) Selves(ctx context.Context, _ *req[v1.SelvesRequest]) (*resp[v1.SelvesResponse], error) {
	ids, err := s.Backend.Selves(ctx)
	return reply(&v1.SelvesResponse{Ids: ids}, err)
}

func (s *server) Directory(ctx context.Context, _ *req[v1.DirectoryRequest]) (*resp[v1.DirectoryResponse], error) {
	dir, err := s.Backend.Directory(ctx)
	return reply(pc.DirectoryToProto(dir), err)
}

// protoToPhase maps a wire phase to a Phase; one this build does not know is 0.
func protoToPhase(p v1.NetworkPhase) Phase {
	switch p {
	case v1.NetworkPhase_NETWORK_PHASE_LOGGED_OUT:
		return PhaseLoggedOut
	case v1.NetworkPhase_NETWORK_PHASE_CONNECTING:
		return PhaseConnecting
	case v1.NetworkPhase_NETWORK_PHASE_ONLINE:
		return PhaseOnline
	case v1.NetworkPhase_NETWORK_PHASE_FAILED:
		return PhaseFailed
	case v1.NetworkPhase_NETWORK_PHASE_UNSPECIFIED:
	}
	return 0
}

func (s *server) ClearCache(ctx context.Context, _ *req[v1.ClearCacheRequest]) (*resp[v1.ClearCacheResponse], error) {
	return reply(&v1.ClearCacheResponse{}, s.Backend.ClearCache(ctx))
}

func (s *server) RestoreKeyBackup(ctx context.Context, r *req[v1.RestoreKeyBackupRequest]) (*resp[v1.RestoreKeyBackupResponse], error) {
	keys, err := s.Backend.RestoreKeyBackup(ctx, domain.RoomOwner(r.Msg.GetOn()), r.Msg.GetSecret())
	return reply(&v1.RestoreKeyBackupResponse{Keys: int64(keys)}, err)
}

func (s *server) ExportRoomKeys(ctx context.Context, r *req[v1.ExportRoomKeysRequest]) (*resp[v1.ExportRoomKeysResponse], error) {
	data, err := s.Backend.ExportRoomKeys(ctx, domain.RoomOwner(r.Msg.GetOn()), r.Msg.GetPassphrase())
	return reply(&v1.ExportRoomKeysResponse{Data: data}, err)
}

func (s *server) ImportRoomKeys(ctx context.Context, r *req[v1.ImportRoomKeysRequest]) (*resp[v1.ImportRoomKeysResponse], error) {
	imported, total, err := s.Backend.ImportRoomKeys(ctx, domain.RoomOwner(r.Msg.GetOn()), r.Msg.GetPassphrase(), r.Msg.GetData())
	return reply(&v1.ImportRoomKeysResponse{Imported: int64(imported), Total: int64(total)}, err)
}

func (s *server) MatrixSessions(ctx context.Context, r *req[v1.MatrixSessionsRequest]) (*resp[v1.MatrixSessionsResponse], error) {
	sessions, err := s.Backend.MatrixSessions(ctx, domain.RoomOwner(r.Msg.GetOn()))
	return reply(&v1.MatrixSessionsResponse{Sessions: pc.MatrixSessionsToProto(sessions)}, err)
}

func (s *server) RenameMatrixSession(ctx context.Context, r *req[v1.RenameMatrixSessionRequest]) (*resp[v1.RenameMatrixSessionResponse], error) {
	err := s.Backend.RenameMatrixSession(ctx, domain.RoomOwner(r.Msg.GetOn()), r.Msg.GetId(), r.Msg.GetName())
	return reply(&v1.RenameMatrixSessionResponse{}, err)
}

func (s *server) SignOutMatrixSessions(ctx context.Context, r *req[v1.SignOutMatrixSessionsRequest]) (*resp[v1.SignOutMatrixSessionsResponse], error) {
	err := s.Backend.SignOutMatrixSessions(ctx, domain.RoomOwner(r.Msg.GetOn()), r.Msg.GetIds(), r.Msg.GetPassword())
	return reply(&v1.SignOutMatrixSessionsResponse{}, err)
}

// BootstrapKeyBackup reports a failure after the recovery key exists in Incomplete,
// not as an error, so the key is never lost.
func (s *server) BootstrapKeyBackup(ctx context.Context, r *req[v1.BootstrapKeyBackupRequest]) (*resp[v1.BootstrapKeyBackupResponse], error) {
	made, err := s.Backend.BootstrapKeyBackup(ctx, domain.RoomOwner(r.Msg.GetOn()), r.Msg.GetPassword())
	return reply(pc.KeyBackupToProto(made), err)
}

// DetectLanguages asked for what is owed answers only when it is, taking it; owed again
// if the detection fails.
func (s *server) DetectLanguages(ctx context.Context, r *req[v1.DetectLanguagesRequest]) (*resp[v1.DetectLanguagesResponse], error) {
	owed := r.Msg.GetOwed()
	if owed && !s.Languages.take() {
		return reply(&v1.DetectLanguagesResponse{}, nil)
	}
	found, err := s.Backend.DetectLanguages(ctx)
	if err != nil && owed {
		s.Languages.restore()
	}
	return reply(pc.SpellSuggestionToProto(found), err)
}

func (s *server) InstallDictionary(ctx context.Context, r *req[v1.InstallDictionaryRequest]) (*resp[v1.InstallDictionaryResponse], error) {
	return reply(&v1.InstallDictionaryResponse{}, s.Backend.InstallDictionary(ctx, r.Msg.GetTag()))
}

func (s *server) InstallFrequencies(ctx context.Context, r *req[v1.InstallFrequenciesRequest]) (*resp[v1.InstallFrequenciesResponse], error) {
	return reply(&v1.InstallFrequenciesResponse{}, s.Backend.InstallFrequencies(ctx, r.Msg.GetTag()))
}

func (s *server) DetectModel(ctx context.Context, _ *req[v1.DetectModelRequest]) (*resp[v1.DetectModelResponse], error) {
	found, err := s.Backend.DetectModel(ctx)
	return reply(pc.ModelSuggestionToProto(found), err)
}

func (s *server) InstallModel(ctx context.Context, r *req[v1.InstallModelRequest]) (*resp[v1.InstallModelResponse], error) {
	return reply(&v1.InstallModelResponse{}, s.Backend.InstallModel(ctx, r.Msg.GetTag()))
}

func (s *server) CheckSpelling(ctx context.Context, r *req[v1.CheckSpellingRequest]) (*resp[v1.CheckSpellingResponse], error) {
	found, err := s.Backend.CheckSpelling(ctx, r.Msg.GetText())
	return reply(&v1.CheckSpellingResponse{Misspellings: pc.MisspellingsToProto(found)}, err)
}

func (s *server) LearnWord(ctx context.Context, r *req[v1.LearnWordRequest]) (*resp[v1.LearnWordResponse], error) {
	return reply(&v1.LearnWordResponse{}, s.Backend.LearnWord(ctx, r.Msg.GetWord(), r.Msg.GetForever()))
}

func (s *server) AllowRareWord(ctx context.Context, r *req[v1.AllowRareWordRequest]) (*resp[v1.AllowRareWordResponse], error) {
	return reply(&v1.AllowRareWordResponse{}, s.Backend.AllowRareWord(ctx, r.Msg.GetWord()))
}

// ── Notification ──

func invalid(msg string) error {
	return connect.NewError(connect.CodeInvalidArgument, errors.New("daemon: set dnd: "+msg))
}

// SetDND refuses a rule that changes nothing or has already lapsed.
func (s *server) SetDND(_ context.Context, r *req[v1.SetDNDRequest]) (*resp[v1.SetDNDResponse], error) {
	if r.Msg.GetRule() == nil {
		return nil, invalid("no rule given; say what to silence")
	}
	rule := pc.TempRuleFromProto(r.Msg.GetRule())
	if rule.Show == nil && rule.Ring == nil {
		return nil, invalid("the rule changes nothing; set show or ring")
	}
	if !rule.Until.IsZero() && !time.Now().Before(rule.Until) {
		return nil, invalid("that deadline has already passed")
	}
	return connect.NewResponse(&v1.SetDNDResponse{Rules: pc.TempRulesToProto(s.Notifications.SetDND(rule))}), nil
}

func (s *server) ClearDND(_ context.Context, r *req[v1.ClearDNDRequest]) (*resp[v1.ClearDNDResponse], error) {
	var left notify.Temps
	if r.Msg.GetAll() {
		left = s.Notifications.ClearAllDND()
	} else {
		left = s.Notifications.ClearDND(r.Msg.GetMatch(), r.Msg.GetSender())
	}
	return connect.NewResponse(&v1.ClearDNDResponse{Rules: pc.TempRulesToProto(left)}), nil
}

func (s *server) DND(_ context.Context, _ *req[v1.DNDRequest]) (*resp[v1.DNDResponse], error) {
	return connect.NewResponse(&v1.DNDResponse{Rules: pc.TempRulesToProto(s.Notifications.DND())}), nil
}

func (s *server) RescanFilters(ctx context.Context, r *req[v1.RescanFiltersRequest]) (*resp[v1.RescanFiltersResponse], error) {
	var since time.Time
	if ms := r.Msg.GetSinceUnixMs(); ms > 0 {
		since = time.UnixMilli(ms)
	}
	rooms := make([]domain.RoomID, 0, len(r.Msg.GetRoomIds()))
	for _, id := range r.Msg.GetRoomIds() {
		rooms = append(rooms, domain.RoomID(id))
	}
	found, err := s.Notifications.RescanFilters(ctx, since, r.Msg.GetApply(), rooms)
	return reply(&v1.RescanFiltersResponse{Rooms: pc.CandidatesToProto(found)}, err)
}

func (s *server) RescanPeople(ctx context.Context, r *req[v1.RescanPeopleRequest]) (*resp[v1.RescanPeopleResponse], error) {
	var since time.Time
	if ms := r.Msg.GetSinceUnixMs(); ms > 0 {
		since = time.UnixMilli(ms)
	}
	found, err := s.Notifications.RescanPeople(ctx, since, r.Msg.GetApply(), r.Msg.GetPeople())
	return reply(&v1.RescanPeopleResponse{People: pc.PersonCandidatesToProto(found)}, err)
}

// ReloadConfig reports an unparsable config as InvalidArgument: it is the caller's input.
func (s *server) ReloadConfig(ctx context.Context, _ *req[v1.ReloadConfigRequest]) (*resp[v1.ReloadConfigResponse], error) {
	if _, err := s.Config.Settle(ctx, s.Daemon.CheckConfig, s.Reload, true); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	// A hand edit: every client hears it as a written change.
	if snap, err := s.Config.Read(); err == nil {
		s.Streams.Configured(snap)
	}
	return connect.NewResponse(&v1.ReloadConfigResponse{}), nil
}

func (s *server) GetConfig(context.Context, *req[v1.GetConfigRequest]) (*resp[v1.GetConfigResponse], error) {
	snap, err := s.Config.Read()
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return connect.NewResponse(&v1.GetConfigResponse{Config: config.Encode(snap.Config), Revision: snap.Revision}), nil
}

// ThemeFiles is the themes [gui.theme] mode may name: the shipped ones and those beside
// the config, refused (FAILED_PRECONDITION) where one is not a theme the window draws.
func (s *server) ThemeFiles(context.Context, *req[v1.ThemeFilesRequest]) (*resp[v1.ThemeFilesResponse], error) {
	themes, err := config.LoadGUIThemes(config.GUIThemesDir(s.Config.path))
	if err == nil {
		err = setup.GUIThemeFiles(themes)
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	out := &v1.ThemeFilesResponse{}
	for _, name := range slices.Sorted(maps.Keys(themes)) {
		t := themes[name]
		f := &v1.ThemeFile{Name: name, Base: t.Base, Roles: map[string]string{}}
		for _, role := range config.GUIThemeRoles() {
			if c := t.Role(role); c != "" {
				f.Roles[role] = c
			}
		}
		out.Themes = append(out.Themes, f)
	}
	return connect.NewResponse(out), nil
}

// SaveThemeFile writes a theme file beside the config and tells the clients; one that
// does not check is refused (INVALID_ARGUMENT).
func (s *server) SaveThemeFile(_ context.Context, r *req[v1.SaveThemeFileRequest]) (*resp[v1.SaveThemeFileResponse], error) {
	name, text := r.Msg.GetName(), []byte(r.Msg.GetText())
	t, err := config.ParseGUITheme(text)
	if err == nil {
		err = setup.GUIThemeFiles(map[string]config.GUIThemeFile{name: t})
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	if err = config.SaveGUITheme(config.GUIThemesDir(s.Config.path), name, text); err != nil {
		return nil, rpcErr(err)
	}
	s.Streams.ThemeFilesChanged()
	return connect.NewResponse(&v1.SaveThemeFileResponse{}), nil
}

// UpdateConfig writes a client's configuration, refusing one based on an older file
// (ABORTED) or one the daemon would not run with (INVALID_ARGUMENT), and broadcasts it.
func (s *server) UpdateConfig(ctx context.Context, r *req[v1.UpdateConfigRequest]) (*resp[v1.UpdateConfigResponse], error) {
	cfg, err := config.Decode(r.Msg.GetConfig())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	snap, err := s.Config.Write(ctx, r.Msg.GetBaseRevision(), cfg, s.Daemon.CheckConfig, s.Reload)
	_, failed := errors.AsType[unwritable](err)
	switch {
	case failed:
		return nil, rpcErr(err)
	case errors.Is(err, api.ErrConfigMoved):
		cerr := connect.NewError(connect.CodeAborted, err)
		cerr.Meta().Set(sentinelHeader, "config-moved") // errors.Is holds on the client
		return nil, cerr
	case err != nil:
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	s.Streams.Configured(snap)
	return connect.NewResponse(&v1.UpdateConfigResponse{Revision: snap.Revision}), nil
}

// ConfigChanged streams the configuration after each change.
func (s *server) ConfigChanged(ctx context.Context, _ *req[v1.ConfigChangedRequest], st *connect.ServerStream[v1.ConfigChangedResponse]) error {
	return serveStream(ctx, s.Streams.configs, st, func(snap config.Snapshot) *v1.ConfigChangedResponse {
		return &v1.ConfigChangedResponse{Config: config.Encode(snap.Config), Revision: snap.Revision}
	})
}

// CheckConfig reports a config the daemon would refuse as InvalidArgument.
func (s *server) CheckConfig(ctx context.Context, r *req[v1.CheckConfigRequest]) (*resp[v1.CheckConfigResponse], error) {
	cfg, err := config.Decode(r.Msg.GetConfig())
	if err == nil {
		err = s.Daemon.CheckConfig(ctx, cfg)
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	return connect.NewResponse(&v1.CheckConfigResponse{}), nil
}

// ── Schedule ──

// Schedule assigns the ID: it is the cancel handle, and a client-chosen one could collide.
// A message naming an upload sends that file, under the name asked for or its own.
func (s *server) Schedule(_ context.Context, r *req[v1.ScheduleRequest]) (*resp[v1.ScheduleResponse], error) {
	msg := pc.ProtoToScheduled(r.Msg.GetMessage())
	msg.ID = newScheduleID()
	if msg.Written.IsZero() {
		msg.Written = time.Now().UTC()
	}
	upload := r.Msg.GetUploadId()
	if upload == "" {
		id, err := s.Scheduler.Add(msg)
		return reply(&v1.ScheduleResponse{Id: id}, err)
	}
	path, own, done, err := s.Uploads.take(upload)
	if err != nil {
		return nil, err
	}
	defer done()
	msg.FileName = cmp.Or(msg.FileName, own)
	id, err := s.Scheduler.AddFile(msg, path)
	return reply(&v1.ScheduleResponse{Id: id}, err)
}

func (s *server) ScheduledMessages(ctx context.Context, _ *req[v1.ScheduledMessagesRequest]) (*resp[v1.ScheduledMessagesResponse], error) {
	queued := profileKeeps(s.profileHolds(ctx), s.Scheduler.List(), func(m domain.ScheduledMessage) domain.RoomID { return m.RoomID })
	return connect.NewResponse(&v1.ScheduledMessagesResponse{Messages: pc.ScheduledToProto(queued)}), nil
}

func (s *server) CancelScheduled(_ context.Context, r *req[v1.CancelScheduledRequest]) (*resp[v1.CancelScheduledResponse], error) {
	canceled, err := s.Scheduler.Cancel(r.Msg.GetId())
	return reply(&v1.CancelScheduledResponse{Canceled: canceled}, err)
}

func (s *server) RetryScheduled(_ context.Context, r *req[v1.RetryScheduledRequest]) (*resp[v1.RetryScheduledResponse], error) {
	return reply(&v1.RetryScheduledResponse{}, s.Scheduler.Retry(r.Msg.GetId()))
}

// newScheduleID is random because the queue outlives the process: a restarted
// counter could reuse an ID still in the file.
func newScheduleID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("t%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// ── Devices ──

func (s *server) Devices(context.Context, *req[v1.DevicesRequest]) (*resp[v1.DevicesResponse], error) {
	self, devices, err := s.Paired.List()
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return connect.NewResponse(&v1.DevicesResponse{Self: self, Devices: pc.DevicesToProto(devices)}), nil
}

func (s *server) AddDevice(ctx context.Context, r *req[v1.AddDeviceRequest]) (*resp[v1.AddDeviceResponse], error) {
	added, err := s.Paired.Add(r.Msg.GetId(), r.Msg.GetName(), s.Paired.peer(ctx))
	if err != nil {
		return nil, deviceErr(err)
	}
	return connect.NewResponse(&v1.AddDeviceResponse{Device: pc.DeviceToProto(added)}), nil
}

func (s *server) RemoveDevice(_ context.Context, r *req[v1.RemoveDeviceRequest]) (*resp[v1.RemoveDeviceResponse], error) {
	if err := s.Paired.Remove(r.Msg.GetId()); err != nil {
		return nil, deviceErr(err)
	}
	return connect.NewResponse(&v1.RemoveDeviceResponse{}), nil
}

// deviceErr gives a refused roster change its code; anything else (a roster that
// will not read or write, no device key) is the bridge's state.
func deviceErr(err error) error {
	code := connect.CodeFailedPrecondition
	switch {
	case errors.Is(err, devicekey.ErrNotAnID), errors.Is(err, errOwnID), errors.Is(err, errOwnBridge):
		code = connect.CodeInvalidArgument
	case errors.Is(err, errUnknownDevice):
		code = connect.CodeNotFound
	case errors.Is(err, errAlreadyPaired), errors.Is(err, errNameTaken):
		code = connect.CodeAlreadyExists
	}
	return connect.NewError(code, err)
}
