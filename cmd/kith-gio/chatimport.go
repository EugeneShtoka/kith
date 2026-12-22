//go:build gio

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/filedialog"
)

// The settings page's chat import, as the desktop's (ChatImport.tsx, chatimport.ts) and
// the TUI's :import: a chat a phone exported (WhatsApp's Export chat) brought into a
// chat's history. kithd reads the export (PreviewChatImport, the file uploaded), the page
// chooses the chat among kithd's offers or any other, then who each name is
// (ChatImportSenders), then kithd imports what is older than the chat's oldest message
// (ApplyChatImport). One import runs at a time: an answer for a step moved on from, or
// an import canceled, is dropped; a step that fails goes back to the one before, said why.

// importStep is where an import stands.
type importStep int

const (
	importIdle    importStep = iota
	importBusy               // waiting on kithd; note says for what
	importChat               // choosing the chat
	importSenders            // who wrote it
)

// otherRooms is how many chats a filter for somewhere else lists.
const otherRooms = 8

// importView is the section: its step and what it says, the export kithd read, the chat
// chosen, who each name is taken as, and its widgets.
type importView struct {
	step     importStep
	note     string
	gen      int // counts the steps asked: an answer for an earlier one is dropped
	zone     string
	export   domain.ChatExport
	room     domain.RoomID
	roomName string
	senders  domain.ExportSenders
	who      map[string]string // a name's member ID; "" or absent: as written

	choose, cancel, back, apply widget.Clickable
	here                        []widget.Clickable // each chat kithd offers
	filter                      widget.Editor      // somewhere else
	there                       []widget.Clickable // each chat the filter lists
	as                          [][]widget.Clickable
	others                      []widget.Editor // each name's filter over the members
}

// chooseExport asks for the export, which kithd then reads; none chosen changes nothing.
func (u *ui) chooseExport(ctx context.Context) {
	v := &u.imports
	if v.step == importBusy {
		return
	}
	v.gen++
	gen := v.gen
	*v = importView{step: importBusy, note: "Reading the export…", gen: gen}
	go func() {
		path, err := filedialog.File(ctx, "The chat export")
		if err != nil {
			u.mu.Lock()
			defer u.mu.Unlock()
			defer u.w.Invalidate()
			if u.imports.gen == gen {
				u.imports = importView{gen: gen}
				if !errors.Is(err, filedialog.ErrCanceled) {
					u.imports.note = "Could not choose the export: " + err.Error()
				}
			}
			return
		}
		u.readExport(ctx, gen, path)
	}()
}

// readExport has kithd read the export at path, in this machine's zone, for import gen.
func (u *ui) readExport(ctx context.Context, gen int, path string) {
	zone := localZone()
	export, err := u.backend.PreviewChatImport(ctx, path, zone)
	u.mu.Lock()
	defer u.mu.Unlock()
	defer u.w.Invalidate()
	v := &u.imports
	if v.gen != gen {
		return
	}
	if err != nil {
		*v = importView{gen: gen, note: "Could not read the export: " + err.Error()}
		return
	}
	*v = importView{gen: gen, step: importChat, zone: zone, export: export}
	singleLine(&v.filter, "")
}

// importInto matches the export's names to room's members.
func (u *ui) importInto(ctx context.Context, room domain.RoomID) {
	v := &u.imports
	if v.step != importChat {
		return
	}
	v.gen++
	gen, upload, zone := v.gen, v.export.Upload, v.zone
	v.step, v.note, v.room, v.roomName = importBusy, "Matching who wrote it…", room, u.roomNamed(room)
	go func() {
		senders, err := u.backend.ChatImportSenders(ctx, upload, zone, room)
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		if v.gen != gen {
			return
		}
		if err != nil {
			v.step, v.note = importChat, "Could not match who wrote it: "+err.Error()
			return
		}
		v.step, v.note, v.senders, v.who = importSenders, "", senders, map[string]string{}
		v.as, v.others = make([][]widget.Clickable, len(senders.Senders)), make([]widget.Editor, len(senders.Senders))
		for i, s := range senders.Senders {
			singleLine(&v.others[i], "")
			if s.Chosen != "" {
				v.who[s.Name] = s.Chosen
			}
		}
	}()
}

// importBack goes from who wrote it back to choosing the chat.
func (u *ui) importBack() {
	v := &u.imports
	if v.step == importSenders {
		v.gen++
		v.step, v.note, v.senders, v.who = importChat, "", domain.ExportSenders{}, nil
	}
}

