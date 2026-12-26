package protoconv

import (
	"sort"
	"time"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// SpaceToProto converts one space and its direct children.
func SpaceToProto(s domain.Space) *v1.Space {
	return &v1.Space{
		Id:       string(s.ID),
		Name:     s.Name,
		Children: RoomIDsToStrings(s.Children),
		Bridge:   string(s.Bridge),
		Original: s.Original,
		Keeper:   s.Keeper,
		LeaveBy:  string(s.LeaveBy),
		Leaving:  spaceLeavings[s.Leaving],
	}
}

var spaceLeavings = map[domain.SpaceLeaving]v1.SpaceLeaving{
	domain.LeftByRoom:       v1.SpaceLeaving_SPACE_LEAVING_BY_ROOM,
	domain.LeftWithRooms:    v1.SpaceLeaving_SPACE_LEAVING_WITH_ROOMS,
	domain.LeftAlone:        v1.SpaceLeaving_SPACE_LEAVING_ALONE,
	domain.LeftBySigningOut: v1.SpaceLeaving_SPACE_LEAVING_BY_SIGNING_OUT,
	domain.LeftWhole:        v1.SpaceLeaving_SPACE_LEAVING_WHOLE,
}

// protoToSpaceLeaving converts how a space is left back; anything unknown is not left.
func protoToSpaceLeaving(pb v1.SpaceLeaving) domain.SpaceLeaving {
	for leaving, wire := range spaceLeavings {
		if wire == pb {
			return leaving
		}
	}
	return domain.NotLeft
}

// SpacesToProto converts a space list.
func SpacesToProto(spaces []domain.Space) []*v1.Space {
	return mapSlice(spaces, SpaceToProto)
}

// ProtoToSpace converts one space back.
func ProtoToSpace(pb *v1.Space) domain.Space {
	if pb == nil {
		return domain.Space{}
	}
	return domain.Space{
		ID:       domain.SpaceID(pb.GetId()),
		Name:     pb.GetName(),
		Children: StringsToRoomIDs(pb.GetChildren()),
		Bridge:   domain.Protocol(pb.GetBridge()),
		Original: pb.GetOriginal(),
		Keeper:   pb.GetKeeper(),
		LeaveBy:  domain.RoomID(pb.GetLeaveBy()),
		Leaving:  protoToSpaceLeaving(pb.GetLeaving()),
	}
}

// ProtoToSpaces converts a space list back.
func ProtoToSpaces(pb []*v1.Space) []domain.Space {
	return mapSlice(pb, ProtoToSpace)
}

// UnreadToProto converts one room's unread state.
func UnreadToProto(u domain.Unread) *v1.Unread {
	return &v1.Unread{
		RoomId:        string(u.RoomID),
		Notifications: int64(u.Notifications),
		Highlights:    int64(u.Highlights),
		ReadEvent:     string(u.ReadEvent),
		Messages:      int64(u.Messages),
		Mentions:      int64(u.Mentions),
		Counted:       u.Counted,
		Threads:       threadUnreadsToProto(u.Threads),
		Marked:        u.Marked,
	}
}

func threadUnreadsToProto(ts []domain.ThreadUnread) []*v1.ThreadUnread {
	return mapSlice(ts, func(t domain.ThreadUnread) *v1.ThreadUnread {
		return &v1.ThreadUnread{
			Root:     string(t.Root),
			Unread:   int64(t.Unread),
			Mentions: int64(t.Mentions),
			LatestAt: toProtoTime(t.LatestAt),
			Latest:   string(t.Latest),
			Title:    t.Title,
		}
	})
}

func protoToThreadUnreads(pb []*v1.ThreadUnread) []domain.ThreadUnread {
	return mapSlice(pb, func(t *v1.ThreadUnread) domain.ThreadUnread {
		return domain.ThreadUnread{
			Root:     domain.EventID(t.GetRoot()),
			Unread:   int(t.GetUnread()),
			Mentions: int(t.GetMentions()),
			LatestAt: fromProtoTime(t.GetLatestAt()),
			Latest:   domain.EventID(t.GetLatest()),
			Title:    t.GetTitle(),
		}
	})
}

// UnreadsToProto converts an unread list.
func UnreadsToProto(us []domain.Unread) []*v1.Unread {
	return mapSlice(us, UnreadToProto)
}

// ProtoToUnread converts one room's unread state back.
func ProtoToUnread(pb *v1.Unread) domain.Unread {
	if pb == nil {
		return domain.Unread{}
	}
	return domain.Unread{
		RoomID:        domain.RoomID(pb.GetRoomId()),
		Notifications: int(pb.GetNotifications()),
		Highlights:    int(pb.GetHighlights()),
		ReadEvent:     domain.EventID(pb.GetReadEvent()),
		Messages:      int(pb.GetMessages()),
		Mentions:      int(pb.GetMentions()),
		Counted:       pb.GetCounted(),
		Threads:       protoToThreadUnreads(pb.GetThreads()),
		Marked:        pb.GetMarked(),
	}
}

// ProtoToUnreads converts an unread list back.
func ProtoToUnreads(pb []*v1.Unread) []domain.Unread {
	return mapSlice(pb, ProtoToUnread)
}

// MembersToProto converts a room's members.
func MembersToProto(ms []domain.Member) []*v1.Member {
	return mapSlice(ms, func(m domain.Member) *v1.Member {
		return &v1.Member{UserId: m.UserID, DisplayName: m.DisplayName, KnownAs: m.KnownAs, ShownAs: m.ShownAs}
	})
}

// ProtoToMembers converts a room's members back.
func ProtoToMembers(pb []*v1.Member) []domain.Member {
	return mapSlice(pb, func(m *v1.Member) domain.Member {
		return domain.Member{UserID: m.GetUserId(), DisplayName: m.GetDisplayName(), KnownAs: m.GetKnownAs(), ShownAs: m.GetShownAs()}
	})
}

// RoomIDsToStrings converts room IDs to bare strings.
func RoomIDsToStrings(ids []domain.RoomID) []string {
	return mapSlice(ids, func(id domain.RoomID) string { return string(id) })
}

// StringsToRoomIDs converts bare strings to room IDs.
func StringsToRoomIDs(ss []string) []domain.RoomID {
	return mapSlice(ss, func(s string) domain.RoomID { return domain.RoomID(s) })
}

// ActivityToProto converts who is typing in a room.
func ActivityToProto(a domain.Activity) *v1.Activity {
	return &v1.Activity{RoomId: string(a.RoomID), Typing: append([]string(nil), a.Typing...), TypingKnownAs: append([]string(nil), a.TypingKnownAs...), TypingShownAs: append([]string(nil), a.TypingShownAs...)}
}

// ProtoToActivity converts a room's activity back.
func ProtoToActivity(pb *v1.Activity) domain.Activity {
	if pb == nil {
		return domain.Activity{}
	}
	return domain.Activity{
		RoomID: domain.RoomID(pb.GetRoomId()), Typing: append([]string(nil), pb.GetTyping()...),
		TypingKnownAs: append([]string(nil), pb.GetTypingKnownAs()...),
		TypingShownAs: append([]string(nil), pb.GetTypingShownAs()...),
	}
}

// SenderSlotsToProto converts a room's color slots, sorted by key for
// deterministic messages. Slots are clamped to int32.
func SenderSlotsToProto(slots map[string]int) []*v1.SenderSlot {
	if len(slots) == 0 {
		return nil
	}
	keys := make([]string, 0, len(slots))
	for key := range slots {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]*v1.SenderSlot, 0, len(keys))
	for _, key := range keys {
		out = append(out, &v1.SenderSlot{Key: key, Slot: ClampInt32(max(slots[key], 0))})
	}
	return out
}

