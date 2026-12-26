//go:build gio

package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// People and their phonebook cards, as the desktop's (people.ts, People.tsx), served by
// kithd from its [phonebook] dir: the toolbar's People lists the cards, narrowed as it
// is typed into (words, and key:value field terms); a row, [keys.timeline] person on a
// message or [keys.rooms] person on a DM opens a person's card: their identifiers and
// fields, each edited in place (commas make a list, nothing clears it), Add a field,
// everything they said, and your conversation with them. A field is written over the
// card as the window read it; told it changed since (a notes app, the TUI or another
// window wrote it), the window reads it again and writes its key onto it, unless the key
// no longer holds what the window showed or the card is another now: then it keeps what
// is there and says so.

// writeTries is how often one field is written, each try lost to another writer, before
// the card gives up: the desktop's.
const writeTries = 4

// peopleRows is how tall a card's list grows before it scrolls.
const peopleRows = 420

// peopleList is the People list while it is up: the field narrowing it, the cards kithd
// listed for the last query asked (read false until then), and the row under the arrows.
type peopleList struct {
	query       widget.Editor
	asked       int // counts the lists asked: an answer for an earlier one is dropped
	read        bool
	people      []*v1.PersonListed
	unreadable  []*v1.UnreadableCard
	note        string
	at          int
	btns        []widget.Clickable
	list        widget.List
	focused     bool
	close, card widget.Clickable
}

// personCard is a person's card while it is up: whom it names to kithd, what the window
// calls them, the card as kithd last answered it (nil while read), the field being
// written or the key being added, and while a field is with kithd, busy.
type personCard struct {
	who     *v1.PersonCardRequest
	name    string
	read    *v1.PersonCardResponse
	editing *fieldEdit
	adding  *addingField
	busy    bool
	note    string
	btns    []widget.Clickable
	list    widget.List

	add, said, convo, close, card widget.Clickable
}

// fieldEdit is a field being written: its key, whether the card writes it as a list,
// and whether the card holds it yet.
type fieldEdit struct {
	key          string
	list, fresh  bool
	field        widget.Editor
	focused      bool
	save, cancel widget.Clickable
}

// addingField offers the keys the folder's cards use that this one does not (nil while
// read), then a new one named.
type addingField struct {
	keys                []string
	btns                []widget.Clickable
	naming, focused     bool
	name                widget.Editor
	fresh, next, cancel widget.Clickable
}

// fieldsOf is card's identifiers then its fields, as it lists them.
func fieldsOf(card *v1.PhonebookCard) []*v1.CardField {
	return slices.Concat(card.GetIds(), card.GetFields())
}

// valuesOf is key's values on card; none when it holds no such key.
func valuesOf(card *v1.PhonebookCard, key string) []string {
	for _, f := range fieldsOf(card) {
		if f.GetKey() == key {
			return f.GetValues()
		}
	}
	return nil
}

// holds is whether card has key at all, and whether it writes it as a list.
func holds(card *v1.PhonebookCard, key string) (has, list bool) {
	for _, f := range fieldsOf(card) {
		if f.GetKey() == key {
			return true, f.GetList()
		}
	}
	return false, false
}

