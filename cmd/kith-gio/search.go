//go:build gio

package main

import (
	"context"
	"fmt"
	"image"
	"log"
	"slices"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/seltext"
)

// Search, as the desktop's (Find.tsx, session.search): the toolbar's field reads words
// with from:, since: and until: as the TUI does (domain.ParseSearch), in the scope the
// field's end names (everywhere, this place, this room), which Ctrl+S or a click there
// moves on; [keys.search] all and room go to the field with that scope. Hits, newest first, take
// the room list's place, and the room list's keys move through them; a hit opens its room
// at its message (seek), a reply in a thread with its thread beside.

// searchLimit is how many hits a search lists, the desktop's.
const searchLimit = 200

// seekPage is how many older messages each read back to a sought message asks for of the
// network; cachedPage of the cache (MessagesAround), the desktop's.
const (
	seekPage   = 500
	cachedPage = 2000
)

type searchScope int

const (
	scopeAll searchScope = iota
	scopeRow
	scopeRoom
)

var scopeNames = [...]string{scopeAll: "Everywhere", scopeRow: "This place", scopeRoom: "This room"}

// searchView is a search and its hits while they are listed.
type searchView struct {
	hits  []domain.SearchHit
	busy  bool
	note  string // said in place of a count: nothing to search for, an error
	about string // whose messages these are (Everything they said); "" for the field's search
	at    int    // the hit under the room list's cursor
	btns  []widget.Clickable
	texts []seltext.State
	list  widget.List
	close widget.Clickable
}

// search asks kithd for what the toolbar's field finds in the scope chosen; only the
// last search asked is listed.
func (u *ui) runSearch(ctx context.Context) {
	filter := domain.ParseSearch(u.search.Text(), time.Now())
	s := &searchView{list: widget.List{List: layout.List{Axis: layout.Vertical}}}
	u.searching = s
	u.toPane(paneRooms) // the keys leave the field for the hits
	rooms := u.roomsIn(u.searchScope)
	switch {
	case filter.SenderField != "":
		s.note = "from:" + filter.SenderField + " names a phonebook field: search it in the TUI"
		return
	case filter.Terms == "" && filter.Sender == "" && filter.Since.IsZero() && filter.Until.IsZero():
		s.note = "Nothing to search for"
		return
	case rooms.None():
		s.note = "No room to search"
		return
	}
	u.searchFor(ctx, s, domain.SearchRequest{Filter: filter, Rooms: rooms, Limit: searchLimit})
}

// roomsIn is the rooms of scope.
func (u *ui) roomsIn(scope searchScope) domain.RoomSet {
	switch scope {
	case scopeRow:
		ids := slices.Collect(func(yield func(domain.RoomID) bool) {
			for i := range u.rooms {
				if id := u.rooms[i].ID; u.inRow(id) && !yield(id) {
					return
				}
			}
		})
		return domain.TheseRooms(ids)
	case scopeRoom:
		return domain.TheseRooms([]domain.RoomID{u.current})
	default: // scopeAll
		return domain.EveryRoom()
	}
}

// searchKeys takes the search field's keys: Enter searches, Ctrl+S moves its scope on.
func (u *ui) searchKeys(ctx context.Context, gtx C) {
	u.switchScope(gtx, &u.search, &u.nav.scope, &u.searchScope)
	if submit, _ := submitted(gtx, &u.search); submit {
		if u.searchScope == scopeRoom && u.current == "" {
			u.searchScope = scopeAll
		}
		u.runSearch(ctx)
	}
}

// switchScope moves scope on at Ctrl+S in ed or a click on btn, its name at ed's end, past
// This room when none is open beside; true when it moved.
func (u *ui) switchScope(gtx C, ed *widget.Editor, btn *widget.Clickable, scope *searchScope) bool {
	moved := btn.Clicked(gtx)
	for {
		ev, ok := gtx.Event(key.Filter{Focus: ed, Name: "S", Required: key.ModCtrl})
		if !ok {
			break
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			moved = true
		}
	}
	if !moved {
		return false
	}
	*scope = (*scope + 1) % searchScope(len(scopeNames))
	if *scope == scopeRoom && (u.current == "" || u.narrow) {
		*scope = scopeAll
	}
	focusField(gtx, ed) // a click took it
	return true
}

// focusField gives ed, drawn this frame, the focus unless it has it.
func focusField(gtx C, ed *widget.Editor) {
	if !gtx.Focused(ed) {
		gtx.Execute(key.FocusCmd{Tag: ed})
	}
}