// ProtoToSenderSlots converts them back; empty yields nil.
func ProtoToSenderSlots(pb []*v1.SenderSlot) map[string]int {
	if len(pb) == 0 {
		return nil
	}
	out := make(map[string]int, len(pb))
	for _, slot := range pb {
		if slot.GetKey() == "" {
			continue
		}
		out[slot.GetKey()] = int(slot.GetSlot())
	}
	return out
}

// SearchRequestToProto converts a search request.
func SearchRequestToProto(req domain.SearchRequest) *v1.SearchMessagesRequest {
	out := &v1.SearchMessagesRequest{
		Query:     req.Filter.Terms,
		Sender:    req.Filter.Sender,
		Senders:   req.Filter.Senders,
		Limit:     int64(req.Limit),
		Mentioned: req.Filter.Mentioned,
		HasFile:   req.Filter.HasFile,
		Starred:   req.Filter.Starred,
		Tracked:   req.Filter.Tracked,
		Words:     req.Filter.Words,
	}
	out.RoomIds, out.AllRooms = RoomIDsToStrings(req.Rooms.IDs), req.Rooms.All
	out.Since = unixMillis(req.Filter.Since)
	out.Until = unixMillis(req.Filter.Until)
	return out
}

// ProtoToSearchRequest converts a search request back.
func ProtoToSearchRequest(msg *v1.SearchMessagesRequest) domain.SearchRequest {
	return domain.SearchRequest{
		Filter: domain.SearchFilter{
			Terms:     msg.GetQuery(),
			Sender:    msg.GetSender(),
			Senders:   msg.GetSenders(),
			Mentioned: msg.GetMentioned(),
			HasFile:   msg.GetHasFile(),
			Starred:   msg.GetStarred(),
			Tracked:   msg.GetTracked(),
			Words:     msg.GetWords(),
			Since:     fromUnixMillis(msg.GetSince()),
			Until:     fromUnixMillis(msg.GetUntil()),
		},
		Rooms: ProtoToRoomSet(msg.GetRoomIds(), msg.GetAllRooms()),
		Limit: int(msg.GetLimit()),
	}
}

