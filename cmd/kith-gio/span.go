//go:build gio

package main

import (
	"image"
	"slices"
	"strings"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"gioui.org/layout"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// A selection that runs across messages, as the desktop's page selects: a press on a
// message's text starts it there (seltext), and a drag out of that text into another's
// carries it on, each message between selected whole. Gio gives a drag only to what was
// under the press, so the timeline takes it over the whole list: it lies under every
// message, sees the drag where the pointer is, and finds the text there by where each
// was drawn last frame. Ctrl+C in the message it started in copies all of it, the parts
// a line apart; a press anywhere in the timeline ends it.
// shortcut: the main timeline only, and a drag past its edge does not scroll it; the
// thread beside it selects within one message.

// spanRun is the selection running across messages: where the press began, and the
// messages selected so far.
type spanRun struct {
	from    domain.EventID // the message whose text the press began in; "" for none
	at      int            // the byte it began at
	spanned []domain.EventID
}

// stacked is w as a Rigid child of a vertical Flex whose children all count into y:
// Flex lays them out in order, each below the one before, so y is where the next one
// starts.
func stacked(y *int, w layout.Widget) layout.FlexChild {
	return layout.Rigid(func(gtx C) D {
		d := w(gtx)
		*y += d.Size.Y
		return d
	})
}

// textBoxes keeps where each message's text was drawn, in the list's coordinates, from
// the rows the list drew: the first at its offset, each below the one before.
func (t *timeline) textBoxes(heights map[int]int) {
	clear(t.boxes)
	if t.boxes == nil {
		t.boxes = map[domain.EventID]image.Rectangle{}
	}
	pos := t.list.Position
	y := -pos.Offset
	for k := pos.First; k < pos.First+pos.Count && k < len(t.shown); k++ {
		id := t.msgs[t.shown[k]].ID
		if st := t.state[id]; st != nil && st.textSize != (image.Point{}) {
			at := st.textAt.Add(image.Pt(0, y))
			t.boxes[id] = image.Rectangle{Min: at, Max: at.Add(st.textSize)}
		}
		y += heights[k]
	}
}

// textAt is the message whose text is under p, else the nearest above or below it; ""
// when none was drawn.
func (t *timeline) textAt(p image.Point) domain.EventID {
	best, bestDist := domain.EventID(""), -1
	for id, box := range t.boxes {
		d := 0
		switch {
		case p.Y < box.Min.Y:
			d = box.Min.Y - p.Y
		case p.Y >= box.Max.Y:
			d = p.Y - box.Max.Y + 1
		}
		if bestDist < 0 || d < bestDist {
			best, bestDist = id, d
		}
	}
	return best
}

// spanEvents takes the timeline's presses and drags: a press ends the span and notes the
// text it began in, a drag into another message's text spans from there to the pointer.
func (u *ui) spanEvents(gtx C, t *timeline) {
	if s := &t.span; s.from != "" && len(s.spanned) > 0 && !t.stateOf(s.from).text.Spanning() {
		t.endSpan() // the message it began in lost the focus, which ends a selection
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &t.span, Kinds: pointer.Press | pointer.Drag})
		if !ok {
			return
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		p := image.Pt(int(e.Position.X), int(e.Position.Y))
		switch e.Kind {
		case pointer.Press:
			t.spanPress(p, e.Buttons.Contain(pointer.ButtonPrimary))
		case pointer.Drag:
			t.spanDrag(p)
		default:
		}
	}
}

// spanPress ends the span and, for a primary press on a message's text, notes where a
// new one would begin.
func (t *timeline) spanPress(p image.Point, primary bool) {
	t.endSpan()
	t.span.from = ""
	for id, box := range t.boxes {
		if primary && p.In(box) {
			t.span.from, t.span.at = id, t.stateOf(id).text.OffsetAt(at(p.Sub(box.Min)))
		}
	}
}

// spanDrag spans from where the press began to the text under p; back in the text it
// began in, that text selects itself.
func (t *timeline) spanDrag(p image.Point) {
	if t.span.from == "" {
		return
	}
	if to := t.textAt(p); to == t.span.from || to == "" {
		t.endSpan()
	} else {
		t.spanTo(to, t.stateOf(to).text.OffsetAt(at(p.Sub(t.boxes[to].Min))))
	}
}

func at(p image.Point) f32.Point { return f32.Pt(float32(p.X), float32(p.Y)) }

// spanTo selects from where the press began to byte head of message to: the rest of the
// first message's text, every message between whole, the last up to head.
func (t *timeline) spanTo(to domain.EventID, head int) {
	from := t.span.from
	i := slices.IndexFunc(t.shown, func(k int) bool { return t.msgs[k].ID == from })
	j := slices.IndexFunc(t.shown, func(k int) bool { return t.msgs[k].ID == to })
	if i < 0 || j < 0 {
		return
	}
	lo, hi := min(i, j), max(i, j)
	type part struct {
		id       domain.EventID
		txt      string
		from, to int
	}
	var parts []part
	for k := lo; k <= hi; k++ {
		m := t.msgs[t.shown[k]]
		txt, _ := drawn(m, text(m))
		p := part{id: m.ID, txt: txt, to: len(txt)}
		switch {
		case m.ID == from && i < j:
			p.from = t.span.at
		case m.ID == from:
			p.to = t.span.at
		case m.ID == to && i < j:
			p.to = head
		case m.ID == to:
			p.from = head
		}
		parts = append(parts, p)
	}
	var copied []string
	for _, p := range parts {
		if p.from < p.to {
			copied = append(copied, p.txt[p.from:p.to])
		}
	}
	t.endSpan()
	for _, p := range parts {
		c := ""
		if p.id == from {
			c = strings.Join(copied, "\n")
		}
		t.stateOf(p.id).text.SetSpan(p.from, p.to, c)
		t.span.spanned = append(t.span.spanned, p.id)
	}
}

// endSpan takes every message out of the span; the press stays where it began.
func (t *timeline) endSpan() {
	for _, id := range t.span.spanned {
		if st := t.state[id]; st != nil {
			st.text.EndSpan()
		}
	}
	t.span.spanned = nil
}
