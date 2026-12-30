//go:build gio

package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"maps"
	"slices"
	"time"

	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/exp/shiny/materialdesign/icons"

	"github.com/EugeneShtoka/kith/internal/api"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// Several rooms, or several rail places, are selected (a room's or a place's Select, or
// on the desktop a press held on it) and acted on together from ⋮; each action leaves
// an undo bar for [gui.notices] undo seconds. Leaving is done only when the bar goes, so
// its Undo is a real one.

var (
	checkedIcon   = mustIcon(icons.ToggleCheckBox)
	uncheckedIcon = mustIcon(icons.ToggleCheckBoxOutlineBlank)
	unselectIcon  = mustIcon(icons.NavigationClose)
)

// bulk is a selection under way: of rooms, or of rail places by their row's Key.
type bulk struct {
	places           bool
	rooms            map[domain.RoomID]bool
	rows             map[string]bool
	menu             bool
	more, done, shut widget.Clickable
	card             widget.Clickable
	btns             []widget.Clickable // the menu's, by bulkActions
}

// bulkAction is one of ⋮'s rows.
type bulkAction struct {
	label string
	run   func(u *ui, ctx context.Context, b *bulk)
}

// undoBar is what the last action came to, with Undo while it shows; commit, when set,
// is the action itself, done when the bar goes without Undo.
type undoBar struct {
	text   string
	undo   func(context.Context) error
	commit func(context.Context)
	until  time.Time
	btn    widget.Clickable
}

// selectRoom starts selecting rooms, with room picked.
func (u *ui) selectRoom(room domain.RoomID) {
	u.bulk = &bulk{rooms: map[domain.RoomID]bool{room: true}}
}

// selectPlace starts selecting rail places, with row i picked.
func (u *ui) selectPlace(i int) {
	if i >= 0 && i < len(u.rail.rows) {
		u.bulk = &bulk{places: true, rows: map[string]bool{u.rail.rows[i].Key: true}}
	}
}

// pickRoom is a tap on a room's row while rooms are selected: in, or out; true when it
// was taken.
func (u *ui) pickRoom(room domain.RoomID) bool {
	b := u.bulk
	if b == nil || b.places {
		return false
	}
	toggle(b.rooms, room)
	return true
}

// pickPlace is a tap on rail row i while places are selected.
func (u *ui) pickPlace(i int) bool {
	b := u.bulk
	if b == nil || !b.places || i < 0 || i >= len(u.rail.rows) {
		return false
	}
	toggle(b.rows, u.rail.rows[i].Key)
	return true
}

func toggle[K comparable](set map[K]bool, k K) {
	if set[k] {
		delete(set, k)
	} else {
		set[k] = true
	}
}

// picked is whether the room, or rail row i, is in the selection.
func (u *ui) roomPicked(room domain.RoomID) bool {
	return u.bulk != nil && !u.bulk.places && u.bulk.rooms[room]
}

func (u *ui) placePicked(i int) bool {
	return u.bulk != nil && u.bulk.places && i < len(u.rail.rows) && u.bulk.rows[u.rail.rows[i].Key]
}

// layoutCheck is a selection's checkbox, before a row.
func (u *ui) layoutCheck(gtx C, on bool) D {
	return layout.Inset{Left: unit.Dp(8), Right: unit.Dp(2)}.Layout(gtx, func(gtx C) D { return u.checkbox(gtx, on) })
}

// checkbox is a box, ticked when on: icons, as fonts draw ☑ as an emoji beside a plain ☐.
func (u *ui) checkbox(gtx C, on bool) D {
	ic, c := uncheckedIcon, u.pal.muted
	if on {
		ic, c = checkedIcon, u.pal.accent
	}
	gtx.Constraints.Min.X = gtx.Dp(20)
	gtx.Constraints.Max.X = gtx.Dp(20)
	return ic.Layout(gtx, c)
}