// SaidRequestToProto converts a page of what someone said.
func SaidRequestToProto(req domain.SaidRequest) *v1.MessagesFromRequest {
	return &v1.MessagesFromRequest{
		Senders: req.Senders, RoomIds: RoomIDsToStrings(req.Rooms.IDs), AllRooms: req.Rooms.All,
		BeforeRoomId: string(req.Before.RoomID), BeforeEventId: string(req.Before.ID),
		BeforeTsMs: unixMillis(req.Before.Timestamp), BeforeSeq: req.Before.Seq,
		Limit: int64(req.Limit),
	}
}

// ProtoToSaidRequest converts it back.
func ProtoToSaidRequest(msg *v1.MessagesFromRequest) domain.SaidRequest {
	return domain.SaidRequest{
		Senders: msg.GetSenders(),
		Rooms:   ProtoToRoomSet(msg.GetRoomIds(), msg.GetAllRooms()),
		Before: domain.MessagePlace{
			RoomID: domain.RoomID(msg.GetBeforeRoomId()), ID: domain.EventID(msg.GetBeforeEventId()),
			Timestamp: fromUnixMillis(msg.GetBeforeTsMs()), Seq: msg.GetBeforeSeq(),
		},
		Limit: int(msg.GetLimit()),
	}
}

// ProtoToRoomSet is the rooms a request names: every room with all, else exactly ids
// (none when there are none).
func ProtoToRoomSet(ids []string, all bool) domain.RoomSet {
	return domain.RoomSet{All: all, IDs: StringsToRoomIDs(ids)}
}

// CompleteRequestToProto converts a word-completion request.
func CompleteRequestToProto(req domain.CompleteRequest) *v1.CompleteWordRequest {
	return &v1.CompleteWordRequest{
		Prefix:       req.Prefix,
		RoomIds:      RoomIDsToStrings(req.RoomIDs),
		SpaceRoomIds: RoomIDsToStrings(req.SpaceRooms),
		Scope:        req.Scope,
		Sources:      req.Sources,
		Limit:        int64(req.Limit),
	}
}

// ProtoToCompleteRequest converts it back.
func ProtoToCompleteRequest(msg *v1.CompleteWordRequest) domain.CompleteRequest {
	return domain.CompleteRequest{
		Prefix:     msg.GetPrefix(),
		RoomIDs:    StringsToRoomIDs(msg.GetRoomIds()),
		SpaceRooms: StringsToRoomIDs(msg.GetSpaceRoomIds()),
		Scope:      msg.GetScope(),
		Sources:    msg.GetSources(),
		Limit:      int(msg.GetLimit()),
	}
}

// WordCandidatesToProto converts a ranked completion list.
func WordCandidatesToProto(candidates []domain.WordCandidate) []*v1.WordCandidate {
	return mapSlice(candidates, func(c domain.WordCandidate) *v1.WordCandidate {
		return &v1.WordCandidate{Word: c.Word, Score: int64(c.Score)}
	})
}

