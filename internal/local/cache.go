package local

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/EugeneShtoka/kith/internal/db"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// ReplaceDraft stores (or, when empty, removes) a room's draft, only while the stored
// one is still over.
func (s *Service) ReplaceDraft(ctx context.Context, draft, over domain.StoredDraft) (bool, error) {
	return fromCache(s, "replace draft", func(c *db.Cache) (bool, error) {
		return c.ReplaceDraft(ctx, draft, over)
	})
}

// RebaseDraft stores a window's draft over the version it read, with what another
// writer added since put after it (db.RebaseDraft).
func (s *Service) RebaseDraft(ctx context.Context, draft, base domain.StoredDraft, unanswered []domain.StoredDraft) (domain.StoredDraft, string, error) {
	if s.cache == nil {
		return domain.StoredDraft{}, "", nil
	}
	stored, added, err := s.cache.RebaseDraft(ctx, draft, base, unanswered)
	if err != nil {
		return domain.StoredDraft{}, "", fmt.Errorf("local: rebase draft: %w", err)
	}
	return stored, added, nil
}

// TakeDraft takes a draft that moved from from to to on another bridge
// (db.Cache.TakeDraft).
func (s *Service) TakeDraft(ctx context.Context, from, to domain.StoredDraft) (domain.StoredDraft, bool, error) {
	if s.cache == nil {
		return domain.StoredDraft{}, false, nil
	}
	stored, held, err := s.cache.TakeDraft(ctx, from, to)
	if err != nil {
		return domain.StoredDraft{}, false, fmt.Errorf("local: take a draft written elsewhere: %w", err)
	}
	return stored, held, nil
}

// HeldReads is how far each room or thread of of is read here (db.Cache.HeldReads).
func (s *Service) HeldReads(ctx context.Context, of []domain.ReadPosition) ([]domain.ReadPosition, error) {
	return fromCache(s, "read positions", func(c *db.Cache) ([]domain.ReadPosition, error) {
		return c.HeldReads(ctx, of)
	})
}

// KeepReads keeps the read positions and unread marks made on other bridges
// (db.Cache.KeepReads) and has the rooms they moved counted again. No network hears
// of them: the bridge where each was made sends its receipt.
func (s *Service) KeepReads(ctx context.Context, reads []domain.ReadPosition, marks map[domain.RoomID]domain.UnreadMark) error {
	if s.cache == nil {
		return nil
	}
	moved, err := s.cache.KeepReads(ctx, reads, marks)
	if err != nil {
		return fmt.Errorf("local: keep reads made elsewhere: %w", err)
	}
	if len(moved) > 0 {
		s.net.RecountUnread(ctx, moved)
	}
	return nil
}

// ownVerdicts is a network that keeps some networks' verdicts itself (route.Router);
// the cache only mirrors those.
type ownVerdicts interface{ KeepsVerdicts(id string) bool }

// KeptVerdicts is the verdicts the cache keeps for the networks with nowhere else to
// keep them, which the mesh carries.
func (s *Service) KeptVerdicts(ctx context.Context) (domain.MeshVerdicts, error) {
	tags, err := fromCache(s, "read the verdicts kept here", func(c *db.Cache) ([]domain.TagVerdict, error) {
		return c.TagVerdicts(ctx)
	})
	if err != nil {
		return domain.MeshVerdicts{}, err
	}
	people, err := fromCache(s, "read the marks kept here", func(c *db.Cache) ([]domain.PersonVerdict, error) {
		return c.KeptPersonVerdicts(ctx)
	})
	return domain.MeshVerdicts{Tags: s.keptHere(tags), People: people}, err
}

// KeepVerdicts keeps the verdicts another bridge made that win over the cache's own
// (db.Cache.KeepVerdicts), reporting whether any was kept.
func (s *Service) KeepVerdicts(ctx context.Context, mv domain.MeshVerdicts) (bool, error) {
	return fromCache(s, "keep the verdicts made elsewhere", func(c *db.Cache) (bool, error) {
		return c.KeepVerdicts(ctx, s.keptHere(mv.Tags), mv.People)
	})
}

// keptHere is tags without those of rooms whose network keeps its own.
func (s *Service) keptHere(tags []domain.TagVerdict) []domain.TagVerdict {
	own, ok := s.net.(ownVerdicts)
	if !ok {
		return tags
	}
	return slices.DeleteFunc(slices.Clone(tags), func(v domain.TagVerdict) bool { return own.KeepsVerdicts(string(v.Room)) })
}

// Drafts returns every stored draft.
func (s *Service) Drafts(ctx context.Context) ([]domain.StoredDraft, error) {
	return fromCache(s, "read drafts", func(c *db.Cache) ([]domain.StoredDraft, error) {
		return c.Drafts(ctx)
	})
}

// SearchMessages searches the cache, newest first (nil without a cache).
func (s *Service) SearchMessages(ctx context.Context, req domain.SearchRequest) ([]domain.SearchHit, error) {
	if s.cache == nil {
		return nil, nil
	}
	// Expand to whole upgrade chains: the FTS index is per room ID, so an upgraded room's
	// earlier history would be missed.
	if !req.Rooms.All {
		rooms, err := s.cache.RoomChains(ctx, req.Rooms.IDs)
		if err != nil {
			return nil, fmt.Errorf("local: expand search scope: %w", err)
		}
		req.Rooms.IDs = rooms
	}
	hits, err := s.cache.SearchMessages(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("local: search messages: %w", err)
	}
	return hits, nil
}

