//go:build gio

package main

import (
	"fmt"
	"image"
	"image/color"
	"math"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

// roleGroup is a heading of a mode's colors on the Theme page, and the roles under it,
// each with a plain name and what it colors.
type roleGroup struct {
	title string
	roles []roleInfo
}

type roleInfo struct{ role, name, about string }

// roleGroups are a mode's colors as the Theme page lists them: every role of
// config.GUIThemeRoles, once.
var roleGroups = []roleGroup{
	{"Window", []roleInfo{
		{"background", "Background", "Behind the messages and the settings."},
		{"surface", "Panels", "The room list and pop-ups: reactions, links, help."},
		{"bar", "Top bar and rail", "The toolbar and the spaces down the side."},
		{"raised", "Buttons and fields", "Buttons, text fields and the composer."},
		{"border", "Lines", "Borders and dividers."},
	}},
	{"Text", []roleInfo{
		{"text", "Text", "Messages, names and labels."},
		{"muted", "Quiet text", "Times, hints and details like this one."},
		{"link", "Links", "Web links in messages."},
		{"accent", "Accent", "Search matches, keys in help, poll bars, the banner's edge."},
	}},
	{"Lists", []roleInfo{
		{"selection", "Selected row", "The open room, and selected text."},
		{"focus", "Row with the keys", "The row you are on in the list the keyboard is in."},
		{"focus_text", "Text on the row with the keys", ""},
	}},
	{"Unread badges", []roleInfo{
		{"unread", "Unread badge", "The pill on a room with unread messages."},
		{"mention", "Mention badge", "The pill when a message names you."},
		{"unread_text", "Number on an unread badge", ""},
		{"mention_text", "Number on a mention badge", ""},
		{"badge", "Every badge (optional)", "Set, both badges are drawn in it instead of the two above."},
	}},
}

// swatches are the picker's ready colors: cobalt's, then a hue wheel, then grays.
var swatches = []string{
	"#193549", "#122738", "#0d3a58", "#1f4662", "#0050a4", "#00aaff", "#80fcff", "#8ff586",
	"#ffc600", "#ff9d00", "#ff628c", "#967efb", "#0b3d0b", "#668799",
	"#e53935", "#fb8c00", "#fdd835", "#43a047", "#00897b", "#1e88e5", "#5e35b1", "#d81b60",
	"#ffffff", "#e0e0e0", "#9e9e9e", "#616161", "#303030", "#000000",
}

// colorPicker is a color row's picker: the swatch that opens it, the ready colors, and
// hue, saturation and lightness to set one finely.
type colorPicker struct {
	open, done, cancel widget.Clickable
	shown              bool
	ready              []widget.Clickable
	h, s, l            widget.Float
}

// start opens p at hex, the row's color.
func (p *colorPicker) start(hex string) {
	p.shown = true
	c, _ := hexColor(hex)
	p.h.Value, p.s.Value, p.l.Value = hslOf(c)
	if len(p.ready) != len(swatches) {
		p.ready = make([]widget.Clickable, len(swatches))
	}
}

// picked is the color the sliders set, as #rrggbb.
func (p *colorPicker) picked() string { return hexOf(fromHSL(p.h.Value, p.s.Value, p.l.Value)) }

// layoutColorPicker draws p under its row: the ready colors, the sliders with a preview,
// and Use and Cancel.
func (u *ui) layoutColorPicker(gtx C, p *colorPicker) D {
	slider := func(v *widget.Float, label string) layout.FlexChild {
		return layout.Rigid(func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					gtx.Constraints.Min.X = gtx.Dp(90)
					return material.Body2(u.th, label).Layout(gtx)
				}),
				layout.Flexed(1, material.Slider(u.th, v).Layout),
			)
		})
	}
	now, _ := hexColor(p.picked())
	return layout.Inset{Left: unit.Dp(30), Top: unit.Dp(6), Bottom: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D { return u.swatchGrid(gtx, p) }),
			layout.Rigid(layout.Spacer{Height: unit.Dp(6)}.Layout),
			slider(&p.h, "Hue"), slider(&p.s, "Saturation"), slider(&p.l, "Lightness"),
			layout.Rigid(func(gtx C) D {
				return u.row(gtx,
					rigid(func(gtx C) D { return box(gtx, now, 40, 24) }),
					rigid(material.Body1(u.th, "  "+p.picked()+"  ").Layout),
					rigid(func(gtx C) D { return u.button(gtx, &p.done, "Use this color", true, true) }),
					rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
					rigid(func(gtx C) D { return u.button(gtx, &p.cancel, "Cancel", true, false) }),
				)
			}),
		)
	})
}