// ProtoToWordCandidates converts it back; the order is the ranking.
func ProtoToWordCandidates(msgs []*v1.WordCandidate) []domain.WordCandidate {
	return mapSlice(msgs, func(m *v1.WordCandidate) domain.WordCandidate {
		return domain.WordCandidate{Word: m.GetWord(), Score: int(m.GetScore())}
	})
}

// StoredDraftToProto converts one persisted draft.
func StoredDraftToProto(draft domain.StoredDraft) *v1.StoredDraft {
	return &v1.StoredDraft{
		RoomId:        string(draft.RoomID),
		Body:          draft.Body,
		Caret:         int64(draft.Caret),
		Mentions:      MentionsToProto(draft.Mentions),
		ReplyTo:       string(draft.ReplyTo),
		Editing:       string(draft.Editing),
		EditSaved:     draft.EditSaved,
		Author:        draft.Author,
		UpdatedUnixMs: unixMillis(draft.Updated),
		ThreadRoot:    string(draft.ThreadRoot),
	}
}

// ProtoToStoredDraft converts one back.
func ProtoToStoredDraft(msg *v1.StoredDraft) domain.StoredDraft {
	return domain.StoredDraft{
		RoomID:     domain.RoomID(msg.GetRoomId()),
		Body:       msg.GetBody(),
		Caret:      int(msg.GetCaret()),
		Mentions:   ProtoToMentions(msg.GetMentions()),
		ReplyTo:    domain.EventID(msg.GetReplyTo()),
		Editing:    domain.EventID(msg.GetEditing()),
		EditSaved:  msg.GetEditSaved(),
		Author:     msg.GetAuthor(),
		Updated:    fromUnixMillis(msg.GetUpdatedUnixMs()),
		ThreadRoot: domain.EventID(msg.GetThreadRoot()),
	}
}

// StoredDraftsToProto converts the whole draft set.
func StoredDraftsToProto(drafts []domain.StoredDraft) []*v1.StoredDraft {
	return mapSlice(drafts, StoredDraftToProto)
}

// ProtoToStoredDrafts converts the whole draft set back.
func ProtoToStoredDrafts(msgs []*v1.StoredDraft) []domain.StoredDraft {
	return mapSlice(msgs, ProtoToStoredDraft)
}

// ModelRequestToProto converts one model-layer request.
func ModelRequestToProto(req domain.ModelRequest) *v1.ModelTaskRequest {
	return &v1.ModelTaskRequest{
		Task:        req.Task,
		RoomId:      string(req.RoomID),
		Draft:       req.Draft,
		Instruction: req.Instruction,
		MaxMessages: int64(req.Span.Count),
		SpanSaid:    req.Span.Said,
		ReplyTo:     string(req.ReplyTo),
		DryRun:      req.DryRun,
		SinceUnixMs: unixMillis(req.Span.Since),
	}
}

// ProtoToModelRequest converts one back.
func ProtoToModelRequest(msg *v1.ModelTaskRequest) domain.ModelRequest {
	return domain.ModelRequest{
		Task:        msg.GetTask(),
		RoomID:      domain.RoomID(msg.GetRoomId()),
		Draft:       msg.GetDraft(),
		Instruction: msg.GetInstruction(),
		ReplyTo:     domain.EventID(msg.GetReplyTo()),
		DryRun:      msg.GetDryRun(),
		Span: domain.SummarySpan{
			Count: int(msg.GetMaxMessages()),
			Said:  msg.GetSpanSaid(),
			Since: fromUnixMillis(msg.GetSinceUnixMs()),
		},
	}
}

// ModelResultToProto converts a model result or refusal.
func ModelResultToProto(result domain.ModelResult) *v1.ModelTaskResponse {
	return &v1.ModelTaskResponse{
		Text:     result.Text,
		Refusal:  result.Refusal,
		Endpoint: result.Endpoint,
		Model:    result.Model,
		Note:     result.Note,
		Options:  result.Options,
	}
}

// ProtoToModelResult converts one back.
func ProtoToModelResult(msg *v1.ModelTaskResponse) domain.ModelResult {
	return domain.ModelResult{
		Text:     msg.GetText(),
		Refusal:  msg.GetRefusal(),
		Endpoint: msg.GetEndpoint(),
		Model:    msg.GetModel(),
		Note:     msg.GetNote(),
		Options:  msg.GetOptions(),
	}
}