// valuesTyped is a field's text as values: commas between them, blanks dropped.
func valuesTyped(text string) []string {
	var out []string
	for v := range strings.SplitSeq(text, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// singleLine makes ed a one-line field that Enter submits, holding text with the caret
// at its end.
func singleLine(ed *widget.Editor, text string) {
	ed.SingleLine, ed.Submit = true, true
	ed.SetText(text)
	n := len([]rune(text))
	ed.SetCaret(n, n)
}

// writeField writes key = values over the card as shown. Told it changed since, it reads
// it again: on the same card (or still none) with key holding what was shown, the write
// is made onto it, at most writeTries times; on another card (renamed, a second one
// theirs, gone) or with key changed, what is there is kept (kept true). A failure other
// than ABORTED, or the last try's, is returned.
func writeField(ctx context.Context, b *daemon.Remote, who *v1.PersonCardRequest, name string, shown *v1.PersonCardResponse, key string, values []string, list bool) (read *v1.PersonCardResponse, kept bool, err error) {
	read = shown
	for tries := 1; ; tries++ {
		card, err := b.SetPersonField(ctx, &v1.SetPersonFieldRequest{
			Person: who.GetPerson(), Card: who.GetCard(), Name: name,
			Revision: read.GetCard().GetRevision(), Key: key, Values: values, List: list,
		})
		if err == nil {
			return &v1.PersonCardResponse{
				Card: card, Person: read.GetPerson(), Name: read.GetName(),
				People: read.GetPeople(), Conversation: read.GetConversation(),
			}, false, nil
		}
		if connect.CodeOf(err) != connect.CodeAborted || tries >= writeTries {
			return nil, false, fmt.Errorf("writing %s: %w", key, err)
		}
		if read, err = b.PersonCard(ctx, who); err != nil {
			return nil, false, fmt.Errorf("reading the card again: %w", err)
		}
		was := shown.GetCard().GetCard()
		if (was != "" && read.GetCard().GetCard() != was) || !slices.Equal(valuesOf(read.GetCard(), key), valuesOf(shown.GetCard(), key)) {
			return read, true, nil
		}
	}
}

// peopleButton is the toolbar's People: the list, or back from it.
func (u *ui) peopleButton(ctx context.Context) layout.Widget {
	return func(gtx C) D {
		if u.nav.people.Clicked(gtx) {
			if u.people == nil {
				u.openPeople(ctx)
			} else {
				u.people, u.person = nil, nil
			}
		}
		return u.toolbarIcon(gtx, &u.nav.people, peopleIcon, "People", u.people != nil)
	}
}

// openPeople opens the People list, every card the profile shows.
func (u *ui) openPeople(ctx context.Context) {
	l := &peopleList{list: widget.List{List: layout.List{Axis: layout.Vertical}}}
	singleLine(&l.query, "")
	u.people = l
	u.findPeople(ctx, l)
}

// findPeople asks kithd for the cards l's field narrows to; only the last asked is listed.
func (u *ui) findPeople(ctx context.Context, l *peopleList) {
	l.asked++
	mine, query := l.asked, l.query.Text()
	go func() {
		r, err := u.backend.People(ctx, query)
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		if u.people != l || l.asked != mine {
			return // closed, or typed into since
		}
		l.read, l.people, l.unreadable, l.note, l.at = true, r.GetPeople(), r.GetUnreadable(), "", 0
		if err != nil {
			l.note = "Could not read the phonebook: " + err.Error()
		}
		l.btns = make([]widget.Clickable, len(l.people))
	}()
}

// openPerson opens whom's card, read afresh; name is what the window calls them ("" the
// card's own name).
func (u *ui) openPerson(ctx context.Context, whom *v1.PersonCardRequest, name string) {
	c := &personCard{who: whom, name: name, list: widget.List{List: layout.List{Axis: layout.Vertical}}}
	u.person, u.blur = c, true
	go func() {
		r, err := u.backend.PersonCard(ctx, whom)
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		if u.person != c {
			return // closed, or another opened since
		}
		if err != nil {
			c.note = "Could not read the card: " + err.Error()
			return
		}
		if r.GetPerson() != "" {
			c.who = &v1.PersonCardRequest{Person: r.GetPerson()} // a DM's person by their ID from now on
		}
		c.name, c.read = cmp.Or(c.name, r.GetName(), r.GetCard().GetCard(), r.GetPerson()), r
	}()
}

// openListed opens the card People listed, or a person with no card yet by their ID.
func (u *ui) openListed(ctx context.Context, p *v1.PersonListed) {
	if p.GetCard() == "" {
		u.openPerson(ctx, &v1.PersonCardRequest{Person: p.GetPerson()}, p.GetName())
		return
	}
	u.openPerson(ctx, &v1.PersonCardRequest{Card: p.GetCard()}, p.GetCard())
}

// closePerson puts the card away; the People list under it, if up, takes the keys back.
func (u *ui) closePerson() {
	u.person = nil
	if u.people != nil {
		u.people.focused = false
	}
}

// edit opens key's field for writing, its values as the card holds them.
func (c *personCard) edit(key string) {
	if c.read == nil || c.busy {
		return
	}
	has, list := holds(c.read.GetCard(), key)
	e := &fieldEdit{key: key, list: list, fresh: !has}
	singleLine(&e.field, strings.Join(valuesOf(c.read.GetCard(), key), ", "))
	c.editing, c.adding, c.note = e, nil, ""
}

// addField offers the keys the folder's cards use that this one does not, then a new one.
func (u *ui) addField(ctx context.Context, c *personCard) {
	if c.read == nil || c.busy {
		return
	}
	a := &addingField{}
	singleLine(&a.name, "")
	c.editing, c.adding, c.note = nil, a, ""
	go func() {
		keys, err := u.backend.PersonKeys(ctx)
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		if u.person != c || c.adding != a {
			return
		}
		a.keys = []string{}
		for _, k := range keys {
			if has, _ := holds(c.read.GetCard(), k); !has {
				a.keys = append(a.keys, k)
			}
		}
		a.btns = make([]widget.Clickable, len(a.keys))
		if err != nil {
			c.note = "Could not read the keys the cards use: " + err.Error()
		}
	}()
}

// saveField writes the field being edited: commas make a list, nothing clears it. A
// person with no card gets one at the first value written.
func (u *ui) saveField(ctx context.Context, c *personCard) {
	e := c.editing
	if c.read == nil || e == nil || c.busy {
		return
	}
	values := valuesTyped(e.field.Text())
	if c.read.GetCard().GetCard() == "" && len(values) == 0 {
		c.editing = nil
		return
	}
	c.busy, c.note = true, ""
	who, name, shown := c.who, c.name, c.read
	go func() {
		read, kept, err := writeField(ctx, u.backend, who, name, shown, e.key, values, e.list)
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		if u.person != c {
			return
		}
		c.busy = false
		if err != nil {
			c.note = "Not written: " + err.Error()
			return
		}
		c.read, c.editing = read, nil
		if kept {
			c.note = e.key + " was changed elsewhere meanwhile, or the card is not the one shown: it is shown as it is now, and nothing was written."
		}
	}()
}

// searchSaid lists everything the person going by people said, in every room of the
// profile: the TUI's "Everything they said".
func (u *ui) searchSaid(ctx context.Context, name string, people []string) {
	s := &searchView{list: widget.List{List: layout.List{Axis: layout.Vertical}}, about: name}
	u.searching = s
	u.toPane(paneRooms)
	if len(people) == 0 {
		s.note = "kith knows no ID of " + name + "'s"
		return
	}
	u.searchFor(ctx, s, domain.SearchRequest{Filter: domain.SearchFilter{Senders: people}, Rooms: domain.EveryRoom(), Limit: searchLimit})
}

// fieldKeys reads Esc and the arrows on ed: true on Esc, and the arrows' step.
func fieldKeys(gtx C, ed *widget.Editor, arrows bool) (esc bool, step int) {
	filters := []event.Filter{key.Filter{Focus: ed, Name: key.NameEscape}}
	if arrows {
		filters = append(filters, key.Filter{Focus: ed, Name: key.NameUpArrow}, key.Filter{Focus: ed, Name: key.NameDownArrow})
	}
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			return esc, step
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			switch e.Name {
			case key.NameEscape:
				esc = true
			case key.NameUpArrow:
				step--
			default:
				step++
			}
		}
	}
}

