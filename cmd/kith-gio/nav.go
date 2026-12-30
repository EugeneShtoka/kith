//go:build gio

package main

import (
	"context"
	"io"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/io/clipboard"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// pane is where the keys act: the rail, the room list, the timeline, the open thread,
// or a composer (the composer while one of the window's fields has the focus).
type pane int

const (
	paneRail pane = iota
	paneRooms
	paneTimeline
	paneThread
	paneComposer
	panes // how many there are
)

// actions are the [keys] paths the window takes, in priority order: of two bound to one
// key, the first that applies to the pane acts ("enter" opens a room in the list, and
// goes to what a reply answers in the timeline).
var actions = []action{
	// The player's ahead of the panes', as the desktop and the TUI ask them: they win while
	// something plays (playerKey).
	{"player.play_pause", false}, {"player.back", false}, {"player.forward", false}, {"player.slower", false},
	{"player.faster", false}, {"player.normal_speed", false}, {"player.stop", false},
	{"help", false}, {"jump_to", true}, {"search.all", true}, {"search.room", false}, {"jump_back", true}, {"jump_forward", true},
	{"focus_rail", true}, {"focus_rooms", true}, {"focus_timeline", true}, {"focus_composer", true},
	{"focus_next", false}, {"focus_prev", false},
	{"insert.send", true}, {"insert.attach", true}, {"insert.cancel", true}, {"spell.open_insert", true},
	{"rail.mark_read", false}, {"rail.edit", false},
	{"rooms.mark_read", false}, {"rooms.mark_all_read", false}, {"rooms.mark_unread", false}, {"rooms.fold_threads", false},
	{"rooms.name", false}, {"rooms.spaces", false}, {"rooms.person", false}, {"timeline.name", false}, {"timeline.person", false},
	{"timeline.insert", false}, {"timeline.reply", false}, {"timeline.go_reply", false},
	{"timeline.react", false}, {"timeline.redact", false}, {"timeline.edit", false},
	{"timeline.next_mention", false}, {"timeline.prev_mention", false},
	{"timeline.next_attachment", false}, {"timeline.prev_attachment", false},
	{"timeline.prev_day", false}, {"timeline.next_day", false},
	{"timeline.copy_text", false}, {"timeline.copy_url", false},
	{"timeline.open_url", false}, {"timeline.open_url_focus", false},
	{"timeline.download", false}, {"timeline.view_media", false}, {"timeline.play", false},
	{"timeline.open_thread", false}, {"timeline.start_thread", false}, {"timeline.vote", false}, {"timeline.history", false},
	{"nav.open", false}, {"nav.back", false}, {"nav.up", false}, {"nav.down", false},
	{"nav.page_up", false}, {"nav.page_down", false}, {"nav.half_page_up", false}, {"nav.half_page_down", false},
	{"nav.select_oldest", false}, {"nav.select_newest", false}, {"nav.scroll_oldest", false}, {"nav.scroll_newest", false},
	{"picker.accept", false}, {"picker.close", false}, // the link chooser's (chooseLink)
}

// confirmation is a question the next press answers: y or enter does it, anything else
// drops it; or its Yes or No, for a phone, which has no keys.
type confirmation struct {
	question string
	yes      func()
	ok, no   widget.Clickable
}

// keys reads every press the window's widgets leave, so it runs last in the frame: Gio
// gives a key to the first reader whose filter matches, and a filter of no name matches
// them all (Tab too once named, which Gio otherwise keeps for moving the focus). What
// it changes shows on the next frame.
func (u *ui) keys(ctx context.Context, gtx C) {
	was := u.typingIn
	u.typingIn = u.focusedField(gtx)
	typing := u.typingIn != nil
	switch {
	case typing && !u.blur: // a field losing the focus next frame keeps the pane moved to
		u.pane = paneComposer
	case u.pane == paneComposer && was == &u.threadComposer && u.timeline.thread != "":
		u.pane = paneThread
	case u.pane == paneComposer:
		u.pane = paneTimeline
	}
	const mods = key.ModCtrl | key.ModShift | key.ModAlt | key.ModSuper
	for {
		ev, ok := gtx.Event(key.Filter{Optional: mods}, key.Filter{Name: key.NameTab, Optional: key.ModShift})
		if !ok {
			return
		}
		e, ok := ev.(key.Event)
		if !ok || e.State != key.Press {
			continue
		}
		// Go to's field takes its own keys: only the zoom's pass it.
		if name := keyName(e); name != "" && (u.going == nil || zoomKey(name) != "") {
			u.press(ctx, gtx, name, typing)
		}
	}
}

// focusedField is the text field that has the focus, nil when none does.
func (u *ui) focusedField(gtx C) any {
	fields := []any{&u.composer, &u.threadComposer, &u.search}
	if u.picking != nil {
		fields = append(fields, &u.picking.query)
	}
	if u.going != nil {
		fields = append(fields, &u.going.query)
	}
	if u.prompting != nil {
		fields = append(fields, &u.prompting.field)
	}
	if u.placeNames != nil {
		fields = append(fields, &u.placeNames.strip)
	}
	if s := u.sameAs; s != nil {
		fields = append(fields, &s.named, &s.color)
	}
	if l := u.people; l != nil {
		fields = append(fields, &l.query)
	}
	if p := u.settings; p != nil {
		fields = append(fields, &p.ruleMatch, &p.ruleSender, &p.code, &p.glyph, &p.paletteNew)
		for _, r := range p.theme.rows {
			fields = append(fields, &r.field)
		}
		for _, r := range p.bridge.rows {
			fields = append(fields, &r.entry)
		}
	}
	if c := u.person; c != nil && c.editing != nil {
		fields = append(fields, &c.editing.field)
	}
	if c := u.person; c != nil && c.adding != nil {
		fields = append(fields, &c.adding.name)
	}
	if u.asking != nil {
		for _, ed := range u.asking.fields() {
			fields = append(fields, ed)
		}
	}
	var in any
	for _, field := range fields {
		if gtx.Focused(field) {
			in = field
		}
	}
	return in
}

// press acts on one key: a question's answer, else the card's over the window, else the
// poll's while keys vote, else the actions bound to it in turn until one applies.
func (u *ui) press(ctx context.Context, gtx C, name string, typing bool) {
	if c := u.confirm; c != nil {
		u.confirm = nil
		if name == "y" || name == "enter" {
			c.yes()
		}
		return
	}
	defer gtx.Execute(op.InvalidateCmd{})
	if u.leaveFull(name) {
		return
	}
	if how := zoomKey(name); how != "" {
		u.scale.set(func(s *windowScale) { s.Zoom = zoomed(s.Zoom, how) })
		return
	}
	if card := u.card(ctx, gtx); card != nil {
		for _, path := range u.keymap.press(name, false) {
			if path == "jump_to" && (u.settings != nil || u.people != nil || u.person != nil) {
				u.goTo()
				break
			}
			if card(path) {
				break
			}
		}
		return
	}
	paths := u.keymap.press(name, typing)
	if u.voting != nil {
		if !typing && (u.pane == paneTimeline || u.pane == paneThread) && slices.ContainsFunc(paths, func(path string) bool { return u.choosePoll(ctx, path) }) {
			return
		}
		u.voting = nil // any other key takes the keys off the poll, and does what it does
	}
	for _, path := range paths {
		if u.do(ctx, gtx, path, u.keymap.count) {
			break
		}
	}
}

// card is the [keys] actions of the card over the window, which takes every key while
// it is up; nil when none is.
func (u *ui) card(ctx context.Context, gtx C) func(path string) bool {
	switch {
	case u.helping != nil && u.prompting != nil:
		return nil // the keys its row is given are being typed
	case u.helping != nil:
		return func(path string) bool { return u.browseHelp(path, u.keymap.count) }
	case u.revisions != nil:
		return func(path string) bool { return u.browseHistory(path, u.keymap.count) }
	case u.placeNames != nil:
		if u.prompting != nil || gtx.Focused(&u.placeNames.strip) {
			return nil
		}
		return u.placeNamesKey
	case u.filing != nil:
		return func(path string) bool { return u.chooseFiling(ctx, path) }
	case u.linking != nil:
		return func(path string) bool { return u.chooseLink(ctx, gtx, path) }
	case u.sameAs != nil && !gtx.Focused(&u.sameAs.named) && !gtx.Focused(&u.sameAs.color):
		return u.sameKey
	case u.panels.open:
		return u.panelsKey
	case u.settings != nil && u.focusedField(gtx) == nil:
		return u.settingsKey
	case u.person != nil && u.person.editing == nil && u.person.adding == nil:
		return u.personKey
	case u.person == nil && u.people != nil && !gtx.Focused(&u.people.query):
		return func(path string) bool { return u.peopleKey(ctx, path) }
	}
	return nil
}

// do acts on path in the pane the keys are in; false when it does not apply there.
func (u *ui) do(ctx context.Context, gtx C, path string, count int) bool {
	switch {
	case u.searching != nil && u.pane == paneRooms && strings.HasPrefix(path, "nav."):
		return u.browseHits(ctx, path, count)
	case strings.HasPrefix(path, "player."):
		return u.playerKey(path)
	case strings.HasPrefix(path, "rail."), strings.HasPrefix(path, "rooms."):
		return u.listKey(ctx, path)
	case strings.HasPrefix(path, "nav."):
		return u.navKey(ctx, path, count)
	case strings.HasPrefix(path, "jump."):
		return u.jump(ctx, strings.TrimPrefix(path, "jump."))
	case strings.HasPrefix(path, "command."):
		return u.commandKey(ctx, strings.TrimPrefix(path, "command."))
	case strings.HasPrefix(path, "timeline."):
		return (u.pane == paneTimeline || u.pane == paneThread) && u.onMessage(ctx, gtx, path)
	}
	return u.windowKey(ctx, path)
}

// windowKey is an action of the whole window: help, search, the rooms opened, the panes
// and the composer's; false for one it does not know.
func (u *ui) windowKey(ctx context.Context, path string) bool {
	switch path {
	case "help":
		u.helping = &helpView{list: widget.List{List: layout.List{Axis: layout.Vertical}}}
	case "search.all", "search.room":
		u.searchScope = scopeAll
		if path == "search.room" && u.current != "" {
			u.searchScope = scopeRoom
		}
		u.focus = &u.search
	case "jump_to":
		u.goTo()
	case "jump_back":
		if u.at == 0 {
			return false
		}
		u.at--
		u.openLocked(ctx, u.history[u.at])
	case "jump_forward":
		if u.at >= len(u.history)-1 {
			return false
		}
		u.at++
		u.openLocked(ctx, u.history[u.at])
	case "focus_rail", "focus_rooms", "focus_timeline", "focus_composer":
		u.toPane(map[string]pane{"focus_rail": paneRail, "focus_rooms": paneRooms, "focus_timeline": paneTimeline, "focus_composer": paneComposer}[path])
	case "focus_next", "focus_prev":
		step := pane(1)
		if path == "focus_prev" {
			step = panes - 1
		}
		next := (u.pane + step) % panes
		for next == paneRail && u.scale.get().SpacesHidden || next == paneThread && u.timeline.thread == "" {
			next = (next + step) % panes
		}
		u.toPane(next)
	case "insert.send", "insert.attach", "insert.cancel", "spell.open_insert":
		return u.composing(ctx, path)
	default:
		return false
	}
	return true
}

// listKey is a rail.* or rooms.* action on the rail's row or the room list's cursor;
// false outside its pane, or for one it does not know.
func (u *ui) listKey(ctx context.Context, path string) bool {
	if path == "rail.mark_read" {
		return u.markRailRead(ctx)
	}
	if path == "rail.edit" {
		return u.pane == paneRail && u.namePlace(ctx, u.rail.sel)
	}
	if u.pane != paneRooms || u.roomAt == "" {
		return false
	}
	switch path {
	case "rooms.mark_read", "rooms.mark_all_read":
		if rows := u.listRows(u.filtered()); path == "rooms.mark_read" {
			if i := u.cursorRow(rows); i >= 0 && rows[i].more == 0 && rows[i].thread.Root != "" {
				u.markThreadRow(ctx, u.roomAt, rows[i].thread)
				return true
			}
		}
		go u.markRooms(ctx, []domain.RoomID{u.roomAt})
	case "rooms.fold_threads":
		u.foldThreads(u.roomAt)
	case "rooms.name", "rooms.spaces", "rooms.person":
		i := slices.IndexFunc(u.rooms, func(r domain.Room) bool { return r.ID == u.roomAt })
		if i < 0 || u.rooms[i].IsInvite() || (path == "rooms.person" && !u.rooms[i].IsDirect) {
			return false
		}
		switch path {
		case "rooms.name":
			u.nameRoom(ctx, u.rooms[i])
		case "rooms.spaces":
			u.openFiling(ctx, u.rooms[i])
		default:
			u.openPerson(ctx, &v1.PersonCardRequest{RoomId: string(u.rooms[i].ID)}, "")
		}
	case "rooms.mark_unread":
		room, marked := u.roomAt, u.unread[u.roomAt].Marked
		go func() {
			if err := u.backend.MarkRoomUnread(ctx, room, !marked); err != nil {
				log.Printf("mark unread: %v", err)
			}
		}()
	default:
		return false
	}
	return true
}

// markRailRead asks to mark every unread room of the rail's selected row read.
func (u *ui) markRailRead(ctx context.Context) bool {
	if u.pane != paneRail || len(u.rail.rows) == 0 {
		return false
	}
	var ids []domain.RoomID
	for id := range u.rail.holds[u.rail.sel] {
		if u.unread[id].HasUnread(u.local) {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		u.ask("Mark every unread room in "+u.rail.rows[u.rail.sel].Label+" read?", func() { go u.markRooms(ctx, ids) })
	}
	return true
}

// navKey is a [keys.nav] action in the pane the keys are in: a motion, opening what the
// cursor is on, or going back a pane.
func (u *ui) navKey(ctx context.Context, path string, count int) bool {
	switch path {
	case "nav.up", "nav.down", "nav.page_up", "nav.page_down", "nav.half_page_up", "nav.half_page_down",
		"nav.select_oldest", "nav.select_newest", "nav.scroll_oldest", "nav.scroll_newest":
		return u.move(path, count)
	case "nav.open":
		return u.navOpen(ctx)
	case "nav.back":
		switch {
		case u.pane == paneThread || u.pane == paneTimeline && u.timeline.thread != "":
			u.leaveThread()
			u.toPane(paneTimeline)
		case u.pane == paneTimeline:
			u.toPane(paneRooms)
		case u.pane == paneRooms && !u.scale.get().SpacesHidden:
			u.toPane(paneRail)
		default:
			return false
		}
		return true
	}
	return false
}

// navOpen opens what the pane's cursor is on: the rail's row into the room list, the
// list's room or thread into the timeline.
func (u *ui) navOpen(ctx context.Context) bool {
	switch u.pane {
	case paneRail:
		u.toPane(paneRooms)
	case paneRooms:
		rows := u.listRows(u.filtered())
		i := u.cursorRow(rows)
		if i < 0 {
			return false
		}
		if u.enterRow(ctx, rows[i]); rows[i].key() == (rowKey{}) {
			u.toPane(paneTimeline)
		}
	default:
		return false
	}
	return true
}

// jump goes where the n-th [[keys.jump]] points, as the desktop's goTo: a room of the
// profile opens in the timeline, a home entry selects the first rail row it names.
func (u *ui) jump(ctx context.Context, n string) bool {
	i, _ := strconv.Atoi(n)
	to, ok := domain.ParseJump(u.jumps[i].Target)
	switch {
	case !ok:
		return false
	case to.Kind == domain.JumpRoom:
		room := domain.RoomID(to.Name)
		if !slices.ContainsFunc(u.rooms, func(r domain.Room) bool { return r.ID == room }) {
			return false
		}
		if room != u.current {
			u.openLocked(ctx, room)
		}
		u.roomAt = room
		u.toPane(paneTimeline)
		return true
	}
	row := slices.IndexFunc(u.rail.rows, func(r domain.RailRow) bool { return domain.NamesHome(to.Name, r.Key, r.Label) })
	if row < 0 {
		return false
	}
	u.rail.toRow(row)
	u.roomList.Position = layout.Position{}
	reveal(&u.rail.list.List, row, len(u.rail.rows))
	return true
}

// toComposer moves the keys into ed, the room's composer or the thread's.
func (u *ui) toComposer(ed *widget.Editor) {
	u.pane, u.focus = paneComposer, ed
}

// toPane moves the keys to p: a composer takes the focus, any other pane takes it from
// the fields, and its cursor starts where the window is.
func (u *ui) toPane(p pane) {
	u.pane = p
	switch p {
	case paneComposer:
		u.focus = &u.composer
		return
	case paneRooms:
		// The cursor starts on the open room, else the list's first when the row
		// shown does not hold it.
		shown := u.filtered()
		if !slices.ContainsFunc(shown, func(i int) bool { return u.rooms[i].ID == u.roomAt }) {
			u.roomAt = u.current
			if !slices.ContainsFunc(shown, func(i int) bool { return u.rooms[i].ID == u.current }) && len(shown) > 0 {
				u.roomAt = u.rooms[shown[0]].ID
			}
		}
	case paneTimeline, paneThread:
		if c := u.cursor(); *c.sel == "" && len(c.list) > 0 {
			*c.sel = c.t.msgs[c.list[len(c.list)-1]].ID
		}
	default: // the rail's cursor stays where it was
	}
	u.focus, u.blur = nil, true // over the composer a room just opened gave it
}

// move is a [keys.nav] motion in the pane's list: the rail's rows, the room list, or the
// messages of the main timeline or the open thread.
func (u *ui) move(path string, count int) bool {
	switch u.pane {
	case paneRail:
		n := len(u.rail.rows)
		if n == 0 {
			return false
		}
		to, _ := moved(path, count, u.rail.sel, u.rail.list.Position.Count, n)
		if to != u.rail.sel {
			u.rail.toRow(to)
			u.roomList.Position = layout.Position{}
		}
		reveal(&u.rail.list.List, to, n)
	case paneRooms:
		rows := u.listRows(u.filtered())
		if len(rows) == 0 {
			return false
		}
		to, _ := moved(path, count, max(0, u.cursorRow(rows)), u.roomList.Position.Count, len(rows))
		u.roomAt, u.threadAt = u.rooms[rows[to].room].ID, rows[to].key()
		above := u.inviteRows() // the invitations listed before the rooms
		reveal(&u.roomList.List, above+to, above+len(rows))
	case paneTimeline, paneThread:
		c := u.cursor()
		if len(c.list) == 0 {
			return false
		}
		to, _ := moved(path, count, c.at(), c.view.Position.Count, len(c.list))
		c.selectAt(to)
	default:
		return false
	}
	return true
}

// reveal scrolls l so its k-th of n rows shows, sticking to the end at the last.
func reveal(l *layout.List, k, n int) {
	p := l.Position
	switch {
	case k == n-1 && l.ScrollToEnd:
		l.Position = layout.Position{First: k, BeforeEnd: false}
	case k <= p.First:
		l.ScrollTo(k)
	case p.Count > 0 && k >= p.First+p.Count-1:
		l.ScrollTo(max(0, k-p.Count+2))
	}
}

// msgCursor is the messages the keys move among, as indexes of t.msgs, and which of them
// is selected: the main timeline's, or the open thread's while the keys are on it.
type msgCursor struct {
	t    *timeline
	list []int
	sel  *domain.EventID
	view *widget.List
	// ed is the composer an answer to the selected message is written in.
	ed  *widget.Editor
	aim *aim
}

// cursor is the messages the keys are on.
func (u *ui) cursor() msgCursor { return u.cursorOf(u.pane == paneThread) }

// cursorOf is the open thread's messages, or the main timeline's.
func (u *ui) cursorOf(thread bool) msgCursor {
	t := &u.timeline
	if thread {
		return msgCursor{t: t, list: t.threadIndexes(), sel: &t.threadSel, view: &t.threadList, ed: &u.threadComposer, aim: &u.threadAim}
	}
	return msgCursor{t: t, list: t.shown, sel: &t.sel, view: &t.list, ed: &u.composer, aim: &u.aim}
}

// at is the selected message's place in the list, its newest when none or gone.
func (c msgCursor) at() int {
	k := slices.IndexFunc(c.list, func(i int) bool { return c.t.msgs[i].ID == *c.sel })
	if k < 0 {
		return len(c.list) - 1
	}
	return k
}

// msg is the list's k-th message.
func (c msgCursor) msg(k int) domain.Message { return c.t.msgs[c.list[k]] }

// selectAt selects the list's k-th message, scrolling to it.
func (c msgCursor) selectAt(k int) {
	*c.sel = c.msg(k).ID
	reveal(&c.view.List, k, len(c.list))
}

// seek selects the nearest message from the selected one in direction dir (1 newer, -1
// older) that match holds for; false for none.
func (c msgCursor) seek(dir int, match func(domain.Message) bool) bool {
	for k := c.at() + dir; k >= 0 && k < len(c.list); k += dir {
		if match(c.msg(k)) {
			c.selectAt(k)
			return true
		}
	}
	return false
}

// senderKey is a [keys.timeline] action on m's sender: name makes them one of your
// people, person opens their card; known false for another action.
func (u *ui) senderKey(ctx context.Context, path string, m domain.Message) (ok, known bool) {
	if path != "timeline.name" && path != "timeline.person" {
		return false, false
	}
	if m.Sender == "" {
		return false, true
	}
	if path == "timeline.name" {
		u.samePerson(ctx, m.Sender, knownAs(m))
	} else {
		u.openPerson(ctx, &v1.PersonCardRequest{Person: m.Sender}, knownAs(m))
	}
	return true, true
}

// onMessage is a [keys.timeline] action on the selected message.
func (u *ui) onMessage(ctx context.Context, gtx C, path string) bool {
	return u.onMessageIn(ctx, gtx, u.cursor(), path)
}

// onMessageIn is onMessage on c's selected message.
func (u *ui) onMessageIn(ctx context.Context, gtx C, c msgCursor, path string) bool {
	if len(c.list) == 0 {
		return false
	}
	m := c.msg(c.at())
	if ok, known := u.seekKey(c, path, m); known {
		return ok
	}
	if ok, known := u.mediaKey(ctx, path, m); known {
		return ok
	}
	if ok, known := u.senderKey(ctx, path, m); known {
		return ok
	}
	switch path {
	case "timeline.insert":
		u.toComposer(c.ed)
	case "timeline.reply":
		c.aim.replyTo, c.aim.editing = m.ID, ""
		u.toComposer(c.ed)
	case "timeline.react":
		u.picking = &picker{target: m.ID}
	case "timeline.history":
		u.openHistory(ctx, m)
	case "timeline.vote":
		return u.voteKey(m)
	case "timeline.redact":
		return u.redactKey(ctx, m)
	case "timeline.edit":
		u.editKey(c, m)
	case "timeline.copy_text":
		u.copy(gtx, text(m), "Copied the message")
	case "timeline.copy_url", "timeline.open_url", "timeline.open_url_focus":
		return u.takeLink(ctx, gtx, m, path == "timeline.copy_url")
	case "timeline.open_thread":
		return u.openThreadOf(ctx, m)
	case "timeline.start_thread":
		u.openThread(ctx, m.ID)
	default:
		return false
	}
	return true
}

// seekKey is a [keys.timeline] action moving the selection from m: to what it answers,
// to the next or previous mention, attachment or day. known is false for any other
// action; ok whether the selection moved.
func (u *ui) seekKey(c msgCursor, path string, m domain.Message) (ok, known bool) {
	switch path {
	case "timeline.go_reply":
		return m.ReplyTo != "" && c.seek(-1, func(h domain.Message) bool { return h.ID == m.ReplyTo }), true
	case "timeline.next_mention", "timeline.prev_mention":
		return c.seek(direction(path), func(h domain.Message) bool { return h.Mentioned }), true
	case "timeline.next_attachment", "timeline.prev_attachment":
		return c.seek(direction(path), func(h domain.Message) bool { return h.Media != nil }), true
	case "timeline.prev_day":
		prevDay(c, m)
		return true, true
	case "timeline.next_day":
		return c.seek(1, func(h domain.Message) bool { return !sameDay(h.Timestamp, m.Timestamp) }), true
	}
	return false, false
}

// prevDay selects the start of m's day, or from there the start of the day before.
func prevDay(c msgCursor, m domain.Message) {
	k := c.at()
	for k > 0 && sameDay(c.msg(k-1).Timestamp, m.Timestamp) {
		k--
	}
	if k == c.at() && k > 0 {
		day := c.msg(k - 1).Timestamp
		for k--; k > 0 && sameDay(c.msg(k-1).Timestamp, day); k-- {
		}
	}
	c.selectAt(k)
}

// mediaKey is a [keys.timeline] action on m's attachment: save, view or play it. known
// is false for any other action; ok whether m has an attachment it applies to.
func (u *ui) mediaKey(ctx context.Context, path string, m domain.Message) (ok, known bool) {
	t := &u.timeline
	switch path {
	case "timeline.download":
		return u.downloadKey(ctx, m), true
	case "timeline.view_media":
		p := t.images[m.ID]
		if !m.Media.IsImage() || p == nil || !p.ok {
			return false, true
		}
		u.viewImage(ctx, t.room, m.ID, p)
		return true, true
	case "timeline.play":
		if m.Media == nil || m.Media.Type != domain.MediaVideo && m.Media.Type != domain.MediaAudio {
			return false, true
		}
		u.play(ctx, m)
		return true, true
	}
	return false, false
}

// voteKey puts the keys on m's poll's answers; false for no poll, or one deleted.
func (u *ui) voteKey(m domain.Message) bool {
	if m.Redacted || m.Poll == nil {
		return false
	}
	u.voting = &pollCursor{event: m.ID}
	return true
}

// redactKey asks first, then deletes m for everyone; false for one deleted already.
func (u *ui) redactKey(ctx context.Context, m domain.Message) bool {
	if m.Redacted {
		return false
	}
	room := u.timeline.room
	u.ask("Delete this message for everyone?", func() {
		go func() {
			if err := u.backend.Redact(ctx, room, m.ID, ""); err != nil {
				u.say("Not deleted: " + err.Error())
			}
		}()
	})
	return true
}

// editKey puts m's words in c's composer to edit, when m is your own text message.
func (u *ui) editKey(c msgCursor, m domain.Message) {
	if !u.selves[m.Sender] || m.Redacted || m.Media != nil {
		u.note, u.noteAt = "Only your own text messages can be edited", time.Now()
		return
	}
	if c.aim.editing == "" {
		c.aim.editSaved = c.ed.Text()
	}
	c.aim.editing, c.aim.replyTo = m.ID, ""
	c.ed.SetText(m.Body)
	u.toComposer(c.ed)
}

// downloadKey saves m's file to ~/Downloads, once at a time; false for no file.
func (u *ui) downloadKey(ctx context.Context, m domain.Message) bool {
	if m.Media == nil {
		return false
	}
	s := u.saves[m.ID]
	if s == nil {
		s = new(save)
		u.saves[m.ID] = s
	}
	if !s.busy {
		s.busy, s.said = true, "Saving"
		go u.saveFile(ctx, m, s)
	}
	return true
}

// openThreadOf opens the thread m is in, or the first one it starts; false for neither.
func (u *ui) openThreadOf(ctx context.Context, m domain.Message) bool {
	root := m.ThreadRoot
	if ths := u.timeline.threads[m.ID]; root == "" && len(ths) > 0 {
		root = ths[0].Root
	}
	if root == "" {
		return false
	}
	u.openThread(ctx, root)
	return true
}

func direction(path string) int {
	if strings.Contains(path, ".prev_") {
		return -1
	}
	return 1
}

// copy puts s on the clipboard and says so.
func (u *ui) copy(gtx C, s, said string) {
	gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(s))})
	u.note, u.noteAt = said, time.Now()
}

