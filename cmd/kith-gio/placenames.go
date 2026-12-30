//go:build gio

package main

import (
	"cmp"
	"context"
	"log"
	"slices"
	"strings"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// Names here: how people are named in one space, tag or room, its [[display.name_rule]]s,
// from its sheet, ⋮ with it alone selected, or [keys.rail] edit. Each change is written at
// once; kithd then names everything it sends by it (renamed, loadRail).

// placeNames is the card while it is up: the place as a rule matches it, and [display] as
// last read (read false until then).
type placeNames struct {
	title  string
	match  string // the room's ID, or the place's entry (domain.HomeEntry)
	scope  domain.Scope
	rooms  []domain.RoomID // whose people may be named: the room, or the place's
	shown  config.Display
	read   bool
	asked  int // reads begun; only the newest is taken
	busy   bool
	note   string
	people []domain.Member

	firstBtns, roomBtns [3]widget.Clickable
	strip               widget.Editor
	saveStrip           widget.Clickable
	personBtns          []widget.Clickable // each of persons', taking its rule away
	addPerson, drop     widget.Clickable
	list                widget.List
	close, card         widget.Clickable
}

// namePlace opens the card for rail row i; false for a row no rule can name.
func (u *ui) namePlace(ctx context.Context, i int) bool {
	if i < 0 || i >= len(u.rail.rows) || u.rail.rows[i].Key == domain.RailFallbackKey {
		return false
	}
	row := u.rail.rows[i]
	u.openPlaceNames(ctx, &placeNames{
		title: row.Label, match: domain.HomeEntry(row.Key),
		scope: domain.Scope{Space: row.Key, SpaceLabel: row.Label}, rooms: sortedKeys(u.rail.holds[i]),
	})
	return true
}

// nameRoomPeople opens the card for a room.
func (u *ui) nameRoomPeople(ctx context.Context, room domain.RoomID) {
	i := slices.IndexFunc(u.rooms, func(r domain.Room) bool { return r.ID == room })
	if i < 0 {
		return
	}
	served := u.rail.served[room]
	u.openPlaceNames(ctx, &placeNames{
		title: u.roomName(u.rooms[i]), match: string(room),
		scope: domain.Scope{RoomID: string(room), Space: served.Home, SpaceLabel: served.HomeLabel}, rooms: []domain.RoomID{room},
	})
}

// namePicked opens the card for the one room or place selected.
func (u *ui) namePicked(ctx context.Context, b *bulk) {
	for id := range b.rooms {
		u.nameRoomPeople(ctx, id)
	}
	for key := range b.rows {
		u.namePlace(ctx, slices.IndexFunc(u.rail.rows, func(r domain.RailRow) bool { return r.Key == key }))
	}
}

func (u *ui) openPlaceNames(ctx context.Context, p *placeNames) {
	singleLine(&p.strip, "")
	p.list.Axis = layout.Vertical
	u.placeNames, u.blur = p, true
	go u.readPlaceNames(ctx, p)
	go func() {
		var people []domain.Member
		var err error
		if p.scope.RoomID != "" {
			people, err = u.backend.Members(ctx, p.rooms[0], 0)
		} else {
			people, err = u.backend.SearchSenders(ctx, domain.TheseRooms(p.rooms), 0)
		}
		if err != nil {
			log.Printf("people to name in %s: %v", p.match, err)
		}
		u.mu.Lock()
		p.people = people
		u.mu.Unlock()
		u.w.Invalidate()
	}()
}

// readPlaceNames reads the rules the card shows from kithd.
func (u *ui) readPlaceNames(ctx context.Context, p *placeNames) {
	u.mu.Lock()
	p.asked++
	mine := p.asked
	u.mu.Unlock()
	snap, err := u.backend.GetConfig(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	defer u.w.Invalidate()
	switch {
	case p.asked != mine:
	case err != nil:
		p.note = "Could not read the name rules: " + err.Error()
	default:
		was := p.rule().Strip
		p.shown = snap.Config.Display
		if now := p.rule().Strip; now != was || !p.read {
			singleLine(&p.strip, now) // what is being typed stays while the rule does
		}
		p.read = true
	}
}

// rule is the rule in force in the place, for everyone; its Match says whose it is, ""
// for none.
func (p *placeNames) rule() config.NameRule { return nameRuleIn(p.shown, p.scope) }

func nameRuleIn(d config.Display, scope domain.Scope) config.NameRule {
	at, ok := domain.Narrowest(domain.Matches(d.NameRules, func(r config.NameRule) domain.Match {
		return domain.Match{Place: r.Match, Sender: r.Sender}
	}), scope)
	if !ok {
		return config.NameRule{}
	}
	return d.NameRules[at]
}

// owns reports whether r is of the place alone; a place:<name> rule may be of a space and
// a tag at once.
func (p *placeNames) owns(r config.NameRule) bool {
	if p.scope.RoomID != "" {
		return strings.TrimSpace(r.Match) == p.scope.RoomID
	}
	return !domain.IsPlaceEntry(r.Match) && domain.NamesHome(r.Match, p.scope.Space, "")
}

// persons are the place's rules for one person each.
func (p *placeNames) persons() []config.NameRule {
	var out []config.NameRule
	for _, r := range p.shown.NameRules {
		if r.Sender != "" && p.owns(r) {
			out = append(out, r)
		}
	}
	return out
}

// set changes the place's rule for sender ("" everyone) in d. A place with none of its own
// starts from the one it follows, since the narrowest rule wins whole; last, so that no
// place:<name> rule wins over it.
func (p *placeNames) set(d *config.Display, sender string, change func(*config.NameRule)) {
	rule := config.NameRule{}
	if sender == "" {
		rule = nameRuleIn(*d, p.scope)
	}
	for _, r := range d.NameRules {
		if sender != "" && r.Sender == sender && p.owns(r) {
			rule = r
		}
	}
	rule.Match, rule.Sender = p.match, sender
	change(&rule)
	p.unset(d, sender)
	d.NameRules = append(d.NameRules, rule)
}

// unset takes away the place's own rule for sender ("" everyone).
func (p *placeNames) unset(d *config.Display, sender string) {
	d.NameRules = slices.DeleteFunc(d.NameRules, func(r config.NameRule) bool { return r.Sender == sender && p.owns(r) })
}

// changePlaceNames writes change; refused, the card says why.
func (u *ui) changePlaceNames(ctx context.Context, p *placeNames, change func(*config.Display)) {
	if p.busy || !p.read {
		return
	}
	p.busy, p.note = true, ""
	go func() {
		err := u.editConfig(ctx, func(c *config.Config) error {
			change(&c.Display)
			return nil
		})
		if err == nil {
			u.readPlaceNames(ctx, p)
		}
		u.mu.Lock()
		p.busy = false // once what was written shows, so the next change starts from it
		if err != nil {
			p.note = "Not changed: " + err.Error()
		}
		u.mu.Unlock()
		u.w.Invalidate()
	}()
}

// nameOne asks which of the place's people to name there, then their name.
func (u *ui) nameOne(ctx context.Context, p *placeNames) {
	ids := map[string]string{}
	ask := u.newPrompt("Name who in "+p.title+"?", "A person there", "", nil)
	for _, m := range p.people {
		if m.UserID == "" || domain.IsBridgeBot(m.UserID) {
			continue
		}
		label := p.personName(m.UserID) + " · " + m.UserID
		ids[label] = m.UserID
		ask.choices = append(ask.choices, label)
	}
	ask.take = func(label string) {
		id := cmp.Or(ids[label], label)
		if id == "" {
			return
		}
		if !slices.ContainsFunc(p.people, func(m domain.Member) bool { return m.UserID == id }) {
			p.note = "Pick one of the people listed."
			return
		}
		u.prompting = u.newPrompt("Name "+p.personName(id)+" in "+p.title, "Their name there", "", func(name string) {
			if name != "" {
				u.changePlaceNames(ctx, p, func(d *config.Display) {
					p.set(d, id, func(r *config.NameRule) { r.Name = name })
				})
			}
		})
	}
	u.prompting = ask
}

// personName is a person's whole name, their ID while unknown.
func (p *placeNames) personName(id string) string {
	if i := slices.IndexFunc(p.people, func(m domain.Member) bool { return m.UserID == id }); i >= 0 {
		return cmp.Or(p.people[i].KnownAs, p.people[i].Name())
	}
	return id
}

// placeNamesKey is a [keys] action while the card is up and its field has no focus.
func (u *ui) placeNamesKey(path string) bool {
	switch path {
	case "nav.back", "picker.close", "rail.edit":
		u.placeNames = nil
		return true
	}
	return false
}

// placeNamesClicks acts on the card's keys and clicks before it is drawn; false once it closed.
func (u *ui) placeNamesClicks(ctx context.Context, gtx C, p *placeNames) bool {
	esc, _ := fieldKeys(gtx, &p.strip, false)
	submit, _ := submitted(gtx, &p.strip)
	if esc || p.close.Clicked(gtx) {
		u.placeNames = nil
		return false
	}
	for i := range p.firstBtns {
		if p.firstBtns[i].Clicked(gtx) {
			u.changePlaceNames(ctx, p, func(d *config.Display) {
				p.set(d, "", func(r *config.NameRule) { r.FirstNameOnly = sendFrom(i) })
			})
		}
		if p.roomBtns[i].Clicked(gtx) {
			u.changePlaceNames(ctx, p, func(d *config.Display) {
				p.set(d, "", func(r *config.NameRule) { r.RoomNames = sendFrom(i) })
			})
		}
	}
	if p.saveStrip.Clicked(gtx) || submit {
		strip := p.strip.Text() // untrimmed: a suffix may start with its space
		u.changePlaceNames(ctx, p, func(d *config.Display) {
			p.set(d, "", func(r *config.NameRule) { r.Strip = strip })
		})
	}
	persons := p.persons()
	if len(p.personBtns) != len(persons) {
		p.personBtns = make([]widget.Clickable, len(persons))
	}
	for i := range persons {
		if p.personBtns[i].Clicked(gtx) {
			u.changePlaceNames(ctx, p, func(d *config.Display) { p.unset(d, persons[i].Sender) })
		}
	}
	if p.addPerson.Clicked(gtx) {
		u.nameOne(ctx, p)
	}
	if p.drop.Clicked(gtx) {
		u.changePlaceNames(ctx, p, func(d *config.Display) { p.unset(d, "") })
	}
	return true
}

// follows says whose rule the place's names follow now.
func (p *placeNames) follows() string {
	switch r := p.rule(); {
	case r.Match == "":
		return "No rule of its own: names show as everywhere."
	case !p.owns(r):
		return "Follows the rule of " + r.Match + "; a change here gives it its own."
	}
	return "Has a rule of its own."
}

// layoutPlaceNames draws the card over the window.
func (u *ui) layoutPlaceNames(ctx context.Context, gtx C) {
	p := u.placeNames
	if !u.placeNamesClicks(ctx, gtx, p) {
		return
	}
	u.layoutCard(gtx, &p.close, &p.card, func(gtx C) D {
		gtx.Constraints.Max.Y -= gtx.Dp(24) // the card's insets
		rows := u.placeNamesRows(p)
		return material.List(u.th, &p.list).Layout(gtx, len(rows), func(gtx C, i int) D {
			return layout.Inset{Bottom: unit.Dp(8)}.Layout(gtx, rows[i])
		})
	})
}

func (u *ui) placeNamesRows(p *placeNames) []layout.Widget {
	muted := func(text string) layout.Widget {
		l := material.Body2(u.th, text)
		l.Color = u.pal.muted
		return l.Layout
	}
	rows := []layout.Widget{material.H6(u.th, "Names in "+p.title).Layout}
	if !p.read {
		return append(rows, muted(cmp.Or(p.note, "Reading the name rules")))
	}
	rule, live := p.rule(), !p.busy
	rows = append(rows, muted(p.follows()))
	if p.scope.RoomID == "" {
		rows = append(rows, muted("A room in several places follows its home: [display] priority, then the rail's order."))
	}
	rooms := "Shape the names of rooms named after people too"
	if p.scope.RoomID != "" {
		rooms = "Shape this room's name too, when it is named after people"
	}
	rows = append(rows,
		func(gtx C) D {
			return u.threeWay(gtx, "First names only", &p.firstBtns, rule.FirstNameOnly, p.shown.FirstNameOnly, live)
		},
		func(gtx C) D {
			return u.threeWay(gtx, rooms, &p.roomBtns, rule.RoomNames, p.shown.ApplyRoomNameRules(), live)
		},
		func(gtx C) D {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(material.Body1(u.th, "Taken out of names (a regular expression)").Layout),
				layout.Rigid(func(gtx C) D {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Flexed(1, func(gtx C) D { return u.field(gtx, u.editor(&p.strip, `\s*\(WA\)$`).Layout) }),
						layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
						layout.Rigid(func(gtx C) D { return u.button(gtx, &p.saveStrip, "Save", live, false) }))
				}))
		})
	for i, r := range p.persons() {
		if i >= len(p.personBtns) {
			break // drawn next frame, once it has its button
		}
		rows = append(rows, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, material.Body1(u.th, p.personName(r.Sender)+" is "+cmp.Or(r.Name, "shown by a rule of their own")).Layout),
				layout.Rigid(func(gtx C) D { return u.button(gtx, &p.personBtns[i], "Remove", live, false) }))
		})
	}
	rows = append(rows, func(gtx C) D { return u.button(gtx, &p.addPerson, "Name one person here", live, false) })
	if rule.Match != "" && p.owns(rule) {
		rows = append(rows, func(gtx C) D { return u.button(gtx, &p.drop, "Remove this place's rule", live, false) })
	}
	if p.note != "" {
		rows = append(rows, muted(p.note))
	}
	return rows
}