// submitted is whether Enter was pressed in ed, and whether it was typed into.
func submitted(gtx C, ed *widget.Editor) (submit, changed bool) {
	for {
		ev, ok := ed.Update(gtx)
		if !ok {
			return submit, changed
		}
		switch ev.(type) {
		case widget.SubmitEvent:
			submit = true
		case widget.ChangeEvent:
			changed = true
		}
	}
}

// peopleKey is a [keys] action on the People list while its field is not focused; false
// for one it does not take.
func (u *ui) peopleKey(ctx context.Context, path string) bool {
	l := u.people
	switch path {
	case "nav.up":
		l.at = max(0, l.at-1)
	case "nav.down":
		l.at = max(0, min(len(l.people)-1, l.at+1))
	case "nav.open", "picker.accept":
		if l.at < len(l.people) {
			u.openListed(ctx, l.people[l.at])
		}
	case "picker.filter":
		l.focused = false
	case "nav.back", "picker.close":
		u.people = nil
	default:
		return false
	}
	return true
}

// personKey is a [keys] action on a person's card while no field of it is being written.
func (u *ui) personKey(path string) bool {
	switch path {
	case "nav.back", "picker.close", "timeline.person", "rooms.person":
		u.closePerson()
		return true
	}
	return false
}

// layoutPeople draws the People list over the window, and takes its field's keys: Esc
// closes, the arrows move, Enter opens the card under them.
func (u *ui) layoutPeople(ctx context.Context, gtx C) {
	l := u.people
	if !l.focused && u.person == nil {
		l.focused, u.focus = true, &l.query
	}
	esc, step := fieldKeys(gtx, &l.query, true)
	submit, changed := submitted(gtx, &l.query)
	if esc || l.close.Clicked(gtx) {
		u.people = nil
		return
	}
	l.at = max(0, min(len(l.people)-1, l.at+step))
	if changed {
		u.findPeople(ctx, l)
	}
	for i := range l.btns {
		if l.btns[i].Clicked(gtx) {
			l.at, submit = i, true
		}
	}
	if submit && l.at < len(l.people) {
		u.openListed(ctx, l.people[l.at])
	}
	u.layoutCard(gtx, &l.close, &l.card, func(gtx C) D {
		rows := []layout.FlexChild{
			layout.Rigid(material.H6(u.th, "People").Layout),
			layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
			layout.Rigid(func(gtx C) D { return u.field(gtx, u.editor(&l.query, "Name, or a field: role:attorney").Layout) }),
		}
		switch {
		case !l.read:
			rows = append(rows, u.muted("Reading the phonebook"))
		case len(l.people) == 0 && l.note == "" && strings.TrimSpace(l.query.Text()) == "":
			rows = append(rows, u.muted("The phonebook has no cards yet: a person's card makes one."))
		case len(l.people) == 0 && l.note == "":
			rows = append(rows, u.muted("No card matches."))
		}
		rows = append(rows, layout.Rigid(func(gtx C) D {
			gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, gtx.Dp(peopleRows))
			return material.List(u.th, &l.list).Layout(gtx, len(l.people), func(gtx C, i int) D {
				return u.cardRow(gtx, &l.btns[i], i == l.at, func(gtx C) D { return u.layoutListed(gtx, l.people[i]) })
			})
		}))
		if len(l.unreadable) > 0 {
			names := make([]string, len(l.unreadable))
			for i, c := range l.unreadable {
				names[i] = c.GetCard() + ".md"
			}
			rows = append(rows, u.muted("Not read, their front matter is not YAML kith can read: "+strings.Join(names, " ")))
		}
		if l.note != "" {
			rows = append(rows, u.muted(l.note))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
	})
}