// checked is l after its checkbox, which a screen reader hears ticked or not.
func (u *ui) checked(gtx C, on bool, l material.LabelStyle) D {
	semantic.CheckBox.Add(gtx.Ops)
	semantic.SelectedOp(on).Add(gtx.Ops)
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx C) D { return u.checkbox(gtx, on) }),
		layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
		layout.Rigid(l.Layout),
	)
}

// checkButton is checked as a click target no wider than its label, muted and doing
// nothing when not enabled.
func (u *ui) checkButton(gtx C, btn *widget.Clickable, on, enabled bool, label string) D {
	l := material.Body2(u.th, label)
	if !enabled {
		gtx, l.Color = gtx.Disabled(), u.pal.muted
	}
	return btn.Layout(gtx, func(gtx C) D {
		return layout.UniformInset(unit.Dp(5)).Layout(gtx, func(gtx C) D { return u.checked(gtx, on, l) })
	})
}

// checkRow is a card's or the settings page's row that ticks and unticks label.
func (u *ui) checkRow(gtx C, btn *widget.Clickable, on bool, label string) D {
	return u.cardRow(gtx, btn, false, func(gtx C) D { return u.checked(gtx, on, material.Body1(u.th, label)) })
}

// bulkActions are what ⋮ offers on the selection; Names here is of one room or place.
func (u *ui) bulkActions(b *bulk) []bulkAction {
	names := bulkAction{"Names here", (*ui).namePicked}
	if b.places {
		acts := []bulkAction{
			{"Mark read", (*ui).markPicked},
			{"Hide", (*ui).hidePlaces},
			{"Mute", func(u *ui, ctx context.Context, b *bulk) { u.mutePicked(ctx, b, true, false) }},
			{"Unmute", func(u *ui, ctx context.Context, b *bulk) { u.mutePicked(ctx, b, false, false) }},
			{"Mute all rooms", func(u *ui, ctx context.Context, b *bulk) { u.mutePicked(ctx, b, true, true) }},
			{"Unmute all rooms", func(u *ui, ctx context.Context, b *bulk) { u.mutePicked(ctx, b, false, true) }},
			{"Leave", (*ui).leaveSpaces},
		}
		if len(b.rows) == 1 && !b.rows[domain.RailFallbackKey] {
			acts = slices.Insert(acts, len(acts)-1, names)
		}
		return acts
	}
	acts := []bulkAction{
		{"Mark read", (*ui).markPicked},
		{"Mark unread", (*ui).markPickedUnread},
		{"Mute", func(u *ui, ctx context.Context, b *bulk) { u.mutePicked(ctx, b, true, false) }},
		{"Unmute", func(u *ui, ctx context.Context, b *bulk) { u.mutePicked(ctx, b, false, false) }},
		{"Archive", (*ui).archiveRooms},
		{"Leave", (*ui).leaveRooms},
	}
	if len(b.rooms) == 1 {
		acts = slices.Insert(acts, len(acts)-1, names)
	}
	return acts
}

// bulkClicks takes the selection bar's, its menu's and the undo bar's taps.
func (u *ui) bulkClicks(ctx context.Context, gtx C) {
	if bar := u.undo; bar != nil {
		switch {
		case bar.btn.Clicked(gtx):
			u.undo = nil
			if bar.undo != nil {
				go func() {
					if err := bar.undo(ctx); err != nil {
						u.say("Not undone: " + err.Error())
					}
				}()
			}
		case !gtx.Now.Before(bar.until):
			u.undo = nil
			if bar.commit != nil {
				go bar.commit(ctx)
			}
		default:
			gtx.Execute(op.InvalidateCmd{At: bar.until})
		}
	}
	b := u.bulk
	if b == nil {
		return
	}
	if b.done.Clicked(gtx) {
		u.bulk = nil
		return
	}
	if b.more.Clicked(gtx) && u.bulkCount(b) > 0 {
		b.menu = true
	}
	if b.shut.Clicked(gtx) {
		b.menu = false
	}
	acts := u.bulkActions(b)
	if len(b.btns) != len(acts) {
		b.btns = make([]widget.Clickable, len(acts))
	}
	for i := range acts {
		if b.btns[i].Clicked(gtx) {
			u.bulk = nil
			acts[i].run(u, ctx, b)
			return
		}
	}
}