// ask puts a question to the next press.
func (u *ui) ask(question string, yes func()) {
	u.confirm = &confirmation{question: question, yes: yes}
}

// say shows a note from a loader, which does not hold mu.
func (u *ui) say(note string) {
	u.mu.Lock()
	u.note, u.noteAt = note, time.Now()
	u.mu.Unlock()
	u.w.Invalidate()
}

func (u *ui) markRooms(ctx context.Context, ids []domain.RoomID) {
	if _, err := u.backend.MarkRoomsRead(ctx, ids, true); err != nil {
		u.say("Not marked read: " + err.Error())
	}
}

// composing is a [keys.insert] action in whichever composer has the focus.
func (u *ui) composing(ctx context.Context, path string) bool {
	var ed *widget.Editor
	root := domain.EventID("")
	switch u.typingIn {
	case &u.composer:
		ed = &u.composer
	case &u.threadComposer:
		ed, root = &u.threadComposer, u.timeline.thread
	default:
		return false
	}
	switch path {
	case "insert.send":
		u.submit(ctx, ed, root)
	case "insert.attach":
		if ed != &u.composer {
			return false
		}
		go u.attach(ctx, u.current)
	case "spell.open_insert":
		u.openWalk(ed)
	case "insert.cancel":
		if a := u.aimOf(ed); a.replyTo != "" || a.editing != "" {
			u.dropReplyOrEdit(ed)
			return true
		}
		u.toPane(paneTimeline)
	}
	return true
}

