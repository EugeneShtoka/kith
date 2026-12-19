// SPDX-License-Identifier: Unlicense OR MIT

// Package seltext draws text in many styles that can be selected and copied, with
// clickable links, background, underline and strikethrough, and color emoji.
//
// It is gioui.org/x/styledtext's layout (v0.10.3) keeping what that drops: where each
// grapheme cluster landed, so a pointer maps to a byte of the text. styledtext and
// gioui.org/x/richtext over it cannot select, and paint only glyph outlines, so bitmap
// (color) emoji vanish there.
package seltext

import (
	"bytes"
	"image"
	"image/color"

	"unicode/utf8"

	"gioui.org/font"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"golang.org/x/image/math/fixed"
	"golang.org/x/text/unicode/bidi"
)

// SpanStyle is one run of text and how it is drawn.
type SpanStyle struct {
	Font    font.Font
	Size    unit.Sp
	Color   color.NRGBA
	Content string
	// Background fills behind the run when not transparent.
	Background               color.NRGBA
	Underline, Strikethrough bool
	// Link, when set, makes the run clickable: State.Clicked reports it.
	Link string

	idx   int
	start int // byte offset of Content in the whole text
}

// cluster is one grapheme cluster as drawn: its bytes in the whole text and its box.
type cluster struct {
	start, end int
	box        image.Rectangle
}

// shape is one span's piece on one line, as styledtext's spanShape plus its clusters.
type shape struct {
	offset   image.Point
	call     op.CallOp
	size     image.Point
	ascent   int
	clusters []cluster // boxes relative to the shape
}

// TextStyle is rich text to draw with state.
type TextStyle struct {
	State     *State
	Styles    []SpanStyle
	Alignment text.Alignment
	// Selection colors the selected text's background.
	Selection color.NRGBA
	*text.Shaper
}

// Text constructs a TextStyle.
func Text(state *State, shaper *text.Shaper, styles ...SpanStyle) TextStyle {
	return TextStyle{State: state, Styles: styles, Shaper: shaper}
}

type spanResult struct {
	call             op.CallOp
	width, height    int
	ascent           int
	runes            int
	multiLine        bool
	endedWithNewline bool
	clusters         []cluster
}

func (t TextStyle) iterateSpan(gtx layout.Context, maxWidth int, span SpanStyle, rtl, truncate bool) (op.CallOp, textIterator) {
	var glyphs [32]text.Glyph
	maxLines := 0
	if truncate {
		maxLines = 1
	}
	locale := gtx.Locale
	locale.Direction = system.LTR
	if rtl {
		locale.Direction = system.RTL
	}
	macro := op.Record(gtx.Ops)
	paint.ColorOp{Color: span.Color}.Add(gtx.Ops)
	t.LayoutString(text.Parameters{
		Font:       span.Font,
		PxPerEm:    fixed.I(gtx.Sp(span.Size)),
		MaxLines:   maxLines,
		MaxWidth:   maxWidth,
		Truncator:  "\u200b",
		Locale:     locale,
		WrapPolicy: text.WrapWords,
	}, span.Content)
	ti := textIterator{viewport: image.Rectangle{Max: gtx.Constraints.Max}, maxLines: 1, content: span.Content}
	line := glyphs[:0]
	for g, ok := t.NextGlyph(); ok; g, ok = t.NextGlyph() {
		line, ok = ti.paintGlyph(gtx, t.Shaper, g, line)
		if !ok {
			break
		}
	}
	// The piece starts at its leftmost glyph: the first glyph in logical order is the
	// rightmost of a right-to-left run, and an RTL paragraph is aligned right.
	drawn := macro.Stop()
	macro = op.Record(gtx.Ops)
	shift := op.Offset(image.Pt(-ti.bounds.Min.X, 0)).Push(gtx.Ops)
	drawn.Add(gtx.Ops)
	shift.Pop()
	for k := range ti.clusters {
		ti.clusters[k].box = ti.clusters[k].box.Sub(image.Pt(ti.bounds.Min.X, 0))
	}
	return macro.Stop(), ti
}