func (u *ui) bulkCount(b *bulk) int {
	if b.places {
		return len(b.rows)
	}
	return len(b.rooms)
}

// layoutBulk is the selection's bar along the bottom (✕, how many, ⋮) with ⋮'s menu
// over the window, else the undo bar while it shows.
func (u *ui) layoutBulk(ctx context.Context, gtx C) {
	u.bulkClicks(ctx, gtx)
	b, bar := u.bulk, u.undo
	if b == nil && bar == nil {
		return
	}
	lift := gtx.Dp(16)
	if u.narrow && !u.phone.roomShown {
		lift = gtx.Dp(84) // over the places along the bottom
	}
	m := op.Record(gtx.Ops)
	inner := gtx
	inner.Constraints.Min = image.Point{}
	inner.Constraints.Max.X = min(gtx.Constraints.Max.X-gtx.Dp(24), gtx.Dp(520))
	var dims D
	if b != nil {
		dims = u.floating(inner, func(gtx C) D { return u.layoutBulkBar(gtx, b) })
	} else {
		dims = u.floating(inner, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, func(gtx C) D {
					l := material.Body2(u.th, bar.text)
					l.MaxLines = 2
					return layout.Inset{Left: unit.Dp(8)}.Layout(gtx, l.Layout)
				}),
				layout.Rigid(func(gtx C) D {
					if bar.undo == nil && bar.commit == nil {
						return D{}
					}
					return u.button(gtx, &bar.btn, "Undo", true, false)
				}))
		})
	}
	call := m.Stop()
	at := op.Offset(image.Pt((gtx.Constraints.Max.X-dims.Size.X)/2, gtx.Constraints.Max.Y-dims.Size.Y-lift)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	at.Pop()
	if b != nil && b.menu {
		u.layoutCard(gtx, &b.shut, &b.card, func(gtx C) D { return u.layoutBulkMenu(gtx, b) })
	}
}

// floating is w on a raised, rounded card with a border, as wide as w makes it.
func (u *ui) floating(gtx C, w layout.Widget) D {
	m := op.Record(gtx.Ops)
	dims := layout.UniformInset(unit.Dp(8)).Layout(gtx, w)
	call := m.Stop()
	r := clip.UniformRRect(image.Rectangle{Max: dims.Size}, gtx.Dp(10))
	paint.FillShape(gtx.Ops, u.pal.raised, r.Op(gtx.Ops))
	paint.FillShape(gtx.Ops, u.pal.border, clip.Stroke{Path: r.Path(gtx.Ops), Width: float32(gtx.Dp(1))}.Op())
	call.Add(gtx.Ops)
	return dims
}

func (u *ui) layoutBulkBar(gtx C, b *bulk) D {
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	what := "rooms"
	if b.places {
		what = "places"
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx C) D { return u.footIcon(gtx, &b.done, unselectIcon, "Stop selecting", false) }),
		layout.Flexed(1, func(gtx C) D {
			l := material.Body1(u.th, fmt.Sprintf("%d %s selected", u.bulkCount(b), what))
			l.MaxLines = 1
			return layout.Inset{Left: unit.Dp(8)}.Layout(gtx, l.Layout)
		}),
		layout.Rigid(func(gtx C) D { return u.footIcon(gtx, &b.more, moreIcon, "Actions on the selected", false) }))
}

func (u *ui) layoutBulkMenu(gtx C, b *bulk) D {
	acts := u.bulkActions(b)
	if len(b.btns) != len(acts) {
		b.btns = make([]widget.Clickable, len(acts))
	}
	rows := make([]layout.FlexChild, 0, 2*len(acts))
	for i := range acts {
		rows = append(rows, layout.Rigid(func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return u.button(gtx, &b.btns[i], acts[i].label, true, false)
		}), layout.Rigid(layout.Spacer{Height: unit.Dp(6)}.Layout))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
}