// Directory is who people are, as the cache knows (empty without a cache).
func (s *Service) Directory(ctx context.Context) (domain.Directory, error) {
	return fromCache(s, "read the directory", func(c *db.Cache) (domain.Directory, error) {
		return c.Directory(ctx)
	})
}

// RoomsWith finds rooms all these people are in, from the cache.
func (s *Service) RoomsWith(ctx context.Context, userIDs []string, rooms domain.RoomSet, limit int) ([]domain.Room, error) {
	return fromCache(s, "rooms with", func(c *db.Cache) ([]domain.Room, error) {
		return c.RoomsWith(ctx, userIDs, rooms, limit)
	})
}

// MessagesAround is one cached message with its neighbors.
func (s *Service) MessagesAround(
	ctx context.Context, roomID domain.RoomID, event domain.EventID, before, after int,
) ([]domain.Message, error) {
	return fromCache(s, "messages around", func(c *db.Cache) ([]domain.Message, error) {
		return c.MessagesAround(ctx, roomID, event, before, after)
	})
}

// MessagesFrom is one page of what someone said, across the cached rooms.
func (s *Service) MessagesFrom(ctx context.Context, req domain.SaidRequest) ([]domain.Message, error) {
	return fromCache(s, "messages from", func(c *db.Cache) ([]domain.Message, error) {
		return c.MessagesFrom(ctx, req)
	})
}

// MessageCounts is how many cached messages each person wrote.
func (s *Service) MessageCounts(ctx context.Context, people [][]string) ([]int, error) {
	return fromCache(s, "count messages", func(c *db.Cache) ([]int, error) {
		return c.MessageCounts(ctx, people)
	})
}

// CachedReactions returns a room's cached reactions (nil without a cache).
func (s *Service) CachedReactions(ctx context.Context, roomID domain.RoomID) ([]domain.Reaction, error) {
	return fromCache(s, "read cached reactions", func(c *db.Cache) ([]domain.Reaction, error) { return c.Reactions(ctx, roomID) })
}

// EmojiScores weighs each emoji's usage for a room, over the rooms the scope admits.
func (s *Service) EmojiScores(ctx context.Context, kind domain.EmojiKind, roomID domain.RoomID, spaceRooms []domain.RoomID, scope string) (map[string]int, error) {
	return fromCache(s, "emoji scores", func(c *db.Cache) (map[string]int, error) {
		return c.EmojiScores(ctx, kind, roomID, spaceRooms, s.me(), scope)
	})
}

// RecordEmoji notes an emoji the user composed (reactions record themselves from sync).
func (s *Service) RecordEmoji(ctx context.Context, kind domain.EmojiKind, roomID domain.RoomID, emoji string) error {
	return toCache(s, "record "+string(kind)+" emoji", func(c *db.Cache) error {
		return c.RecordEmoji(ctx, kind, roomID, emoji, time.Now().UnixMilli())
	})
}

// ReactionRefusals is what bridges are known not to deliver.
func (s *Service) ReactionRefusals(ctx context.Context) ([]domain.ReactionRefusal, error) {
	return fromCache(s, "reaction refusals", func(c *db.Cache) ([]domain.ReactionRefusal, error) {
		return c.ReactionRefusals(ctx)
	})
}

// RecordReactionRefusal notes a refusal the client observed (its own send failing).
func (s *Service) RecordReactionRefusal(ctx context.Context, protocol, emoji string) error {
	return toCache(s, "record reaction refusal", func(c *db.Cache) error {
		return c.SaveReactionRefusal(ctx, protocol, emoji, time.Now())
	})
}

// SenderSlots is a room's remembered color slots (empty: never colored).
func (s *Service) SenderSlots(ctx context.Context, roomID domain.RoomID) (map[string]int, error) {
	return fromCache(s, "sender slots for "+string(roomID), func(c *db.Cache) (map[string]int, error) {
		return c.SenderSlots(ctx, roomID)
	})
}

// SaveSenderSlots records slots a client assigned (no-op without a cache).
func (s *Service) SaveSenderSlots(ctx context.Context, roomID domain.RoomID, slots map[string]int) error {
	return toCache(s, "save sender slots for "+string(roomID), func(c *db.Cache) error {
		return c.SaveSenderSlots(ctx, roomID, slots)
	})
}

// SenderPictures is the picture version of each person in a room who has one: their
// [[display.identity]]'s choice (UseFaces) for someone it names.
func (s *Service) SenderPictures(ctx context.Context, roomID domain.RoomID) (map[string]string, error) {
	return fromCache(s, "sender pictures for "+string(roomID), func(c *db.Cache) (map[string]string, error) {
		return c.SenderPicturesAs(ctx, roomID, s.facesNow())
	})
}

// SearchSenders ranks who posted in a set of rooms, for the search `from:` filter.
func (s *Service) SearchSenders(ctx context.Context, rooms domain.RoomSet, limit int) ([]domain.Member, error) {
	return fromCache(s, "read search senders", func(c *db.Cache) ([]domain.Member, error) {
		return c.SearchSenders(ctx, rooms, limit)
	})
}

// LoadPicture is a room's picture as the cache keeps it, or a person's in it; with no
// room, the saved picture person names (a rail icon's). nil when there is none.
func (s *Service) LoadPicture(ctx context.Context, roomID domain.RoomID, person string) ([]byte, error) {
	if name, saved := strings.CutPrefix(person, customPicturePrefix); saved && roomID == "" {
		return s.savedPicture(name)
	}
	return fromCache(s, "load picture", func(c *db.Cache) ([]byte, error) {
		if person == "" {
			return c.Picture(ctx, roomID)
		}
		return c.PersonPictureAs(ctx, roomID, person, s.facesNow()[person])
	})
}