// layoutListed is one card People lists: its name, its aliases, and the keys the query
// matched and the identifiers it holds; or a person with no card yet, by their name.
func (u *ui) layoutListed(gtx C, p *v1.PersonListed) D {
	var keys []string
	for _, m := range p.GetMatched() {
		keys = append(keys, m.GetKey()+": "+strings.Join(m.GetValues(), ", "))
	}
	if ids := p.GetIdKeys(); len(ids) > 0 {
		keys = append(keys, strings.Join(ids, " · "))
	}
	if p.GetCard() == "" {
		keys = append(keys, "no card yet")
	}
	rows := []layout.FlexChild{layout.Rigid(material.Body1(u.th, cmp.Or(p.GetCard(), p.GetName())).Layout)}
	for _, line := range []string{strings.Join(p.GetAliases(), ", "), strings.Join(keys, " · ")} {
		if line != "" {
			l := material.Caption(u.th, line)
			l.Color = u.pal.muted
			rows = append(rows, layout.Rigid(l.Layout))
		}
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
}

// muted is a line of the card in the muted color.
func (u *ui) muted(text string) layout.FlexChild {
	return layout.Rigid(func(gtx C) D {
		l := material.Body2(u.th, text)
		l.Color = u.pal.muted
		return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, l.Layout)
	})
}