// scopedField is ed's box with the scope it looks in named at its end.
func (u *ui) scopedField(gtx C, ed *widget.Editor, hint string, btn *widget.Clickable, scope searchScope) D {
	return u.field(gtx, func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, u.editor(ed, hint).Layout),
			layout.Rigid(func(gtx C) D {
				return btn.Layout(gtx, func(gtx C) D {
					l := material.Caption(u.th, scopeNames[scope])
					l.Color = u.pal.accent
					return layout.Inset{Left: unit.Dp(8)}.Layout(gtx, l.Layout)
				})
			}),
		)
	})
}

// searchFor lists in s what kithd finds for search.
func (u *ui) searchFor(ctx context.Context, s *searchView, search domain.SearchRequest) {
	s.busy = true
	go func() {
		hits, err := u.backend.SearchMessages(ctx, search)
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.searching != s {
			return // closed, or another asked since
		}
		s.busy = false
		if err != nil {
			s.note = "Search failed: " + err.Error()
		}
		// A hit is listed only while its room is in the profile.
		held := map[domain.RoomID]bool{}
		for i := range u.rooms {
			held[u.rooms[i].ID] = true
		}
		for i := range hits {
			if held[hits[i].RoomID] {
				s.hits = append(s.hits, hits[i])
			}
		}
		s.btns, s.texts = make([]widget.Clickable, len(s.hits)), make([]seltext.State, len(s.hits))
		u.w.Invalidate()
	}()
}

// jumpTo opens room at event: the timeline reads back until it holds it (seek).
func (u *ui) jumpTo(ctx context.Context, room domain.RoomID, event domain.EventID) {
	if room != u.current {
		u.openLocked(ctx, room)
	}
	u.timeline.jump, u.timeline.cacheOut, u.roomAt = event, false, room
}

// browseHits is a [keys.nav] action on the hits in the room list's place; false for
// one it does not take.
func (u *ui) browseHits(ctx context.Context, path string, count int) bool {
	s := u.searching
	if to, ok := moved(path, count, s.at, s.list.Position.Count, len(s.hits)); ok && len(s.hits) > 0 {
		s.at = to
		reveal(&s.list.List, to, len(s.hits))
		return true
	}
	switch path {
	case "nav.open":
		if s.at >= len(s.hits) {
			return false
		}
		u.jumpTo(ctx, s.hits[s.at].RoomID, s.hits[s.at].EventID)
		u.toPane(paneTimeline)
	case "nav.back":
		u.searching = nil
	default:
		return false
	}
	return true
}

// seek moves the cursor to the message the timeline is to jump to, once read: a reply
// in a thread selects its root and opens the thread. Not read yet, it reads the cache
// back from the oldest message held, as the desktop does (a hit is a cached message, and
// the network's pages would reach it fifty at a time), then the network's pages, until
// the room's start says it is gone.
func (u *ui) seek(ctx context.Context) {
	t := &u.timeline
	i := slices.IndexFunc(t.msgs, func(m domain.Message) bool { return m.ID == t.jump })
	switch {
	case i >= 0:
		m := t.msgs[i]
		if !isMain(m) && m.ThreadRoot != "" {
			t.jump = m.ThreadRoot
			if t.thread != m.ThreadRoot {
				u.openThread(ctx, m.ThreadRoot)
			}
			return
		}
		if k := slices.Index(t.shown, i); k >= 0 {
			// Scrolled to whether laid out yet or not, two messages above it in view:
			// reveal only moves a list it has drawn, and this one may be pinned to its end.
			t.sel = m.ID
			t.list.ScrollTo(max(0, k-2))
		}
		t.jump = ""
		u.toPane(paneTimeline)
	case t.loading:
	case !t.cacheOut && len(t.msgs) > 0:
		t.loading = true
		go u.cachedOlder(ctx, t.room, t.msgs[0].ID)
	case t.next != "":
		t.loading = true
		go u.older(ctx, t.room, t.next, seekPage)
	default:
		u.note, u.noteAt, t.jump = "That message is no longer cached", time.Now(), ""
	}
}