// applyImport imports the export into the chat chosen, each name as chosen.
func (u *ui) applyImport(ctx context.Context) {
	v := &u.imports
	if v.step != importSenders {
		return
	}
	v.gen++
	gen, upload, zone, room, name := v.gen, v.export.Upload, v.zone, v.room, v.roomName
	senders := make(map[string]string, len(v.who))
	for n, id := range v.who {
		if id != "" {
			senders[n] = id
		}
	}
	v.step, v.note = importBusy, "Importing the chat…"
	go func() {
		added, err := u.backend.ApplyChatImport(ctx, upload, zone, room, senders)
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		if v.gen != gen {
			return
		}
		if err != nil {
			v.step, v.note = importSenders, "Could not import the chat: "+err.Error()
			return
		}
		*v = importView{gen: gen, note: fmt.Sprintf("Imported %s into %s.", plural(added, "message"), name)} // kithd used the upload up
	}()
}

// cancelImport drops the import; what kithd staged it removes once idle for an hour.
func (u *ui) cancelImport() {
	u.imports = importView{gen: u.imports.gen + 1}
}

// localZone is this machine's zone by IANA name, which the phone that exported a chat
// most likely wrote its times in; "" when it has none to name, for kithd's own (the
// TUI's).
func localZone() string {
	tz := strings.TrimPrefix(os.Getenv("TZ"), ":")
	if tz == "" {
		tz, _ = os.Readlink("/etc/localtime") // none: no zone to name
	}
	if _, zone, ok := strings.Cut(tz, "zoneinfo/"); ok {
		return zone
	}
	if strings.HasPrefix(tz, "/") {
		return ""
	}
	return tz
}

// plural is n with word, plural when not one.
func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// matching are up to n of what has a name holding every word of query, in order; none
// for no query.
func matching[T any](all []T, name func(T) string, query string, n int) []T {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return nil
	}
	var out []T
	for _, x := range all {
		lower := strings.ToLower(name(x))
		if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(lower, w) }) {
			if out = append(out, x); len(out) == n {
				break
			}
		}
	}
	return out
}

// importClicks acts on the section's clicks before the page is drawn.
func (u *ui) importClicks(ctx context.Context, gtx C) {
	v := &u.imports
	if v.choose.Clicked(gtx) {
		u.chooseExport(ctx)
	}
	if v.cancel.Clicked(gtx) {
		u.cancelImport()
		return
	}
	switch v.step {
	case importChat:
		for i := range min(len(v.here), len(v.export.Rooms)) {
			if v.here[i].Clicked(gtx) {
				u.importInto(ctx, v.export.Rooms[i].ID)
			}
		}
		listed := matching(u.rooms, u.roomName, v.filter.Text(), otherRooms)
		for i := range min(len(v.there), len(listed)) {
			if v.there[i].Clicked(gtx) {
				u.importInto(ctx, listed[i].ID)
			}
		}
	case importSenders:
		u.senderClicks(gtx)
		if v.back.Clicked(gtx) {
			u.importBack()
		}
		if v.apply.Clicked(gtx) {
			u.applyImport(ctx)
		}
	case importIdle, importBusy:
	}
}

// senderClicks takes each name as the member clicked, or as written.
func (u *ui) senderClicks(gtx C) {
	v := &u.imports
	for i, s := range v.senders.Senders {
		choices := u.senderChoices(i, s)
		for j := range min(len(v.as[i]), len(choices)) {
			if v.as[i][j].Clicked(gtx) {
				v.who[s.Name] = choices[j].UserID
			}
		}
	}
}

// senderChoices are what a name may be taken as: its likely members, those its filter
// lists, and as written (a Member with no ID).
func (u *ui) senderChoices(i int, s domain.ExportSender) []domain.Member {
	v := &u.imports
	others := slices.DeleteFunc(slices.Clone(v.senders.Members), func(m domain.Member) bool {
		return slices.ContainsFunc(s.Likely, func(l domain.Member) bool { return l.UserID == m.UserID })
	})
	return slices.Concat(s.Likely, matching(others, domain.Member.Name, v.others[i].Text(), 5), []domain.Member{{}})
}

