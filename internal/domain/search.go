package domain

import (
	"strings"
	"time"
	"unicode"
)

// Star is one starred message, by its room and event.
type Star struct {
	Room  RoomID
	Event EventID
}

// SearchHit is one message matching a search: enough to list it and jump to it.
type SearchHit struct {
	RoomID  RoomID
	EventID EventID
	// Sender is the MXID; SenderName is the cached display name, if any.
	Sender     string
	SenderName string
	// SenderKnownAs is the sender's name as kithd names them (People.Name).
	SenderKnownAs string
	// SenderShownAs is SenderKnownAs as the room's name rule shows it (NameRules).
	SenderShownAs string
	// Word is the tracked entry this hit matched; empty for other searches.
	Word      string
	Timestamp time.Time
	// Snippet is the matching excerpt, elided at both ends when the message is longer,
	// with each matched run wrapped in HighlightStart/HighlightEnd.
	Snippet string
	// FileName is the attachment's name, if any.
	FileName string
	// Mentions carry each person's current cached name (Mention.Known), so a snippet
	// names them as the timeline would.
	Mentions []Mention
}

// HighlightStart and HighlightEnd bracket matched terms in a SearchHit's Snippet.
const (
	HighlightStart = "\x01"
	HighlightEnd   = "\x02"
)

// SaidRequest is one page of what someone said, across rooms: newest first from Before,
// by any of Senders. Hidden people are not left out; the caller asked for them.
type SaidRequest struct {
	// Senders is every ID the person goes by (PersonIDs); none is nobody.
	Senders []string
	Rooms   RoomSet
	// Before is the oldest message already shown; the page is what came before it. Zero
	// starts at the newest.
	Before MessagePlace
	Limit  int
}

// MessagePlace is where a message stands in time across rooms: what MessagesFrom pages by.
type MessagePlace struct {
	RoomID    RoomID
	ID        EventID
	Timestamp time.Time
	Seq       int64
}

// Place is where msg stands.
func (msg Message) Place() MessagePlace {
	return MessagePlace{RoomID: msg.RoomID, ID: msg.ID, Timestamp: msg.Timestamp, Seq: msg.Seq}
}

// MatchQuery turns input into an FTS5 MATCH expression, or "". Tokens are quoted (FTS5
// errors on "?", "(", "-x"), phrases stay whole, and the last unquoted token is
// prefix-matched for search-as-you-type.
func MatchQuery(input string) string {
	tokens, lastIsPhrase := splitSearchTokens(input)
	if len(tokens) == 0 {
		return ""
	}
	parts := make([]string, 0, len(tokens))
	for i, tok := range tokens {
		quoted := quoteFTS(tok)
		if i == len(tokens)-1 && !lastIsPhrase {
			quoted += "*"
		}
		parts = append(parts, quoted)
	}
	return strings.Join(parts, " ")
}

// splitSearchTokens splits input into terms, keeping "quoted phrases" whole;
// lastIsPhrase reports a closed final phrase.
func splitSearchTokens(input string) (tokens []string, lastIsPhrase bool) {
	var current strings.Builder
	inPhrase, closed := false, false
	flush := func(wasPhrase bool) {
		if current.Len() > 0 {
			tokens = append(tokens, current.String())
			lastIsPhrase = wasPhrase
			current.Reset()
		}
	}
	for _, r := range input {
		switch {
		case r == '"':
			if inPhrase {
				flush(true)
				closed = true
			} else {
				flush(false)
				closed = false
			}
			inPhrase = !inPhrase
		case !inPhrase && unicode.IsSpace(r):
			flush(false)
		default:
			current.WriteRune(r)
		}
	}
	// An unterminated phrase is still flushed.
	flush(inPhrase && closed)
	return tokens, lastIsPhrase
}

// quoteFTS wraps s as an FTS5 string literal, doubling embedded quotes.
func quoteFTS(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}