// offerUndo shows the undo bar for what an action came to; the bar shown before goes, its
// pending action done now.
func (u *ui) offerUndo(ctx context.Context, text string, undo func(context.Context) error, commit func(context.Context)) {
	seconds := u.undoSeconds(ctx)
	u.mu.Lock()
	was := u.undo
	u.undo = &undoBar{text: text, undo: undo, commit: commit, until: time.Now().Add(time.Duration(seconds) * time.Second)}
	u.mu.Unlock()
	if was != nil && was.commit != nil {
		go was.commit(ctx)
	}
	u.w.Invalidate()
}

// undoSeconds is [gui.notices] undo: this device's, else the bridge's, else the default.
func (u *ui) undoSeconds(ctx context.Context) int {
	u.mu.Lock()
	own := u.device.GUI.Notices
	u.mu.Unlock()
	var shared config.GUINotices
	if snap, err := u.backend.GetConfig(ctx); err == nil {
		shared = snap.Config.GUI.Notices
	}
	return own.Over(shared).UndoSeconds()
}

// pickedRooms is the selected rooms; for places, every room they hold.
func (u *ui) pickedRooms(b *bulk) []domain.RoomID {
	if !b.places {
		return sortedKeys(b.rooms)
	}
	seen := map[domain.RoomID]bool{}
	for i := range u.rail.rows {
		if b.rows[u.rail.rows[i].Key] && i < len(u.rail.holds) {
			for id := range u.rail.holds[i] {
				seen[id] = true
			}
		}
	}
	return sortedKeys(seen)
}

