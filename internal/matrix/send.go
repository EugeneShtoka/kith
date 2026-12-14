package matrix

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/EugeneShtoka/kith/internal/db"
	"github.com/EugeneShtoka/kith/internal/domain"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// txnKey carries a send's txn ID in its content: the homeserver dedupes a txn per
// device only, so a bridge on another device looks for it among the room's latest.
const txnKey = "kith.txn"

// txnLookback is how many of the room's latest events are searched for a txn.
const txnLookback = 50

// Send posts a draft to a room.
func (b *InProc) Send(ctx context.Context, roomID domain.RoomID, draft domain.Draft) (domain.EventID, error) {
	content := b.ids.buildMessage(draft, b.threadFallback(ctx, roomID, draft))
	var payload any = &content
	// A caller-supplied txn ID makes a retried send idempotent on the homeserver.
	var opts []mautrix.ReqSendEvent
	if draft.TxnID != "" {
		if sent, ok := b.sentBefore(ctx, roomID, draft.TxnID); ok {
			return sent, nil
		}
		opts = append(opts, mautrix.ReqSendEvent{TransactionID: draft.TxnID})
		payload = &event.Content{Parsed: &content, Raw: map[string]any{txnKey: draft.TxnID}}
	}
	var sent domain.EventID
	if err := b.sealed(ctx, roomID, func() error {
		resp, err := b.client.SendMessageEvent(ctx, b.ids.nativeRoom(roomID), event.EventMessage, payload, opts...)
		if err == nil {
			sent = b.ids.event(resp.EventID)
		}
		return err //nolint:wrapcheck // wrapped below, once for both refusal and failure
	}); err != nil {
		return "", fmt.Errorf("matrix: send message: %w", refusal(err))
	}
	// Rank addressed people higher in future mention dropdowns; best-effort.
	if b.cache != nil {
		b.debugIf(ctx, b.ids.recordMentions(ctx, b.cache, roomID, &content), "record mentions", "room", roomID)
	}
	return sent, nil
}

// sentBefore finds one of the room's latest events that is ours carrying txn: sent
// already, by another bridge of this account. One unreadable counts as not.
func (b *InProc) sentBefore(ctx context.Context, roomID domain.RoomID, txn string) (domain.EventID, bool) {
	resp, err := b.client.Messages(ctx, b.ids.nativeRoom(roomID), "", "", mautrix.DirectionBackward, nil, txnLookback)
	if err != nil {
		b.debugIf(ctx, err, "look for an earlier send", "room", roomID)
		return "", false
	}
	for _, evt := range resp.Chunk {
		if evt.Sender != b.client.UserID {
			continue
		}
		if sent, _ := b.hydrate(ctx, roomID, evt).Content.Raw[txnKey].(string); sent == txn {
			return b.ids.event(evt.ID), true
		}
	}
	return "", false
}

// recordMentions notes who a sent message addressed. content.Mentions may be nil.
func (x ids) recordMentions(ctx context.Context, rec *db.Cache, roomID domain.RoomID, content *event.MessageEventContent) error {
	if content == nil || content.Mentions == nil {
		return nil
	}
	now := time.Now().UnixMilli()
	var errs []error
	for _, mention := range content.Mentions.UserIDs {
		errs = append(errs, rec.RecordMention(ctx, roomID, x.user(mention), now))
	}
	return errors.Join(errs...)
}

// threadFallback is what a thread reply's fallback m.in_reply_to points at: the
// newest cached message in the thread, else the root. Empty unless a plain thread send.
func (b *InProc) threadFallback(ctx context.Context, roomID domain.RoomID, draft domain.Draft) domain.EventID {
	if draft.ThreadRoot == "" || draft.ReplyTo != "" {
		return ""
	}
	if b.cache != nil {
		if latest, err := b.cache.LatestInThread(ctx, roomID, draft.ThreadRoot); err == nil && latest != "" {
			return latest
		}
	}
	return draft.ThreadRoot
}

