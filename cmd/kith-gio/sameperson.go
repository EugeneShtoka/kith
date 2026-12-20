//go:build gio

package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"slices"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/filedialog"
)

// "Same person as", as the desktop's PersonEditor and the TUI's alias flow: [keys.timeline]
// name on a message makes its sender one of your people ([[display.identity]]): one
// already made, or a new one named; with their own color, and their picture: each
// account's own, one account's for all, or a picture of your own, kept by kithd
// (SavePicture). Esc, Cancel or a click outside closes it, nothing written.

// defaultColor is the color a person's own color starts at, the desktop's.
const defaultColor = "#1f6feb"

// pictureChoice is a picture a person may have: what the identity's picture is set to,
// and what to call it.
type pictureChoice struct{ value, label string }

// savedPicture is whether picture is one of your own kithd keeps ("file:<hash>"), not an
// account's.
func savedPicture(picture string) bool { return strings.HasPrefix(picture, "file:") }

// pictureChoices are the pictures person (nil for a new one) may have once account is
// one of theirs: each account's own (another of theirs where one has none), one
// account's for all, or the picture of their own they have.
func pictureChoices(person *config.Identity, account string) []pictureChoice {
	out := []pictureChoice{{"", "each account's own, else another of theirs"}}
	var ids []string
	if person != nil {
		ids = slices.DeleteFunc(slices.Clone(person.IDs), func(id string) bool { return id == account })
	}
	for _, id := range append(ids, account) {
		out = append(out, pictureChoice{id, id + "'s, for all"})
	}
	if person != nil && savedPicture(person.Picture) {
		out = append(out, pictureChoice{person.Picture, "the picture you saved for them"})
	}
	return out
}

// sameAs is the card while it is up: the account and what the window calls it, your
// people (read false until kithd answers), whom it is to be one of ("" a new person,
// named in the field), their color and picture, and while kithd keeps a picture or
// writes, busy.
type sameAs struct {
	account, name string
	read          bool
	people        []config.Identity
	alias         string
	named         widget.Editor
	colored       widget.Bool
	color         widget.Editor
	picture       string
	busy          bool
	note          string
	focused       bool
	whoBtns       []widget.Clickable // a new person, then each of people
	picBtns       []widget.Clickable

	own, save, cancel, close, card widget.Clickable
}

// samePerson opens the card for account (shown as name), its person picked once your
// people are read.
func (u *ui) samePerson(ctx context.Context, account, name string) {
	s := &sameAs{account: account, name: name}
	singleLine(&s.named, name)
	singleLine(&s.color, defaultColor)
	u.sameAs, u.blur = s, true
	go func() {
		got, err := u.backend.Identities(ctx)
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		if u.sameAs != s {
			return
		}
		s.read, s.people, s.whoBtns = true, got, make([]widget.Clickable, len(got)+1)
		if err != nil {
			s.note = "Could not read your people: " + err.Error()
		}
		if i := slices.IndexFunc(got, func(id config.Identity) bool { return slices.Contains(id.IDs, account) }); i >= 0 {
			s.pick(got[i].Alias) // theirs already
		}
	}()
}

// person is the one picked, nil for a new person.
func (s *sameAs) person() *config.Identity {
	if i := slices.IndexFunc(s.people, func(id config.Identity) bool { return id.Alias == s.alias }); s.alias != "" && i >= 0 {
		return &s.people[i]
	}
	return nil
}

// pick makes the account one of alias's ("" a new person), with their color and picture.
func (s *sameAs) pick(alias string) {
	s.alias, s.colored.Value, s.picture = alias, false, ""
	singleLine(&s.color, defaultColor)
	if p := s.person(); p != nil {
		s.picture = p.Picture
		if p.Color != "" {
			s.colored.Value = true
			singleLine(&s.color, p.Color)
		}
	}
}

// choices are the pictures offered, the one just kept among them.
func (s *sameAs) choices() []pictureChoice {
	out := pictureChoices(s.person(), s.account)
	if savedPicture(s.picture) && !slices.ContainsFunc(out, func(c pictureChoice) bool { return c.value == s.picture }) {
		out = append(out, pictureChoice{s.picture, "the picture you just saved"})
	}
	return out
}

// keepPicture asks for an image and has kithd keep it as their picture.
func (u *ui) keepPicture(ctx context.Context, s *sameAs) {
	s.busy, s.note = true, ""
	go func() {
		picture := ""
		path, err := filedialog.File(ctx, "Their picture")
		if err == nil {
			picture, err = u.backend.SavePicture(ctx, path)
		}
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		s.busy = false
		switch {
		case errors.Is(err, filedialog.ErrCanceled):
		case err != nil:
			s.note = "That picture was not kept: " + err.Error()
		default:
			s.picture = picture
		}
	}()
}

// saveSame makes the account one of the person picked, or of a new one named.
func (u *ui) saveSame(ctx context.Context, s *sameAs) {
	if s.busy || !s.read {
		return
	}
	as := s.alias
	if as == "" {
		as = strings.TrimSpace(s.named.Text())
	}
	if as == "" {
		s.note = "Give them a name."
		return
	}
	color := ""
	if s.colored.Value {
		color = strings.TrimSpace(s.color.Text())
	}
	s.busy, s.note = true, ""
	picture := s.picture
	go func() {
		err := u.backend.SetIdentity(ctx, s.account, as, color, picture)
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		s.busy = false
		if err != nil {
			s.note = "Not saved: " + err.Error()
			return
		}
		if u.sameAs == s {
			u.sameAs = nil
		}
		u.note, u.noteAt = s.name+" is "+as, time.Now()
	}()
}