// layoutStatus is the line over composer ed: what its message replies to or replaces,
// with a button that drops it; over the main one first a question the next press
// answers, and a key sequence typed so far.
func (u *ui) layoutStatus(gtx C, ed *widget.Editor) D {
	a, drop := u.aimOf(ed), &u.cancel
	if ed == &u.threadComposer {
		drop = &u.threadCancel
	}
	if drop.Clicked(gtx) {
		u.dropReplyOrEdit(ed)
	}
	if ed == &u.composer {
		u.answerClicks(gtx)
	}
	asking := ed == &u.composer && u.confirm != nil
	said, cancel := "", false
	if ed == &u.composer {
		said = u.keymap.pending()
	}
	switch {
	case asking:
		said = u.confirm.question
	case a.editing != "":
		said, cancel = "Editing your message", true
	case a.replyTo != "":
		t := &u.timeline
		said, cancel = "Replying", true
		if i := slices.IndexFunc(t.msgs, func(m domain.Message) bool { return m.ID == a.replyTo }); i >= 0 {
			first, _, _ := strings.Cut(text(t.msgs[i]), "\n")
			if r := []rune(first); len(r) > 80 {
				first = string(r[:80]) + "…"
			}
			said = "Replying to " + sender(t.msgs[i]) + ": " + first
		}
	}
	if said == "" {
		return D{}
	}
	return layout.Inset{Left: unit.Dp(14), Right: unit.Dp(14), Top: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, func(gtx C) D {
				l := material.Body2(u.th, said)
				l.MaxLines = 1
				if asking {
					l.Font.Weight = font.Bold
				} else {
					l.Color = u.pal.muted
				}
				return l.Layout(gtx)
			}),
			layout.Rigid(func(gtx C) D {
				if !asking {
					return D{}
				}
				return u.layoutAnswers(gtx)
			}),
			layout.Rigid(func(gtx C) D {
				if !cancel {
					return D{}
				}
				return u.button(gtx, drop, "✕", true, false)
			}),
		)
	})
}

