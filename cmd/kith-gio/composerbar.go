//go:build gio

package main

import (
	"context"
	"image"
	"image/color"
	"regexp"
	"strings"
	"time"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/exp/shiny/materialdesign/icons"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// The main composer's buttons beyond Attach and Poll, as the desktop's ComposerPane: the
// formatting bar while [composer] markdown is on (markup.ts), Emoji (the reaction
// picker, putting its emoji at the caret) and Later, a form sending the words at a clock
// time or after a delay, read as /at and /in are (Later.tsx).

// markup is a formatting bar button: what it puts in, its name and its icon.
type markup struct {
	name, label string
	icon        *widget.Icon
}

var markups = []markup{
	{"bold", "Bold", mustIcon(icons.EditorFormatBold)},
	{"italic", "Italic", mustIcon(icons.EditorFormatItalic)},
	{"code", "Code", mustIcon(icons.ActionCode)},
	{"link", "Link", mustIcon(icons.ContentLink)},
}

// The icons of the main composer's other buttons.
var (
	attachIcon = mustIcon(icons.EditorAttachFile)
	pollIcon   = mustIcon(icons.SocialPoll)
	emojiIcon  = mustIcon(icons.EditorInsertEmoticon)
	sendIcon   = mustIcon(icons.ContentSend)
)

// around is what bold, italic and code wrap a selection in.
var around = map[string]string{"bold": "**", "italic": "*", "code": "`"}

// address is a selection that is a link's address already.
var address = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*:\S+$`)

// marked is text with runes [start, end) formatted as name, and where the caret goes:
// after the formatted words, or between the marks when nothing was selected, to type
// there. A link puts the caret where its address goes, or, when the selection is an
// address, where its words go (markup.ts marked).
func marked(text []rune, start, end int, name string) (string, int) {
	before, words, after := string(text[:start]), string(text[start:end]), string(text[end:])
	n := end - start
	if name == "link" {
		if address.MatchString(words) {
			return before + "[](" + words + ")" + after, start + 1
		}
		if n == 0 {
			return before + "[]()" + after, start + 1
		}
		return before + "[" + words + "](" + ")" + after, start + n + 3
	}
	mark := around[name]
	caret := start + len(mark) + n
	if n > 0 {
		caret += len(mark)
	}
	return before + mark + words + mark + after, caret
}

// composerClicks takes the clicks on the main composer's buttons.
func (u *ui) composerClicks(ctx context.Context, gtx C, ed *widget.Editor, attach *widget.Clickable, root domain.EventID) {
	if u.held(gtx, &u.sendBtn) && u.aim.editing == "" && u.voice == nil { // an edit is not sent later, nor spoken
		u.sendMenu = true
	}
	if u.tapped(gtx, &u.sendBtn) {
		if u.voice != nil {
			u.endVoice(ctx, gtx.Now, true)
		} else {
			u.submit(ctx, ed, root)
		}
	}
	if u.voiceBtn.Clicked(gtx) {
		u.sendMenu = false
		u.startVoice(ctx, gtx)
	}
	if u.voiceDrop.Clicked(gtx) {
		u.endVoice(ctx, gtx.Now, false)
	}
	if u.sendShut.Clicked(gtx) {
		u.sendMenu = false
	}
	if u.pollBtn.Clicked(gtx) {
		u.togglePoll()
	}
	if u.emojiBtn.Clicked(gtx) {
		u.picking = &picker{}
	}
	if u.laterBtn.Clicked(gtx) {
		u.sendMenu = false
		u.toggleLater()
	}
	if attach.Clicked(gtx) {
		go u.attach(ctx, u.current)
	}
}

// layoutComposerActions is the row of icons under the main composer: the formatting bar
// (formatting ed's selection on a click), Attach, Poll, Emoji and Send, whose menu
// (Send held) offers Send later and Voice note; while recording, the recording's row
// (voice.go).
func (u *ui) layoutComposerActions(gtx C, ed *widget.Editor, attach *widget.Clickable) D {
	if u.voice != nil {
		return u.layoutRecording(gtx)
	}
	gap := layout.Rigid(layout.Spacer{Width: unit.Dp(2)}.Layout)
	icon := func(btn *widget.Clickable, ic *widget.Icon, name string, on bool) layout.FlexChild {
		return layout.Rigid(func(gtx C) D { return u.footIcon(gtx, btn, ic, name, on) })
	}
	children := u.formatButtons(gtx, ed, gap)
	children = append(children,
		icon(attach, attachIcon, "Attach", false), gap,
		icon(&u.pollBtn, pollIcon, "Poll", u.asking != nil), gap,
		icon(&u.emojiBtn, emojiIcon, "Emoji", u.picking != nil && u.picking.target == ""),
		layout.Flexed(1, func(gtx C) D { // what is left after Send, so a narrow phone cuts this short
			marker := u.marker(u.spells[&u.composer])
			if marker == "" || u.narrow && marker == "not ready" { // a phone has no room to say no model runs
				return D{Size: gtx.Constraints.Min}
			}
			return layout.E.Layout(gtx, func(gtx C) D {
				l := material.Caption(u.th, "⌂ "+marker) // the completion model on this machine
				l.Color, l.MaxLines = u.pal.muted, 1
				return layout.Inset{Left: unit.Dp(6), Right: unit.Dp(8)}.Layout(gtx, l.Layout)
			})
		}),
		layout.Rigid(u.layoutSend))
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
}

// layoutSend is Send, in the focus colors, and over it its menu while held open.
func (u *ui) layoutSend(gtx C) D {
	b := material.IconButton(u.th, &u.sendBtn, sendIcon, "Send")
	b.Background, b.Color, b.Size, b.Inset = u.pal.focus, u.pal.focusText, unit.Dp(18), layout.UniformInset(unit.Dp(6))
	dims := b.Layout(gtx)
	if u.sendMenu {
		u.layoutSendMenu(gtx, dims.Size)
	}
	return dims
}

// layoutSendMenu draws Send's menu over everything, its right edge on Send's (size) and
// its bottom just above it, and under it a catch of a tap anywhere else, which closes it.
func (u *ui) layoutSendMenu(gtx C, send image.Point) {
	m := op.Record(gtx.Ops)
	far := 1 << 20
	catch := op.Offset(image.Pt(-far/2, -far/2)).Push(gtx.Ops)
	whole := gtx
	whole.Constraints = layout.Exact(image.Pt(far, far))
	u.sendShut.Layout(whole, func(gtx C) D { return D{Size: gtx.Constraints.Min} })
	catch.Pop()
	rec := op.Record(gtx.Ops)
	menu := u.field(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = 0
		return layout.Flex{Axis: layout.Vertical, Alignment: layout.End}.Layout(gtx,
			layout.Rigid(func(gtx C) D { return u.button(gtx, &u.laterBtn, "Send later", true, u.later != nil) }),
			layout.Rigid(layout.Spacer{Height: unit.Dp(4)}.Layout),
			layout.Rigid(func(gtx C) D { return u.button(gtx, &u.voiceBtn, "Voice note", true, false) }))
	})
	rows := rec.Stop()
	at := op.Offset(image.Pt(send.X-menu.Size.X, -menu.Size.Y-gtx.Dp(6))).Push(gtx.Ops)
	rows.Add(gtx.Ops)
	at.Pop()
	op.Defer(gtx.Ops, m.Stop())
}

// footIcon is an icon of the composer's foot, drawn on its band (an on one on the
// selection color), the size of the toolbar's.
func (u *ui) footIcon(gtx C, btn *widget.Clickable, ic *widget.Icon, name string, on bool) D {
	b := material.IconButton(u.th, btn, ic, name)
	b.Background, b.Color, b.Size, b.Inset = color.NRGBA{}, u.pal.text, unit.Dp(18), layout.UniformInset(unit.Dp(5))
	if on {
		b.Background = u.pal.selection
	}
	return b.Layout(gtx)
}

// formatBar is the formatting bar's buttons, by markup.
type formatBar map[string]*widget.Clickable

// formatButtons are the formatting bar's icons while [composer] markdown is on, each
// followed by gap, and formats ed's selection on a click.
func (u *ui) formatButtons(gtx C, ed *widget.Editor, gap layout.FlexChild) []layout.FlexChild {
	if !u.markdown {
		return nil
	}
	if u.formats == nil {
		u.formats = formatBar{}
	}
	children := make([]layout.FlexChild, 0, 2*len(markups)+9)
	for _, m := range markups {
		btn := u.formats[m.name]
		if btn == nil {
			btn = new(widget.Clickable)
			u.formats[m.name] = btn
		}
		if btn.Clicked(gtx) {
			start, end := ed.Selection()
			start, end = min(start, end), max(start, end)
			text, caret := marked([]rune(ed.Text()), start, end, m.name)
			ed.SetText(text)
			ed.SetCaret(caret, caret)
			u.focus = ed
		}
		children = append(children,
			layout.Rigid(func(gtx C) D { return u.footIcon(gtx, btn, m.icon, m.label, false) }), gap)
	}
	return children
}

// laterForm is the Later form while it is open: at a clock time, or in (after) a delay.
type laterForm struct {
	in                            bool
	when                          widget.Editor
	kind, schedule, queue, cancel widget.Clickable
}

// toggleLater opens the form, or closes it.
func (u *ui) toggleLater() {
	if u.later != nil {
		u.later, u.focus = nil, &u.composer
		return
	}
	u.later = &laterForm{}
	u.later.when.SingleLine, u.later.when.Submit = true, true
	u.focus = &u.later.when
}

// laterRead is what the form's words say, read as /at or /in reads them: when the
// composer's words would go, or what is wrong (both empty while nothing is typed).
func laterRead(in bool, when string, now time.Time) (at time.Time, wrong string) {
	if strings.TrimSpace(when) == "" {
		return time.Time{}, ""
	}
	kind := "at"
	if in {
		kind = "in"
	}
	at, _, err := scheduleTime(kind, strings.TrimSpace(when)+" -", now)
	if err != nil {
		return time.Time{}, err.Error()
	}
	return at, ""
}

// layoutLaterForm draws the form over the composer, and takes its keys and clicks:
// Schedule (or Enter) queues the composer's words, Esc or × closes it.
func (u *ui) layoutLaterForm(ctx context.Context, gtx C) D {
	f := u.later
	if f == nil {
		return D{}
	}
	at, wrong := laterRead(f.in, f.when.Text(), time.Now())
	body := strings.TrimSpace(u.composer.Text())
	ok := !at.IsZero() && body != ""
	schedule, closed := laterKeys(gtx, f)
	switch {
	case closed || f.cancel.Clicked(gtx):
		u.toggleLater()
		return D{}
	case f.queue.Clicked(gtx):
		u.toggleLater()
		u.showQueue(ctx, u.current)
		return D{}
	case f.kind.Clicked(gtx):
		f.in = !f.in
		u.focus = &f.when
	case schedule && ok:
		kind := "/at"
		if f.in {
			kind = "/in"
		}
		if note := u.doCommand(ctx, &u.composer, "", kind, strings.TrimSpace(f.when.Text())+" "+body); note != "" {
			u.note, u.noteAt = note, time.Now()
			break
		}
		u.composer.SetText("")
		delete(u.mentions, &u.composer)
		u.aim.replyTo = ""
		u.toggleLater()
		return D{}
	}
	return u.layoutLaterRow(gtx, f, ok, at, wrong, body)
}

// laterKeys takes the form's keys: Enter schedules, Esc closes it.
func laterKeys(gtx C, f *laterForm) (schedule, closed bool) {
	schedule = f.schedule.Clicked(gtx)
	for {
		ev, more := f.when.Update(gtx)
		if !more {
			break
		}
		if _, sub := ev.(widget.SubmitEvent); sub {
			schedule = true
		}
	}
	for {
		ev, more := gtx.Event(key.Filter{Focus: &f.when, Name: key.NameEscape})
		if !more {
			break
		}
		if e, isKey := ev.(key.Event); isKey && e.State == key.Press {
			closed = true
		}
	}
	return schedule, closed
}

// layoutLaterRow draws the form: its kind, its field, its buttons, and when the words
// would go or what is wrong.
func (u *ui) layoutLaterRow(gtx C, f *laterForm, ok bool, at time.Time, wrong, body string) D {
	kindLabel, hint := "At", "09:00 or 9pm"
	if f.in {
		kindLabel, hint = "In", "30m, 2h or 1h30m"
	}
	said := wrong
	switch {
	case !at.IsZero() && body == "":
		said = "Write the message first"
	case !at.IsZero():
		said = at.Format("Mon 3:04 PM")
	}
	return layout.Inset{Left: unit.Dp(12), Right: unit.Dp(12), Top: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx C) D { return u.button(gtx, &f.kind, kindLabel, true, false) }),
					layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
					layout.Flexed(1, func(gtx C) D {
						return u.field(gtx, func(gtx C) D { return u.editor(&f.when, hint).Layout(gtx) })
					}),
					layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
					layout.Rigid(func(gtx C) D { return u.button(gtx, &f.schedule, "Schedule", ok, false) }),
					layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
					layout.Rigid(func(gtx C) D { return u.button(gtx, &f.queue, "Queued here", true, false) }),
					layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
					layout.Rigid(func(gtx C) D { return u.button(gtx, &f.cancel, "×", true, false) }),
				)
			}),
			layout.Rigid(func(gtx C) D {
				if said == "" {
					return D{}
				}
				l := material.Caption(u.th, said)
				l.Color = u.pal.muted
				return layout.Inset{Top: unit.Dp(2)}.Layout(gtx, l.Layout)
			}),
		)
	})
}