// personClicks acts on the card's buttons and its fields' keys before it is drawn.
func (u *ui) personClicks(ctx context.Context, gtx C, c *personCard) {
	u.fieldClicks(ctx, gtx, c)
	for i, f := range fieldsOf(c.read.GetCard()) {
		if i < len(c.btns) && c.btns[i].Clicked(gtx) && c.adding == nil {
			c.edit(f.GetKey())
		}
	}
	if c.add.Clicked(gtx) && c.editing == nil && c.adding == nil {
		u.addField(ctx, c)
	}
	if c.read != nil && c.said.Clicked(gtx) {
		u.searchSaid(ctx, c.name, c.read.GetPeople())
		u.person, u.people = nil, nil
	}
	if c.read != nil && c.convo.Clicked(gtx) && c.read.GetConversation() != "" {
		u.person, u.people = nil, nil
		u.openLocked(ctx, domain.RoomID(c.read.GetConversation()))
	}
}

// fieldClicks acts on the field being written and on Add a field: Enter or Save writes,
// Esc or Cancel puts it away.
func (u *ui) fieldClicks(ctx context.Context, gtx C, c *personCard) {
	if e := c.editing; e != nil {
		esc, _ := fieldKeys(gtx, &e.field, false)
		submit, _ := submitted(gtx, &e.field)
		switch {
		case (esc || e.cancel.Clicked(gtx)) && !c.busy:
			c.editing = nil
		case submit || e.save.Clicked(gtx):
			u.saveField(ctx, c)
		}
	}
	if a := c.adding; a != nil {
		esc, _ := fieldKeys(gtx, &a.name, false)
		submit, _ := submitted(gtx, &a.name)
		for i := range a.btns {
			if a.btns[i].Clicked(gtx) {
				c.edit(a.keys[i])
			}
		}
		switch {
		case esc || a.cancel.Clicked(gtx):
			c.adding = nil
		case a.fresh.Clicked(gtx):
			a.naming = true
		case submit || a.next.Clicked(gtx):
			if k := strings.TrimSpace(a.name.Text()); k != "" {
				c.edit(k)
			} else {
				c.adding = nil // no name puts Add a field away
			}
		}
	}
}

// layoutPerson draws a person's card over the window.
func (u *ui) layoutPerson(ctx context.Context, gtx C) {
	c := u.person
	if c.close.Clicked(gtx) && !c.busy {
		u.closePerson()
		return
	}
	u.personClicks(ctx, gtx, c)
	if u.person != c {
		return
	}
	if e := c.editing; e != nil && !e.focused {
		e.focused, u.focus = true, &e.field
	}
	if a := c.adding; a != nil && a.naming && !a.focused {
		a.focused, u.focus = true, &a.name
	}
	fields := fieldsOf(c.read.GetCard())
	if len(c.btns) < len(fields) {
		c.btns = make([]widget.Clickable, len(fields))
	}
	u.layoutCard(gtx, &c.close, &c.card, func(gtx C) D {
		file := c.read.GetCard().GetCard()
		rows := []layout.FlexChild{layout.Rigid(material.H6(u.th, c.title()).Layout)}
		if c.read == nil {
			if c.note == "" {
				rows = append(rows, u.muted("Reading the card"))
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, append(rows, u.notes(c.note)...)...)
		}
		n := len(fields)
		if e := c.editing; e != nil && e.fresh {
			n++
		}
		rows = append(rows, layout.Rigid(func(gtx C) D {
			gtx.Constraints.Max.Y = min(gtx.Constraints.Max.Y, gtx.Dp(peopleRows))
			return material.List(u.th, &c.list).Layout(gtx, n, func(gtx C, i int) D {
				if i == len(fields) {
					return u.layoutEditing(gtx, c)
				}
				return u.layoutCardField(gtx, c, i, fields[i])
			})
		}))
		if file == "" && c.editing == nil {
			rows = append(rows, u.muted("A card is made, after them, the first time a field is written."))
		}
		if c.adding != nil {
			rows = append(rows, layout.Rigid(func(gtx C) D { return u.layoutAdding(gtx, c.adding) }))
		}
		rows = append(rows, layout.Rigid(func(gtx C) D { return u.layoutPersonActions(gtx, c) }))
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, append(rows, u.notes(c.note)...)...)
	})
}