// ScheduledToProto converts the pending-send queue. Times are UTC throughout
// the queue, which is persisted as RFC3339.
func ScheduledToProto(queue []domain.ScheduledMessage) []*v1.ScheduledMessage {
	out := make([]*v1.ScheduledMessage, 0, len(queue))
	for i := range queue {
		m := &queue[i]
		out = append(out, &v1.ScheduledMessage{
			Id:         m.ID,
			RoomId:     string(m.RoomID),
			Body:       m.Body,
			ThreadRoot: string(m.ThreadRoot),
			ReplyTo:    string(m.ReplyTo),
			Mentions:   MentionsToProto(m.Mentions),
			TxnId:      m.TxnID,
			Emote:      m.Emote,
			AtMs:       m.At.UTC().UnixMilli(),
			WrittenMs:  m.Written.UTC().UnixMilli(),
			Refused:    m.Refused,
			Failing:    m.Failing,
			FileName:   m.FileName,
		})
	}
	return out
}

// ProtoToScheduled converts one pending send back.
func ProtoToScheduled(pb *v1.ScheduledMessage) domain.ScheduledMessage {
	if pb == nil {
		return domain.ScheduledMessage{}
	}
	msg := domain.ScheduledMessage{
		ID:         pb.GetId(),
		RoomID:     domain.RoomID(pb.GetRoomId()),
		Body:       pb.GetBody(),
		ThreadRoot: domain.EventID(pb.GetThreadRoot()),
		ReplyTo:    domain.EventID(pb.GetReplyTo()),
		Mentions:   ProtoToMentions(pb.GetMentions()),
		TxnID:      pb.GetTxnId(),
		Emote:      pb.GetEmote(),
		At:         time.UnixMilli(pb.GetAtMs()).UTC(),
		Refused:    pb.GetRefused(),
		Failing:    pb.GetFailing(),
		FileName:   pb.GetFileName(),
	}
	if ms := pb.GetWrittenMs(); ms != 0 {
		msg.Written = time.UnixMilli(ms).UTC()
	}
	return msg
}

// ProtoToScheduledList converts a whole queue back.
func ProtoToScheduledList(pb []*v1.ScheduledMessage) []domain.ScheduledMessage {
	out := make([]domain.ScheduledMessage, 0, len(pb))
	for _, m := range pb {
		out = append(out, ProtoToScheduled(m))
	}
	return out
}

var changes = map[domain.Change]v1.Change{
	domain.ChangeRooms:         v1.Change_CHANGE_ROOMS,
	domain.ChangeAccounts:      v1.Change_CHANGE_ACCOUNTS,
	domain.ChangeRail:          v1.Change_CHANGE_RAIL,
	domain.ChangeLanguages:     v1.Change_CHANGE_LANGUAGES,
	domain.ChangeNames:         v1.Change_CHANGE_NAMES,
	domain.ChangeDrafts:        v1.Change_CHANGE_DRAFTS,
	domain.ChangeBackupWarning: v1.Change_CHANGE_BACKUP_WARNING,
	domain.ChangeStarred:       v1.Change_CHANGE_STARRED,
	domain.ChangeHidden:        v1.Change_CHANGE_HIDDEN,
	domain.ChangeThemeFiles:    v1.Change_CHANGE_THEME_FILES,
}

// ChangeToProto converts what changed in the daemon.
func ChangeToProto(c domain.Change) v1.Change { return changes[c] }

// ProtoToChange converts what changed back; anything unknown is 0.
func ProtoToChange(pb v1.Change) domain.Change {
	for c, wire := range changes {
		if wire == pb {
			return c
		}
	}
	return 0
}

// StarsToProto converts the starred messages.
func StarsToProto(stars []domain.Star) []*v1.StarredMessage {
	out := make([]*v1.StarredMessage, 0, len(stars))
	for _, s := range stars {
		out = append(out, &v1.StarredMessage{RoomId: string(s.Room), EventId: string(s.Event)})
	}
	return out
}

// ProtoToStars converts the starred messages back.
func ProtoToStars(pb []*v1.StarredMessage) []domain.Star {
	out := make([]domain.Star, 0, len(pb))
	for _, m := range pb {
		out = append(out, domain.Star{Room: domain.RoomID(m.GetRoomId()), Event: domain.EventID(m.GetEventId())})
	}
	return out
}
