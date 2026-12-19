//go:build gio

package main

import (
	"context"
	"strings"
	"time"

	"gioui.org/widget"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// typingTimeout is how long a typing notice holds unless renewed; typingRefresh is how
// often typing renews it (the desktop's compose.ts).
const (
	typingTimeout = 15 * time.Second
	typingRefresh = 10 * time.Second
)

// typingNotice is one notice to send: room shows you typing, or no longer.
type typingNotice struct {
	room   domain.RoomID
	typing bool
}

// typingOut is what the window told rooms of your typing, when [display] send_typing
// is on: the room told you are typing ("" none) and when, and each composer's words
// as last seen in the place open then.
type typingOut struct {
	room   domain.RoomID
	at     time.Time
	seen   map[*widget.Editor]string
	seenIn place
}

// typed is the notices owed for text typed in room at now, as the desktop's
// noteTyping: empty words stop the notice; typing in another room stops the one there;
// a notice is renewed once every typingRefresh.
func (t *typingOut) typed(room domain.RoomID, text string, now time.Time) []typingNotice {
	if strings.TrimSpace(text) == "" {
		return t.stop()
	}
	out := []typingNotice{}
	if t.room != "" && t.room != room {
		out = t.stop()
	}
	if t.room == room && now.Sub(t.at) < typingRefresh {
		return out
	}
	t.room, t.at = room, now
	return append(out, typingNotice{room: room, typing: true})
}

// stop is the notice that typing stopped, owed when one was sent.
func (t *typingOut) stop() []typingNotice {
	if t.room == "" {
		return nil
	}
	room := t.room
	t.room, t.at = "", time.Time{}
	return []typingNotice{{room: room}}
}

// noteTyping tells the open room you are typing as a composer's words change under your
// keys (one focused): words set by a draft read from elsewhere, or brought back by
// opening another room or thread, are not typing. Leaving the room stops the notice
// there.
func (u *ui) noteTyping(ctx context.Context, gtx C) {
	if !u.display.SendsTyping() {
		return
	}
	if u.typingOut.seen == nil {
		u.typingOut.seen = map[*widget.Editor]string{}
	}
	var owed []typingNotice
	if u.typingOut.room != "" && u.typingOut.room != u.current {
		owed = u.typingOut.stop()
	}
	open := place{room: u.current, thread: u.timeline.thread}
	moved := open != u.typingOut.seenIn
	u.typingOut.seenIn = open
	for _, ed := range []*widget.Editor{&u.composer, &u.threadComposer} {
		text := ed.Text()
		if text == u.typingOut.seen[ed] {
			continue
		}
		u.typingOut.seen[ed] = text
		if !moved && gtx.Focused(ed) && u.current != "" {
			owed = append(owed, u.typingOut.typed(u.current, text, time.Now())...)
		}
	}
	if len(owed) == 0 {
		return
	}
	go func() { // in order: a stop before the next room's start
		for _, n := range owed {
			timeout := time.Duration(0)
			if n.typing {
				timeout = typingTimeout
			}
			_ = u.backend.SendTyping(ctx, n.room, n.typing, timeout) // a notice that does not arrive changes nothing
		}
	}()
}