// title is the card's head: what the window calls them, and their card's file.
func (c *personCard) title() string {
	switch file := c.read.GetCard().GetCard(); {
	case c.read == nil:
		return c.name
	case file != "":
		return c.name + "   " + file + ".md"
	default:
		return c.name + "   no card yet"
	}
}

// layoutPersonActions is the card's buttons: Add a field, Everything they said, and Your
// conversation when there is one.
func (u *ui) layoutPersonActions(gtx C, c *personCard) D {
	gap := layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout)
	buttons := []layout.FlexChild{
		layout.Rigid(func(gtx C) D {
			return u.button(gtx, &c.add, "Add a field", !c.busy && c.editing == nil && c.adding == nil, false)
		}), gap,
		layout.Rigid(func(gtx C) D { return u.button(gtx, &c.said, "Everything they said", true, false) }),
	}
	if c.read.GetConversation() != "" {
		buttons = append(buttons, gap, layout.Rigid(func(gtx C) D { return u.button(gtx, &c.convo, "Your conversation", true, false) }))
	}
	return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, func(gtx C) D { return layout.Flex{}.Layout(gtx, buttons...) })
}

// notes is the card's note as a line, when it has one.
func (u *ui) notes(note string) []layout.FlexChild {
	if note == "" {
		return nil
	}
	return []layout.FlexChild{u.muted(note)}
}

// layoutCardField is one key of the card: written in place while edited, else a row a
// click edits.
func (u *ui) layoutCardField(gtx C, c *personCard, i int, f *v1.CardField) D {
	if e := c.editing; e != nil && e.key == f.GetKey() {
		return u.layoutEditing(gtx, c)
	}
	return u.cardRow(gtx, &c.btns[i], false, func(gtx C) D {
		k := material.Caption(u.th, f.GetKey())
		k.Color = u.pal.muted
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(k.Layout),
			layout.Rigid(material.Body1(u.th, strings.Join(f.GetValues(), ", ")).Layout),
		)
	})
}

// layoutEditing is the field being written: its key, the values typed, Save and Cancel.
func (u *ui) layoutEditing(gtx C, c *personCard) D {
	e := c.editing
	e.field.ReadOnly = c.busy
	save := "Save"
	if c.busy {
		save = "Writing"
	}
	k := material.Caption(u.th, e.key)
	k.Color = u.pal.muted
	gap := layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout)
	return layout.UniformInset(unit.Dp(6)).Layout(gtx, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(k.Layout),
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D { return u.field(gtx, u.editor(&e.field, e.key).Layout) }), gap,
					layout.Rigid(func(gtx C) D { return u.button(gtx, &e.save, save, !c.busy, true) }), gap,
					layout.Rigid(func(gtx C) D { return u.button(gtx, &e.cancel, "Cancel", !c.busy, false) }),
				)
			}),
			u.muted("Commas make a list; nothing clears it."),
		)
	})
}

// layoutAdding is Add a field: the keys the folder's cards use, and a new one, named.
func (u *ui) layoutAdding(gtx C, a *addingField) D {
	gap := layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout)
	cancel := layout.Rigid(func(gtx C) D { return u.button(gtx, &a.cancel, "Cancel", true, false) })
	if a.naming {
		return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, func(gtx C) D { return u.field(gtx, u.editor(&a.name, "Its name: birthday, role, pets").Layout) }), gap,
				layout.Rigid(func(gtx C) D { return u.button(gtx, &a.next, "Next", true, true) }), gap, cancel,
			)
		})
	}
	rows := []layout.FlexChild{layout.Rigid(material.Subtitle1(u.th, "Add a field").Layout)}
	if a.keys == nil {
		rows = append(rows, u.muted("Reading the keys the cards use"))
	}
	for i, k := range a.keys {
		rows = append(rows, layout.Rigid(func(gtx C) D { return u.cardRow(gtx, &a.btns[i], false, material.Body1(u.th, k).Layout) }))
	}
	rows = append(rows,
		layout.Rigid(func(gtx C) D {
			return u.cardRow(gtx, &a.fresh, false, material.Body1(u.th, "New field: name it").Layout)
		}),
		cancel,
	)
	return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, func(gtx C) D { return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...) })
}