func (t TextStyle) layoutSpan(gtx layout.Context, maxWidth int, span SpanStyle, rtl bool) spanResult {
	call, ti := t.iterateSpan(gtx, maxWidth, span, rtl, true)
	runesDisplayed := ti.runes
	multiLine := runesDisplayed < utf8.RuneCountInString(span.Content)
	endedWithNewline := ti.hasNewline
	if multiLine {
		var i int
		for i = 0; i < runesDisplayed; {
			_, sz := utf8.DecodeRuneInString(span.Content[i:])
			i += sz
		}
		firstTruncatedRune, _ := utf8.DecodeRuneInString(span.Content[i:])
		if firstTruncatedRune == '\n' {
			endedWithNewline = true
			runesDisplayed++
			// The newline is cut, not drawn: it is a cluster of no width at the line's
			// end, so a selection over it copies the line break.
			end := 0
			if n := len(ti.clusters); n > 0 {
				end = ti.clusters[n-1].box.Max.X
			}
			ti.clusters = append(ti.clusters, cluster{start: i, end: i + 1, box: image.Rect(end, 0, end, 1)})
		} else if runesDisplayed == 0 {
			// Not even one word fits and no newline cut it: wrap without truncating to
			// find the word that does not fit (styledtext's WrapWords case).
			call, ti = t.iterateSpan(gtx, maxWidth, span, rtl, false)
			runesDisplayed = ti.runes
			multiLine = runesDisplayed < utf8.RuneCountInString(span.Content)
			endedWithNewline = ti.hasNewline
		}
	}
	return spanResult{
		call: call, width: ti.bounds.Dx(), height: ti.bounds.Dy(), ascent: ti.baseline,
		runes: runesDisplayed, multiLine: multiLine, endedWithNewline: endedWithNewline,
		clusters: ti.clusters,
	}
}

// Layout draws the text, under the selection and over the backgrounds, and takes the
// pointer and keys over its area (see State).
func (t TextStyle) Layout(gtx layout.Context) layout.Dimensions {
	t.State.update(gtx)
	spans := make([]SpanStyle, len(t.Styles))
	copy(spans, t.Styles)
	whole := 0
	for i := range spans {
		spans[i].idx, spans[i].start = i, whole
		whole += len(spans[i].Content)
	}
	var all []byte
	for _, s := range t.Styles {
		all = append(all, s.Content...)
	}

	l := lines{maxX: gtx.Constraints.Max.X, alignment: t.Alignment}
	textMacro := op.Record(gtx.Ops)
	for i := 0; i < len(spans); i++ {
		span := spans[i]
		maxWidth := l.maxX - l.line.X
		res := t.layoutSpan(gtx, maxWidth, span, l.direction(all, span.start))
		forceToNextLine := l.line.X > 0 && res.width > maxWidth
		if !forceToNextLine {
			l.add(span, res)
		}
		if res.multiLine || res.endedWithNewline || i == len(spans)-1 || forceToNextLine {
			l.finish(gtx, spans)
		}
		switch {
		case res.multiLine && !forceToNextLine:
			l.first = i + 1
			spans = append(spans, SpanStyle{})
			copy(spans[i+2:], spans[i+1:])
			spans[i+1] = restOf(span, res)
		case forceToNextLine:
			l.first = i
			i--
		case res.endedWithNewline:
			l.first = i + 1
		}
	}
	textCall := textMacro.Stop()
	size := gtx.Constraints.Constrain(l.size)
	t.State.remember(string(all), l.clusters, l.placed)

	// Backgrounds and the selection go under the text, decorations over it.
	t.paintUnder(gtx, l.placed, l.clusters)
	textCall.Add(gtx.Ops)
	paintDecorations(gtx, l.placed)
	t.State.area(gtx, size)
	return layout.Dimensions{Size: size, Baseline: firstBaseline(l.placed, size)}
}

// lineHeightScale is a line's height over its tallest piece's.
const lineHeightScale = 1.2

// lines fills the text's lines, a span (or what of one fits) at a time.
type lines struct {
	maxX      int            // the width a line fills
	alignment text.Alignment // where a shorter line sits
	rtl       bool           // the line's paragraph reads right to left
	line      image.Point    // the line being filled: its width so far, its tallest piece
	size      image.Point    // the lines finished so far
	shapes    []shape        // the line's pieces
	first     int            // the span the line's first piece draws
	placed    []placedShape  // every piece drawn
	clusters  []cluster      // every piece's clusters, where drawn
}

// add puts res, span's piece, at the end of the line.
func (l *lines) add(span SpanStyle, res spanResult) {
	for k := range res.clusters {
		res.clusters[k].start += span.start
		res.clusters[k].end += span.start
	}
	l.shapes = append(l.shapes, shape{
		offset: image.Point{X: l.line.X}, size: image.Point{X: res.width, Y: res.height},
		call: res.call, ascent: res.ascent, clusters: res.clusters,
	})
	l.line.X += res.width
	l.line.Y = max(l.line.Y, res.height)
	l.size.X = max(l.size.X, l.line.X)
}

// direction reports whether the line reads right to left, deciding it by its first
// piece, which starts at byte at of the text.
func (l *lines) direction(text []byte, at int) bool {
	if len(l.shapes) == 0 {
		l.rtl = rightToLeft(text[bytes.LastIndexByte(text[:at], '\n')+1:])
	}
	return l.rtl
}