// buildMessage turns a draft into event content. A mention goes in m.mentions, as a
// matrix.to pill and as the plain name. SetThread precedes SetReplyTo so a real
// reply overwrites the thread's fallback m.in_reply_to.
func (x ids) buildMessage(draft domain.Draft, fallback domain.EventID) event.MessageEventContent {
	msgType := event.MsgText
	if draft.Emote {
		msgType = event.MsgEmote
	}
	content := event.MessageEventContent{MsgType: msgType, Body: draft.Body}
	switch {
	case draft.ThreadRoot != "":
		content.RelatesTo = (&event.RelatesTo{}).SetThread(x.nativeEvent(draft.ThreadRoot), x.nativeEvent(fallback))
		if draft.ReplyTo != "" {
			content.RelatesTo.SetReplyTo(x.nativeEvent(draft.ReplyTo))
		}
	case draft.ReplyTo != "":
		content.RelatesTo = (&event.RelatesTo{}).SetReplyTo(x.nativeEvent(draft.ReplyTo))
	}
	mentions := draft.LiveMentions()
	// No HTML at all for a message with neither formatting nor mentions.
	if html := x.messageHTML(draft, mentions); html != "" {
		content.Format = event.FormatHTML
		content.FormattedBody = html
	}
	if len(mentions) > 0 {
		// People only: a room mention must not notify everybody in it.
		content.Mentions = &event.Mentions{UserIDs: make([]id.UserID, 0, len(mentions))}
		for _, mention := range mentions {
			if mention.Notifies() {
				content.Mentions.UserIDs = append(content.Mentions.UserIDs, x.nativeUser(mention.UserID))
			}
		}
	}
	// Edit last: SetEdit copies the content into m.new_content and clears the outer
	// m.mentions so a correction does not re-ping.
	if draft.Edits != "" {
		content.SetEdit(x.nativeEvent(draft.Edits))
	}
	return content
}

// messageHTML is the formatted body for a draft, or "" when none is needed. A Plain
// draft still pills its mentions.
func (x ids) messageHTML(draft domain.Draft, mentions []domain.Mention) string {
	if draft.Plain {
		if len(mentions) == 0 {
			return ""
		}
		return x.pillHTML(draft.Body, mentions)
	}
	return x.renderBody(draft.Body, mentions)
}

// pillHTML escapes body and wraps the first occurrence of each mention's name in a
// matrix.to anchor.
func (x ids) pillHTML(body string, mentions []domain.Mention) string {
	segments := []string{body}
	for _, mention := range longestFirst(mentions) {
		segments = x.splitOnce(segments, mention)
	}
	var out strings.Builder
	for _, segment := range segments {
		if strings.HasPrefix(segment, "<a href=") {
			out.WriteString(segment) // already rendered, already escaped
			continue
		}
		out.WriteString(html.EscapeString(segment))
	}
	return out.String()
}

// splitOnce replaces the first literal occurrence of mention.Name across segments
// with an anchor segment, leaving already-rendered segments alone.
func (x ids) splitOnce(segments []string, mention domain.Mention) []string {
	for i, segment := range segments {
		if strings.HasPrefix(segment, "<a href=") {
			continue
		}
		before, after, found := strings.Cut(segment, mention.Name)
		if !found {
			continue
		}
		anchor := fmt.Sprintf(`<a href="https://matrix.to/#/%s">%s</a>`,
			html.EscapeString(x.mentionTarget(mention)), html.EscapeString(mention.Name))
		out := make([]string, 0, len(segments)+2)
		out = append(out, segments[:i]...)
		out = append(out, before, anchor, after)
		out = append(out, segments[i+1:]...)
		return out
	}
	return segments
}

// mentionTarget is the room or person a mention names, in Matrix's form.
func (x ids) mentionTarget(mention domain.Mention) string {
	if mention.RoomID != "" {
		return matrixString(x.nativeRoom(kithRoom(mention.RoomID)))
	}
	return matrixString(x.nativeUser(mention.UserID))
}

// SendReaction posts an m.reaction annotating target in roomID with key, encrypted
// when the room is: mautrix never encrypts reactions itself.
func (b *InProc) SendReaction(ctx context.Context, roomID domain.RoomID, target domain.EventID, key string) error {
	content := &event.ReactionEventContent{RelatesTo: event.RelatesTo{
		EventID: b.ids.nativeEvent(target),
		Type:    event.RelAnnotation,
		Key:     key,
	}}
	if err := b.sealed(ctx, roomID, func() error {
		evtType, payload, err := b.sealReaction(ctx, roomID, content)
		if err != nil {
			return err
		}
		_, err = b.client.SendMessageEvent(ctx, b.ids.nativeRoom(roomID), evtType, payload)
		return err //nolint:wrapcheck // wrapped below, once for both refusal and failure
	}); err != nil {
		return fmt.Errorf("matrix: send reaction: %w", err)
	}
	return nil
}

// sealReaction encrypts a reaction, leaving the relation clear for aggregation. Runs
// inside sealed, so a nil client.Crypto means the room is unencrypted.
func (b *InProc) sealReaction(ctx context.Context, roomID domain.RoomID, content *event.ReactionEventContent) (event.Type, any, error) {
	if b.client.Crypto == nil || !b.roomEncrypted(ctx, roomID) {
		return event.EventReaction, content, nil
	}
	encrypted, err := b.client.Crypto.Encrypt(ctx, b.ids.nativeRoom(roomID), event.EventReaction, content)
	if err != nil {
		return event.Type{}, nil, fmt.Errorf("encrypt reaction: %w", err)
	}
	return event.EventEncrypted, encrypted, nil
}