// cachedOlder reads the cache's messages before oldest into the timeline; none new (or a
// failed read) means the cache is read out, and seek goes on with the network's pages.
func (u *ui) cachedOlder(ctx context.Context, room domain.RoomID, oldest domain.EventID) {
	msgs, err := u.backend.MessagesAround(ctx, room, oldest, cachedPage, 0)
	if err != nil {
		log.Printf("seek: %v", err)
	}
	u.mu.Lock()
	defer u.w.Invalidate()
	defer u.mu.Unlock()
	t := &u.timeline
	if t.room != room {
		return
	}
	held := len(t.msgs)
	t.list.Position.First += t.upsert(msgs)
	t.cacheOut, t.loading = len(t.msgs) == held, false
}

// layoutSearch lists the hits where the room list is.
func (u *ui) layoutSearch(ctx context.Context, gtx C) D {
	s := u.searching
	if s.close.Clicked(gtx) {
		u.searching = nil
		return D{}
	}
	for i := range s.btns {
		if s.btns[i].Clicked(gtx) {
			s.at = i
			u.jumpTo(ctx, s.hits[i].RoomID, s.hits[i].EventID)
		}
	}
	said := s.note
	switch {
	case s.busy:
		said = "Searching"
	case said == "" && len(s.hits) == 1:
		said = "1 message"
	case said == "":
		said = fmt.Sprintf("%d messages", len(s.hits))
	}
	if s.about != "" && s.note == "" {
		said = "Everything " + s.about + " said: " + said
	}
	names := map[domain.RoomID]string{}
	for i := range u.rooms {
		names[u.rooms[i].ID] = u.roomName(u.rooms[i])
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			return layout.UniformInset(unit.Dp(8)).Layout(gtx, func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D {
						l := material.Body2(u.th, said)
						l.Color = u.pal.muted
						return l.Layout(gtx)
					}),
					layout.Rigid(func(gtx C) D { return u.button(gtx, &s.close, "Close", true, false) }),
				)
			})
		}),
		layout.Flexed(1, func(gtx C) D {
			return material.List(u.th, &s.list).Layout(gtx, len(s.hits), func(gtx C, i int) D {
				return u.layoutHit(gtx, s, i, names[s.hits[i].RoomID])
			})
		}),
	)
}

// layoutHit is one hit: its room, sender and time over its excerpt, matched words marked.
func (u *ui) layoutHit(gtx C, s *searchView, i int, room string) D {
	h := s.hits[i]
	if room == "" {
		room = string(h.RoomID)
	}
	who := h.SenderKnownAs
	if who == "" {
		who = h.SenderName
	}
	if who == "" {
		who = h.Sender
	}
	return s.btns[i].Layout(gtx, func(gtx C) D {
		m := op.Record(gtx.Ops)
		dims := layout.Inset{Left: unit.Dp(10), Right: unit.Dp(12), Top: unit.Dp(6), Bottom: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					l := material.Caption(u.th, room+" · "+who+" · "+h.Timestamp.Local().Format("Jan 2, 2006 15:04"))
					l.Color, l.MaxLines = u.pal.muted, 1
					return l.Layout(gtx)
				}),
				layout.Rigid(func(gtx C) D {
					excerpt := h.Snippet
					if h.FileName != "" {
						excerpt += " (" + h.FileName + ")"
					}
					return seltext.Text(&s.texts[i], u.th.Shaper, u.snippet(excerpt)...).Layout(gtx)
				}),
			)
		})
		call := m.Stop()
		r := image.Rectangle{Min: image.Pt(gtx.Dp(4), 0), Max: image.Pt(dims.Size.X-gtx.Dp(4), dims.Size.Y)}
		if u.pane == paneRooms && i == s.at {
			paint.FillShape(gtx.Ops, u.pal.selection, clip.UniformRRect(r, gtx.Dp(6)).Op(gtx.Ops))
		}
		call.Add(gtx.Ops)
		return dims
	})
}

// snippet styles a hit's excerpt: each matched run (between domain.HighlightStart and
// HighlightEnd) bold, in the accent.
func (u *ui) snippet(text string) []seltext.SpanStyle {
	plain := seltext.SpanStyle{Font: font.Font{Typeface: u.th.Face}, Size: u.th.TextSize * 0.93, Color: u.pal.text}
	var out []seltext.SpanStyle
	for i, part := range strings.Split(text, domain.HighlightStart) {
		rest := part
		if i > 0 {
			hit, after, _ := strings.Cut(part, domain.HighlightEnd)
			marked := plain
			marked.Content, marked.Font.Weight, marked.Color = hit, font.Bold, u.pal.accent
			out, rest = append(out, marked), after
		}
		if rest != "" {
			p := plain
			p.Content = rest
			out = append(out, p)
		}
	}
	return out
}