// sameKey is a [keys] action while the card is up and none of its fields has the focus.
func (u *ui) sameKey(path string) bool {
	switch path {
	case "nav.back", "picker.close", "timeline.name":
		u.sameAs = nil
		return true
	}
	return false
}

// sameClicks acts on the card's keys and clicks before it is drawn; false once it closed.
func (u *ui) sameClicks(ctx context.Context, gtx C, s *sameAs) bool {
	escName, _ := fieldKeys(gtx, &s.named, false)
	escColor, _ := fieldKeys(gtx, &s.color, false)
	submit, _ := submitted(gtx, &s.named)
	if submitColor, _ := submitted(gtx, &s.color); submitColor {
		submit = true
	}
	if escName || escColor || s.close.Clicked(gtx) || s.cancel.Clicked(gtx) {
		u.sameAs = nil
		return false
	}
	for i := range s.whoBtns {
		if s.whoBtns[i].Clicked(gtx) && !s.busy {
			alias := ""
			if i > 0 {
				alias = s.people[i-1].Alias
			}
			s.pick(alias)
		}
	}
	choices := s.choices()
	for i := range s.picBtns {
		if s.picBtns[i].Clicked(gtx) && i < len(choices) && !s.busy {
			s.picture = choices[i].value
		}
	}
	if s.own.Clicked(gtx) && !s.busy {
		u.keepPicture(ctx, s)
	}
	if submit || s.save.Clicked(gtx) {
		u.saveSame(ctx, s)
	}
	return true
}

// layoutSame draws the card over the window.
func (u *ui) layoutSame(ctx context.Context, gtx C) {
	s := u.sameAs
	if !u.sameClicks(ctx, gtx, s) {
		return
	}
	if !s.focused && s.read {
		s.focused, u.focus = true, &s.named
	}
	choices := s.choices()
	if len(s.picBtns) < len(choices) {
		s.picBtns = make([]widget.Clickable, len(choices))
	}
	u.layoutCard(gtx, &s.close, &s.card, func(gtx C) D {
		rows := []layout.FlexChild{layout.Rigid(material.H6(u.th, s.name+" is the same person as").Layout)}
		if !s.read {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, append(rows, u.muted("Reading your people"))...)
		}
		rows = append(rows,
			layout.Rigid(func(gtx C) D { return u.layoutSameWho(gtx, s) }),
			layout.Rigid(func(gtx C) D { return u.layoutSameColor(gtx, s) }),
			layout.Rigid(material.Subtitle1(u.th, "Their picture").Layout))
		for i, c := range choices {
			mark := "○ "
			if c.value == s.picture {
				mark = "● "
			}
			rows = append(rows, layout.Rigid(func(gtx C) D { return u.cardRow(gtx, &s.picBtns[i], false, material.Body1(u.th, mark+c.label).Layout) }))
		}
		rows = append(rows, layout.Rigid(func(gtx C) D { return u.button(gtx, &s.own, "A picture of your own", !s.busy, false) }))
		rows = append(rows, u.notes(s.note)...)
		gap := layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout)
		rows = append(rows, layout.Rigid(func(gtx C) D {
			return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
				return layout.Flex{}.Layout(gtx,
					layout.Rigid(func(gtx C) D { return u.button(gtx, &s.save, "Save", !s.busy, true) }), gap,
					layout.Rigid(func(gtx C) D { return u.button(gtx, &s.cancel, "Cancel", true, false) }),
				)
			})
		}))
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
	})
}

// layoutSameWho is whom the account is to be one of: a new person, named in the field,
// or one of your people.
func (u *ui) layoutSameWho(gtx C, s *sameAs) D {
	rows := []layout.FlexChild{}
	for i := range s.whoBtns {
		label := "a new person"
		if i > 0 {
			p := s.people[i-1]
			accounts := "accounts"
			if len(p.IDs) == 1 {
				accounts = "account"
			}
			label = fmt.Sprintf("%s (%d %s)", p.Alias, len(p.IDs), accounts)
		}
		at := (i == 0 && s.alias == "") || (i > 0 && s.people[i-1].Alias == s.alias)
		rows = append(rows, layout.Rigid(func(gtx C) D { return u.cardRow(gtx, &s.whoBtns[i], at, material.Body1(u.th, label).Layout) }))
		if i == 0 && s.alias == "" {
			rows = append(rows, layout.Rigid(func(gtx C) D {
				return layout.Inset{Left: unit.Dp(18), Bottom: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
					return u.field(gtx, u.editor(&s.named, "Named").Layout)
				})
			}))
		}
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
}

// layoutSameColor is their own color: none, or one typed ("#rrggbb" or a color's name),
// shown beside the field when it reads as #rrggbb.
func (u *ui) layoutSameColor(gtx C, s *sameAs) D {
	box := material.CheckBox(u.th, &s.colored, "Their own color")
	if !s.colored.Value {
		return box.Layout(gtx)
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(box.Layout),
		layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
		layout.Flexed(1, func(gtx C) D { return u.field(gtx, u.editor(&s.color, defaultColor).Layout) }),
		layout.Rigid(func(gtx C) D {
			size := image.Pt(gtx.Dp(22), gtx.Dp(22))
			if c, ok := hexColor(s.color.Text()); ok {
				paint.FillShape(gtx.Ops, c, clip.UniformRRect(image.Rectangle{Max: size}, gtx.Dp(4)).Op(gtx.Ops))
			}
			return layout.Inset{Left: unit.Dp(8)}.Layout(gtx, func(gtx C) D { return D{Size: size} })
		}),
	)
}