// swatchGrid lays the ready colors out in rows that fit the width.
func (u *ui) swatchGrid(gtx C, p *colorPicker) D {
	side, gap := gtx.Dp(28), gtx.Dp(6)
	per := max(1, (gtx.Constraints.Max.X+gap)/(side+gap))
	y := 0
	for i, hex := range swatches {
		c, _ := hexColor(hex)
		x := (i % per) * (side + gap)
		y = (i / per) * (side + gap)
		at := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
		cell := gtx
		cell.Constraints = layout.Exact(image.Pt(side, side))
		p.ready[i].Layout(cell, func(gtx C) D { return box(gtx, c, 28, 28) })
		at.Pop()
	}
	return D{Size: image.Pt(gtx.Constraints.Max.X, y+side)}
}

// box is a rounded swatch of c, w×h dp.
func box(gtx C, c color.NRGBA, w, h unit.Dp) D {
	size := image.Pt(gtx.Dp(w), gtx.Dp(h))
	paint.FillShape(gtx.Ops, c, clip.UniformRRect(image.Rectangle{Max: size}, gtx.Dp(4)).Op(gtx.Ops))
	return D{Size: size}
}

// hslOf is c as hue, saturation and lightness, each 0–1.
func hslOf(c color.NRGBA) (h, s, l float32) {
	r, g, b := float64(c.R)/255, float64(c.G)/255, float64(c.B)/255
	hi, lo := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	lf := (hi + lo) / 2
	if hi == lo {
		return 0, 0, float32(lf)
	}
	d := hi - lo
	sf := d / (1 - math.Abs(2*lf-1))
	var hf float64
	switch hi {
	case r:
		hf = math.Mod((g-b)/d, 6)
	case g:
		hf = (b-r)/d + 2
	default:
		hf = (r-g)/d + 4
	}
	hf /= 6
	if hf < 0 {
		hf++
	}
	return float32(hf), float32(sf), float32(lf)
}

// fromHSL is the color of hue, saturation and lightness, each 0–1.
func fromHSL(h, s, l float32) color.NRGBA {
	hf, sf, lf := float64(h), float64(s), float64(l)
	c := (1 - math.Abs(2*lf-1)) * sf
	x := c * (1 - math.Abs(math.Mod(hf*6, 2)-1))
	m := lf - c/2
	var r, g, b float64
	switch int(hf*6) % 6 {
	case 0:
		r, g, b = c, x, 0
	case 1:
		r, g, b = x, c, 0
	case 2:
		r, g, b = 0, c, x
	case 3:
		r, g, b = 0, x, c
	case 4:
		r, g, b = x, 0, c
	default:
		r, g, b = c, 0, x
	}
	to := func(v float64) uint8 { return uint8(math.Round(math.Min(1, math.Max(0, v+m)) * 255)) }
	return color.NRGBA{R: to(r), G: to(g), B: to(b), A: 0xff}
}

// hexOf is c as #rrggbb.
func hexOf(c color.NRGBA) string { return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B) }

// heading is a part of the Theme page: a mode's colors, the accounts, the people.
func (u *ui) heading(text string) layout.Widget {
	return func(gtx C) D {
		return layout.Inset{Top: unit.Dp(12)}.Layout(gtx, material.Subtitle1(u.th, text).Layout)
	}
}

// subheading is a group of a mode's colors.
func (u *ui) subheading(text string) layout.Widget {
	return func(gtx C) D {
		l := material.Subtitle2(u.th, text)
		l.Color = u.pal.accent
		return layout.Inset{Top: unit.Dp(6), Left: unit.Dp(4)}.Layout(gtx, l.Layout)
	}
}