// threeWay is a rule's switch that may be left to the setting everywhere.
func (u *ui) threeWay(gtx C, label string, btns *[3]widget.Clickable, set *bool, everywhere, enabled bool) D {
	word := map[bool]string{true: "on", false: "off"}
	at := 0
	if set != nil {
		at = map[bool]int{true: 1, false: 2}[*set]
	}
	cells := []cell{}
	for i, l := range []string{"As everywhere (" + word[everywhere] + ")", "On", "Off"} {
		cells = append(cells, rigid(func(gtx C) D { return u.button(gtx, &btns[i], l, enabled, i == at) }),
			rigid(layout.Spacer{Width: unit.Dp(6)}.Layout))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(material.Body1(u.th, label).Layout),
		layout.Rigid(func(gtx C) D { return u.row(gtx, cells...) }))
}

// renamed takes kithd naming people differently: the open room's messages, quotes and
// threads, the invitations, the previews and the people a mention offers. Reads overlap,
// so one a later read overtook leaves the names to that one.
func (u *ui) renamed(ctx context.Context) {
	u.mu.Lock()
	u.nameReads++
	mine, room := u.nameReads, u.timeline.room
	u.phone.asked, u.timeline.membersAsked = false, false
	u.mu.Unlock()
	u.w.Invalidate()
	go u.readInvites(ctx)
	if room == "" {
		return
	}
	cached, err := u.backend.CachedTimeline(ctx, room)
	if err != nil {
		log.Printf("names changed: %v", err)
		return
	}
	u.mu.Lock()
	if u.nameReads == mine && u.timeline.room == room {
		u.timeline.rename(cached)
	}
	u.mu.Unlock()
	u.w.Invalidate()
	u.loadThreads(ctx, room)
}

// rename names the senders of the messages held as named, read since, names them. Only the
// names are taken: a message held may be newer than named's.
func (t *timeline) rename(named []domain.Message) {
	by := make(map[string]*domain.Message, len(named))
	for i := range named {
		by[named[i].Sender] = &named[i]
	}
	take := func(m *domain.Message) {
		if n := by[m.Sender]; n != nil {
			m.SenderKnownAs, m.SenderShownAs = n.SenderKnownAs, n.SenderShownAs
		}
	}
	for i := range t.msgs {
		take(&t.msgs[i])
	}
	for _, q := range t.quotes {
		if q != nil {
			take(q)
		}
	}
}