// importRows are the section's rows, by its step.
func (u *ui) importRows() []layout.Widget {
	v := &u.imports
	rows := []layout.Widget{
		func(gtx C) D {
			return layout.Inset{Top: unit.Dp(10)}.Layout(gtx, material.H6(u.th, "Import a chat").Layout)
		},
		u.detail("A chat's older history, from the phone's Export chat (WhatsApp's: the .zip, or the .txt in it). Only what is older than the chat's oldest message here is added, as text."),
	}
	if v.note != "" {
		rows = append(rows, u.detail(v.note))
	}
	cancel := func(gtx C) D { return u.button(gtx, &v.cancel, "Cancel", true, false) }
	switch v.step {
	case importIdle:
		rows = append(rows, func(gtx C) D {
			return layout.Flex{}.Layout(gtx, layout.Rigid(func(gtx C) D { return u.button(gtx, &v.choose, "Choose the export", true, false) }))
		})
	case importChat:
		rows = append(rows, u.chatRows()...)
		rows = append(rows, func(gtx C) D { return layout.Flex{}.Layout(gtx, layout.Rigid(cancel)) })
	case importSenders:
		rows = append(rows, u.senderRows()...)
		rows = append(rows, func(gtx C) D {
			gap := layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout)
			return layout.Flex{}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					return u.button(gtx, &v.apply, "Import "+plural(v.senders.Adds, "older message"), true, false)
				}), gap,
				layout.Rigid(func(gtx C) D { return u.button(gtx, &v.back, "Back", true, false) }), gap,
				layout.Rigid(cancel))
		})
	case importBusy:
	}
	return rows
}

// chatRows are the chats kithd says the export may be, each with why, then somewhere
// else: a filter over every chat, listing what it matches.
func (u *ui) chatRows() []layout.Widget {
	v := &u.imports
	e := v.export
	span := e.First.Local().Format(time.DateOnly) + " – " + e.Last.Local().Format(time.DateOnly)
	rows := []layout.Widget{func(gtx C) D {
		return material.Subtitle1(u.th, fmt.Sprintf("%s: %s, %s", e.Title, plural(e.Messages, "message"), span)).Layout(gtx)
	}}
	v.here = sized(v.here, len(e.Rooms))
	for i := range e.Rooms {
		r := &e.Rooms[i]
		var why []string
		if r.Found > 0 {
			why = append(why, "has "+plural(r.Found, "message")+" of it")
		}
		if r.Named {
			why = append(why, "the file is named after it")
		}
		why = append(why, "adds "+plural(r.Adds, "older message"))
		rows = append(rows, u.chatRow(u.roomNamed(r.ID), strings.Join(why, " · "), &v.here[i], "Import here"))
	}
	rows = append(rows, func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(material.Body1(u.th, "Somewhere else  ").Layout),
			layout.Flexed(1, func(gtx C) D { return u.field(gtx, u.editor(&v.filter, "a chat's name").Layout) }),
		)
	})
	listed := matching(u.rooms, u.roomName, v.filter.Text(), otherRooms)
	v.there = sized(v.there, len(listed))
	for i := range listed {
		rows = append(rows, u.chatRow(cmp.Or(u.roomName(listed[i]), string(listed[i].ID)), "", &v.there[i], "Import there"))
	}
	return rows
}

// chatRow is a chat's row: its name, a detail, and its button.
func (u *ui) chatRow(name, detail string, btn *widget.Clickable, label string) layout.Widget {
	return func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(material.Body1(u.th, name+"  ").Layout),
			layout.Flexed(1, u.detail(detail)),
			layout.Rigid(func(gtx C) D { return u.button(gtx, btn, label, true, false) }),
		)
	}
}

// senderRows are the export's names, each with what it may be taken as, the one chosen
// on, and a filter for any other member.
func (u *ui) senderRows() []layout.Widget {
	v := &u.imports
	rows := []layout.Widget{material.Subtitle1(u.th, "Who wrote it, in "+v.roomName).Layout}
	for i, s := range v.senders.Senders {
		choices := u.senderChoices(i, s)
		v.as[i] = sized(v.as[i], len(choices))
		btns := v.as[i]
		rows = append(rows, func(gtx C) D {
			children := []layout.FlexChild{layout.Rigid(material.Body1(u.th, s.Name+"  ").Layout),
				layout.Rigid(u.detail(plural(s.Messages, "message") + "  "))}
			for j, m := range choices {
				label := cmp.Or(m.Name(), "as written, no one's")
				children = append(children, layout.Rigid(func(gtx C) D {
					return layout.Inset{Right: unit.Dp(4)}.Layout(gtx, func(gtx C) D { return u.button(gtx, &btns[j], label, true, v.who[s.Name] == m.UserID) })
				}))
			}
			children = append(children, layout.Rigid(func(gtx C) D {
				gtx.Constraints.Min.X, gtx.Constraints.Max.X = gtx.Dp(160), gtx.Dp(160)
				return u.field(gtx, u.editor(&v.others[i], "someone else").Layout)
			}))
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
		})
	}
	return rows
}