// finish draws the line's pieces under the lines before it, aligned, and starts the
// next line.
func (l *lines) finish(gtx layout.Context, spans []SpanStyle) {
	last := l.shapes[len(l.shapes)-1]
	lineWidth := last.offset.X + last.size.X
	pad := 0
	if lineWidth < l.maxX {
		switch {
		case l.alignment == text.Middle:
			pad = (l.maxX - lineWidth) / 2
		case (l.alignment == text.End) != l.rtl:
			pad = l.maxX - lineWidth
		default: // the start side: no pad
		}
	}
	if l.rtl {
		// A right-to-left line starts at the right edge, so the text's box is the
		// whole width.
		l.size.X = l.maxX
	}
	height := int(float32(l.line.Y) * lineHeightScale)
	for k, sh := range l.shapes {
		if l.rtl {
			// The line's first piece is its rightmost.
			sh.offset.X = lineWidth - sh.offset.X - sh.size.X
		}
		sh.offset.X += pad
		sh.offset.Y = l.size.Y
		st := op.Offset(sh.offset).Push(gtx.Ops)
		sh.call.Add(gtx.Ops)
		st.Pop()
		l.placed = append(l.placed, placedShape{shape: sh, span: spans[k+l.first]})
		// A line's clusters span the whole line's height, so the selection is even.
		for _, c := range sh.clusters {
			c.box = image.Rect(sh.offset.X+c.box.Min.X, l.size.Y, sh.offset.X+c.box.Max.X, l.size.Y+height)
			l.clusters = append(l.clusters, c)
		}
	}
	l.shapes = l.shapes[:0]
	l.size.Y += height
	l.line = image.Point{}
}

// RightToLeft reports whether s reads right to left: its first paragraph does.
func RightToLeft(s string) bool { return rightToLeft(s) }

// rightToLeft reports whether s's first paragraph reads right to left: its first strong
// letter is, as the desktop's unicode-bidi: plaintext decides.
func rightToLeft[T string | []byte](s T) bool {
	for _, r := range string(s) {
		if r == '\n' {
			break
		}
		p, _ := bidi.LookupRune(r)
		switch p.Class() {
		case bidi.R, bidi.AL:
			return true
		case bidi.L:
			return false
		default:
		}
	}
	return false
}

// restOf is what is left of span past res, the part of it laid out.
func restOf(span SpanStyle, res spanResult) SpanStyle {
	byteLen := 0
	for range res.runes {
		_, n := utf8.DecodeRuneInString(span.Content[byteLen:])
		byteLen += n
	}
	span.Content = span.Content[byteLen:]
	span.start += byteLen
	return span
}

// paintUnder fills the pieces' backgrounds, then the selection over them.
func (t TextStyle) paintUnder(gtx layout.Context, placed []placedShape, clusters []cluster) {
	for i := range placed {
		if p := &placed[i]; p.span.Background.A > 0 {
			r := image.Rectangle{Min: p.offset, Max: p.offset.Add(p.size)}
			paint.FillShape(gtx.Ops, p.span.Background, clip.Rect(r).Op())
		}
	}
	if from, to := t.State.Selection(); from < to {
		for _, c := range clusters {
			if c.start >= from && c.end <= to {
				paint.FillShape(gtx.Ops, t.Selection, clip.Rect(c.box).Op())
			}
		}
	}
}

// paintDecorations draws the pieces' underlines and strikethroughs, links underlined.
func paintDecorations(gtx layout.Context, placed []placedShape) {
	for i := range placed {
		p := &placed[i]
		if !p.span.Underline && !p.span.Strikethrough && p.span.Link == "" {
			continue
		}
		thick := max(1, gtx.Sp(p.span.Size)/14)
		base := p.offset.Y + p.ascent
		var ys []int
		if p.span.Underline {
			ys = append(ys, base+thick)
		}
		if p.span.Strikethrough {
			ys = append(ys, base-gtx.Sp(p.span.Size)*3/10)
		}
		for _, y := range ys {
			r := image.Rect(p.offset.X, y, p.offset.X+p.size.X, y+thick)
			paint.FillShape(gtx.Ops, p.span.Color, clip.Rect(r).Op())
		}
	}
}

// placedShape is a shape where it was drawn, and the span it draws.
type placedShape struct {
	shape
	span SpanStyle
}

func firstBaseline(placed []placedShape, size image.Point) int {
	if len(placed) == 0 {
		return 0
	}
	return size.Y - (placed[0].offset.Y + placed[0].ascent)
}