func sortedKeys[K ~string](set map[K]bool) []K {
	out := make([]K, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// pickedRows is the selected places' rail rows, in the rail's order.
func (u *ui) pickedRows(b *bulk) []domain.RailRow {
	var out []domain.RailRow
	for i := range u.rail.rows {
		if b.rows[u.rail.rows[i].Key] {
			out = append(out, u.rail.rows[i])
		}
	}
	return out
}

// counted is n things, "1 room" or "3 rooms".
func counted(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %ss", n, one)
}

// markPicked marks the selection's unread rooms read; Undo marks them unread.
func (u *ui) markPicked(ctx context.Context, b *bulk) {
	var ids []domain.RoomID
	for _, id := range u.pickedRooms(b) {
		if u.unread[id].HasUnread(u.local) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		u.note, u.noteAt = "Nothing unread there", time.Now()
		return
	}
	go func() {
		if _, err := u.backend.MarkRoomsRead(ctx, ids, true); err != nil {
			u.say("Not marked read: " + err.Error())
			return
		}
		u.offerUndo(ctx, "Marked "+counted(len(ids), "room")+" read", func(ctx context.Context) error {
			return eachRoom(ids, func(id domain.RoomID) error { return u.backend.MarkRoomUnread(ctx, id, true) })
		}, nil)
	}()
}

// markPickedUnread marks the selected rooms unread; Undo clears the marks it set.
func (u *ui) markPickedUnread(ctx context.Context, b *bulk) {
	var ids []domain.RoomID
	for _, id := range u.pickedRooms(b) {
		if !u.unread[id].Marked {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		u.note, u.noteAt = "Already marked unread", time.Now()
		return
	}
	go func() {
		if err := eachRoom(ids, func(id domain.RoomID) error { return u.backend.MarkRoomUnread(ctx, id, true) }); err != nil {
			u.say("Not marked unread: " + err.Error())
			return
		}
		u.offerUndo(ctx, "Marked "+counted(len(ids), "room")+" unread", func(ctx context.Context) error {
			return eachRoom(ids, func(id domain.RoomID) error { return u.backend.MarkRoomUnread(ctx, id, false) })
		}, nil)
	}()
}

// eachRoom runs do on every room, going on past a failure; the failures, joined.
func eachRoom(ids []domain.RoomID, do func(domain.RoomID) error) error {
	var errs []error
	for _, id := range ids {
		if err := do(id); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// mutePicked mutes (or unmutes) the selected rooms or places by their own notification
// rule; rooms, for places, gives each room of theirs a rule of its own instead. Undo
// puts the rules it touched back as they were.
func (u *ui) mutePicked(ctx context.Context, b *bulk, mute, rooms bool) {
	var matches []string
	switch {
	case !b.places || rooms:
		for _, id := range u.pickedRooms(b) {
			matches = append(matches, string(id))
		}
	default:
		rows := u.pickedRows(b)
		for i := range rows {
			matches = append(matches, domain.HomeEntry(rows[i].Key))
		}
	}
	what := counted(len(matches), "room")
	if b.places && !rooms {
		what = counted(len(matches), "place")
	}
	verb := "Muted "
	if !mute {
		verb = "Unmuted "
	}
	go func() {
		var was map[string]*config.Rule
		err := u.editConfig(ctx, func(c *config.Config) error {
			was = setMuted(c, matches, mute)
			return nil
		})
		if err != nil {
			u.say("Not changed: " + err.Error())
			return
		}
		u.offerUndo(ctx, verb+what, func(ctx context.Context) error {
			return u.editConfig(ctx, func(c *config.Config) error {
				restoreRules(c, was)
				return nil
			})
		}, nil)
	}()
}

// setMuted mutes each match's own rule (one with no sender) in c, adding one where it
// has none, or unmutes it, dropping a rule left setting nothing; the rules as they were
// before, nil where there was none.
func setMuted(c *config.Config, matches []string, mute bool) map[string]*config.Rule {
	rules := c.Notifications.Rules
	was := map[string]*config.Rule{}
	for _, m := range matches {
		i := ownRule(rules, m)
		if i >= 0 {
			r := rules[i]
			was[m] = &r
		} else {
			was[m] = nil
		}
		switch {
		case mute && i >= 0:
			rules[i].Show = "none"
		case mute:
			rules = append(rules, config.Rule{Match: m, Show: "none"})
		case i >= 0 && rules[i].Show == "none":
			rules[i].Show = ""
			if rules[i].Ring == "none" {
				rules[i].Ring = ""
			}
			if rules[i] == (config.Rule{Match: m}) {
				rules = slices.Delete(rules, i, i+1)
			}
		}
	}
	c.Notifications.Rules = rules
	return was
}

// restoreRules puts each match's own rule back as was has it, nil taking it away.
func restoreRules(c *config.Config, was map[string]*config.Rule) {
	rules := c.Notifications.Rules
	for _, m := range slices.Sorted(maps.Keys(was)) {
		i, r := ownRule(rules, m), was[m]
		switch {
		case r == nil && i >= 0:
			rules = slices.Delete(rules, i, i+1)
		case r != nil && i >= 0:
			rules[i] = *r
		case r != nil:
			rules = append(rules, *r)
		}
	}
	c.Notifications.Rules = rules
}

func ownRule(rules []config.Rule, match string) int {
	return slices.IndexFunc(rules, func(r config.Rule) bool { return r.Match == match && r.Sender == "" })
}

// hidePlaces hides the selected places from the rail ([display.rail] hidden); Undo shows
// the ones it hid.
func (u *ui) hidePlaces(ctx context.Context, b *bulk) {
	var entries []string
	rows := u.pickedRows(b)
	for i := range rows {
		entries = append(entries, domain.HomeEntry(rows[i].Key))
	}
	go func() {
		var added []string
		err := u.editConfig(ctx, func(c *config.Config) error {
			added = added[:0]
			for _, e := range entries {
				if !slices.Contains(c.Display.Rail.Hidden, e) {
					c.Display.Rail.Hidden = append(c.Display.Rail.Hidden, e)
					added = append(added, e)
				}
			}
			return nil
		})
		if err != nil {
			u.say("Not hidden: " + err.Error())
			return
		}
		u.offerUndo(ctx, "Hid "+counted(len(entries), "place"), func(ctx context.Context) error {
			return u.editConfig(ctx, func(c *config.Config) error {
				c.Display.Rail.Hidden = slices.DeleteFunc(c.Display.Rail.Hidden, func(e string) bool { return slices.Contains(added, e) })
				return nil
			})
		}, nil)
	}()
}

// archiveRooms files the selected rooms into their network's archive tag ([<network>.archive]
// tag, else Archived), which archives them on the network where it mirrors; Undo files
// them out.
func (u *ui) archiveRooms(ctx context.Context, b *bulk) {
	ids := u.pickedRooms(b)
	go func() {
		snap, err := u.backend.GetConfig(ctx)
		if err != nil {
			u.say("Not archived: " + err.Error())
			return
		}
		tags := map[domain.RoomID]string{}
		for _, id := range ids {
			tags[id] = config.DefaultArchiveTag
			if a, ok := snap.Config.Archives()[string(domain.NetworkOf(string(id)))]; ok {
				tags[id] = a.TagName()
			}
		}
		file := func(ctx context.Context, in bool) error {
			return eachRoom(ids, func(id domain.RoomID) error {
				if _, err := u.backend.FileRoom(ctx, id, map[string]bool{tags[id]: in}, nil); err != nil {
					return fmt.Errorf("%s: %w", id, err)
				}
				return nil
			})
		}
		if err := file(ctx, true); err != nil {
			u.say("Not archived: " + err.Error())
			return
		}
		u.offerUndo(ctx, "Archived "+counted(len(ids), "room"), func(ctx context.Context) error { return file(ctx, false) }, nil)
	}()
}

// leaveRooms leaves the selected rooms once the undo bar goes.
func (u *ui) leaveRooms(ctx context.Context, b *bulk) {
	ids := u.pickedRooms(b)
	go u.offerUndo(ctx, "Leaving "+counted(len(ids), "room"), nil, func(ctx context.Context) {
		if err := eachRoom(ids, func(id domain.RoomID) error { return u.backend.LeaveRoom(ctx, id) }); err != nil {
			u.say("Not left: " + err.Error())
		}
	})
}

// leaveSpaces leaves the selected spaces you joined (not a network's own, nor a tag)
// once the undo bar goes; their rooms stay.
func (u *ui) leaveSpaces(ctx context.Context, b *bulk) {
	var spaces []domain.RoomID
	rows := u.pickedRows(b)
	for i := range rows {
		if rows[i].Space != "" && rows[i].Home == "" {
			spaces = append(spaces, domain.RoomID(rows[i].Space))
		}
	}
	if len(spaces) == 0 {
		u.note, u.noteAt = "Only a space you joined can be left", time.Now()
		return
	}
	go u.offerUndo(ctx, "Leaving "+counted(len(spaces), "space"), nil, func(ctx context.Context) {
		if err := eachRoom(spaces, func(id domain.RoomID) error { return u.backend.LeaveRoom(ctx, id) }); err != nil {
			u.say("Not left: " + err.Error())
		}
	})
}

// editConfig changes the bridge's config through kithd: read, changed, written at the
// revision read; another writer between them has it read and changed again, at most
// changeTries times, so neither change is lost.
func (u *ui) editConfig(ctx context.Context, change func(*config.Config) error) error {
	for tries := 1; ; tries++ {
		snap, err := u.backend.GetConfig(ctx)
		if err != nil {
			return fmt.Errorf("reading the bridge's config: %w", err)
		}
		if cerr := change(&snap.Config); cerr != nil {
			return cerr
		}
		_, err = u.backend.UpdateConfig(ctx, snap.Revision, snap.Config)
		if err == nil {
			return nil
		}
		if !errors.Is(err, api.ErrConfigMoved) || tries >= changeTries {
			return fmt.Errorf("writing the bridge's config: %w", err)
		}
	}
}
