//go:build gio

package main

import (
	"image"
	"image/color"
	"io"
	"log"
	"net/url"
	"slices"
	"strings"
	"time"

	"gioui.org/font"

	"gioui.org/io/clipboard"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/widget"

	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/richtext"
	"github.com/EugeneShtoka/kith/internal/seltext"
)

// msgState is one message's widgets: its text (selectable, links clickable), and the
// tag its right-click is copied by.
type msgState struct {
	text    seltext.State
	media   widget.Clickable
	image   widget.Clickable
	reply   widget.Clickable
	poll    pollState
	history widget.Clickable // its "(edited)"
	touch   press

	// textAt and textSize are where its text was drawn last in the message, and how big;
	// rowsY, bodyY and bodyAt count where each part goes while it is laid out.
	textAt, textSize, bodyAt image.Point
	rowsY, bodyY             int
	// videoAt and videoSize are the box a video playing in it was drawn in last.
	videoAt, videoSize image.Point
}

// drawn is what m's text draws as: its formatting's text and spans, else the body, with
// each bare http(s) URL the sender made no link of made one.
func drawn(m domain.Message, body string) (string, []richtext.Span) {
	var spans []richtext.Span
	if !m.Format.IsZero() && !m.Redacted {
		body, spans = m.Format.Text(), slices.Clone(m.Format.Spans())
	}
	for _, l := range domain.LinkSpans(body) {
		if !slices.ContainsFunc(spans, func(s richtext.Span) bool { return s.Link && l.Start < s.End && s.Start < l.End }) {
			spans = append(spans, richtext.Span{Start: l.Start, End: l.End, Link: true, Href: l.URL})
		}
	}
	return body, spans
}

// styles cuts text at every span edge and styles each piece by the spans over it, in
// fg unless a span colors it.
func (u *ui) styles(text string, spans []richtext.Span, fg color.NRGBA) []seltext.SpanStyle {
	cuts := []int{0, len(text)}
	for _, s := range spans {
		cuts = append(cuts, min(max(s.Start, 0), len(text)), min(max(s.End, 0), len(text)))
	}
	slices.Sort(cuts)
	cuts = slices.Compact(cuts)
	var out []seltext.SpanStyle
	for i := 0; i+1 < len(cuts); i++ {
		a, b := cuts[i], cuts[i+1]
		st := seltext.SpanStyle{Font: font.Font{Typeface: u.th.Face}, Size: u.th.TextSize, Color: fg, Content: text[a:b]}
		for _, s := range spans {
			if s.Start <= a && s.End >= b {
				u.styleBy(&st, s)
			}
		}
		out = append(out, st)
	}
	return out
}

// styleBy adds span s's style to st, a piece of text s is over.
func (u *ui) styleBy(st *seltext.SpanStyle, s richtext.Span) {
	switch {
	case s.Code:
		st.Font.Typeface, st.Size, st.Background = "monospace", u.th.TextSize*0.9, u.pal.raised
	case s.Heading:
		st.Font.Weight, st.Size = font.Bold, u.th.TextSize*1.15
	}
	if s.Bold {
		st.Font.Weight = font.Bold
	}
	if s.Italic {
		st.Font.Style = font.Italic
	}
	st.Underline = st.Underline || s.Underline
	st.Strikethrough = st.Strikethrough || s.Strike
	if s.Quote || s.Spoiler {
		st.Color = u.pal.muted
	}
	if s.Link && s.Href != "" {
		st.Color, st.Link, st.Underline = u.pal.link, s.Href, true
	}
}

// layoutText draws a message's text, selectable, its links opening in the browser.
func (u *ui) layoutText(gtx C, st *msgState, m domain.Message, body string) D {
	txt, spans := drawn(m, body)
	fg := u.pal.text
	if m.Redacted {
		fg = u.pal.muted
	}
	ts := seltext.Text(&st.text, u.th.Shaper, u.styles(txt, spans, fg)...)
	ts.Selection = u.pal.selection
	dims := ts.Layout(gtx)
	// After Layout, which takes the clicks: no other frame need follow a release.
	for {
		link, ok := st.text.Clicked()
		if !ok {
			return dims
		}
		go u.openLink(link)
	}
}

// openLink opens a web or mail link in the person's browser, saying so when it cannot.
// Links come from other people, so only those schemes are opened, never a file or a
// handler's.
func (u *ui) openLink(href string) {
	if !webOrMail(href) {
		log.Printf("not opening %q: only web and mail links open", href)
		return
	}
	if err := openURI(href); err != nil {
		log.Printf("opening %s: %v", href, err)
		u.say("Could not open the link: " + err.Error())
	}
}

func webOrMail(href string) bool {
	parsed, err := url.Parse(href)
	return err == nil && slices.Contains([]string{"http", "https", "mailto"}, strings.ToLower(parsed.Scheme))
}

// copyable lays w out under an area that copies txt on a right-click and calls pressed
// on a left one, and held once a finger has rested holdTime (a finger's press is often a
// scroll's start, so it selects nothing): an ancestor of w's own areas, so a selectable
// label or a link beneath still gets its clicks.
func (u *ui) copyable(gtx C, tag *press, txt string, w layout.Widget, pressed, held func()) D {
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: tag, Kinds: pointer.Press | pointer.Release | pointer.Cancel})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		switch {
		case !ok:
		case e.Kind != pointer.Press:
			tag.at = time.Time{} // lifted, or taken by a scroll
		case e.Buttons.Contain(pointer.ButtonSecondary) && txt != "":
			gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(txt))})
			u.note = "Copied the message"
		case e.Source == pointer.Touch:
			tag.at = gtx.Now
		case e.Buttons.Contain(pointer.ButtonPrimary):
			pressed()
		}
	}
	if rested(gtx, tag) {
		held()
	}

	m := op.Record(gtx.Ops)
	dims := w(gtx)
	call := m.Stop()
	defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, tag)
	call.Add(gtx.Ops)
	return dims
}
