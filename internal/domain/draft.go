package domain

import (
	"crypto/rand"
	"encoding/hex"
	"hash/fnv"
	"strconv"
	"strings"
	"time"
)

// Draft is an outgoing message: the text, who it mentions, and what it replies to.
type Draft struct {
	// Body is the plain text, also the fallback for clients ignoring the HTML body.
	Body string
	// Mentions are the people named in Body.
	Mentions []Mention
	// Plain sends the body as typed, with no Markdown rendering.
	Plain bool
	// Emote sends an m.emote (`/me`) rather than m.text.
	Emote bool
	// Edits is the message this replaces (m.replace).
	Edits EventID
	// ReplyTo is the event being replied to, empty for a new message.
	ReplyTo EventID
	// TxnID makes a repeated send deliver once.
	TxnID string
	// ThreadRoot is the thread sent into, empty for the main timeline.
	ThreadRoot EventID
}

// LiveMentions are the draft's mentions whose text still appears in the body.
func (d Draft) LiveMentions() []Mention {
	if len(d.Mentions) == 0 {
		return nil
	}
	live := make([]Mention, 0, len(d.Mentions))
	seen := make(map[string]bool, len(d.Mentions))
	for _, mention := range d.Mentions {
		if mention.UserID == "" || mention.Name == "" || seen[mention.UserID] {
			continue
		}
		if strings.Contains(d.Body, mention.Name) {
			seen[mention.UserID] = true
			live = append(live, mention)
		}
	}
	return live
}

// NewTxnID is a fresh transaction ID for one send, carrying when it was minted
// (kith-<unix ms>-<random>): networks whose message ID holds a time take it from here,
// so every bridge sending it sends the same message.
func NewTxnID() string {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return ""
	}
	return "kith-" + strconv.FormatInt(time.Now().UnixMilli(), 10) + "-" + hex.EncodeToString(raw[:])
}

// txnFresh is how far from now a txn's time is taken as its message's. A send retried
// at another bridge comes within seconds; one older (queued for later, held through a
// long outage) or from a client whose clock is far off goes at the time it is sent, as
// before, rather than dated in the past.
const txnFresh = 5 * time.Minute

// TxnTime is when txn was minted, when it says and that is within txnFresh of now.
func TxnTime(txn string, now time.Time) (time.Time, bool) {
	rest, ok := strings.CutPrefix(txn, "kith-")
	digits, _, cut := strings.Cut(rest, "-")
	ms, err := strconv.ParseInt(digits, 10, 64)
	if !ok || !cut || err != nil {
		return time.Time{}, false
	}
	t := time.UnixMilli(ms)
	if d := now.Sub(t); d > txnFresh || d < -txnFresh {
		return time.Time{}, false
	}
	return t, true
}

// TxnEpochID is a Meta-shaped ID for txn, the same on every bridge: its time's
// milliseconds above 22 bits of its own (Meta's offline threading IDs are shaped so).
// ok is false when txn has no fresh time (TxnTime).
func TxnEpochID(txn string, now time.Time) (int64, bool) {
	t, ok := TxnTime(txn, now)
	if !ok {
		return 0, false
	}
	h := fnv.New64a()
	h.Write([]byte(txn))
	return t.UnixMilli()<<22 | int64(h.Sum64()&(1<<22-1)), true
}