// layoutAnswers is the open question's Yes and No.
func (u *ui) layoutAnswers(gtx C) D {
	c := u.confirm
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx C) D { return u.button(gtx, &c.ok, "Yes", true, false) }),
		layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
		layout.Rigid(func(gtx C) D { return u.button(gtx, &c.no, "No", true, false) }))
}

// answerClicks takes a tap on the open question's Yes or No.
func (u *ui) answerClicks(gtx C) {
	c := u.confirm
	switch {
	case c == nil:
	case c.ok.Clicked(gtx):
		u.confirm = nil
		c.yes()
	case c.no.Clicked(gtx):
		u.confirm = nil
	}
}

// dropReplyOrEdit ends a reply or an edit in ed; an edit puts back the words it set
// aside.
func (u *ui) dropReplyOrEdit(ed *widget.Editor) {
	a := u.aimOf(ed)
	if a.editing != "" {
		ed.SetText(a.editSaved)
	}
	*a = aim{}
}

// aim is what a composer's message answers or replaces: a draft's targets.
type aim struct {
	replyTo   domain.EventID // the message it answers
	editing   domain.EventID // the message of yours it replaces
	editSaved string         // the composer's words an edit set aside
}

// aimOf is ed's aim: the thread composer's, else the main one's.
func (u *ui) aimOf(ed *widget.Editor) *aim {
	if ed == &u.threadComposer {
		return &u.threadAim
	}
	return &u.aim
}
