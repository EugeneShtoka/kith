//go:build gio

package main

import (
	"context"
	"image"
	"image/color"
	"maps"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// hueOf is id's initials hue, as the desktop hashes it (faces.ts hueOf: FNV-1a over
// UTF-16 units).
func hueOf(id string, hues int) int {
	h := uint32(0x811c9dc5)
	for _, unit := range utf16.Encode([]rune(id)) {
		h ^= uint32(unit)
		h *= 0x01000193
	}
	return int(h) % hues // h fits an int: the 64-bit targets kith builds for
}

// initials stand in for a name's picture, as faces.ts has them: the first letter of its
// first word and of its last; "#" for a name with no letter, "?" for an empty one.
func initials(name string) string {
	if !strings.ContainsFunc(name, unicode.IsLetter) {
		if strings.TrimSpace(name) == "" {
			return "?"
		}
		return "#"
	}
	if strings.HasPrefix(name, "@") && strings.Contains(name, ":") && !strings.ContainsAny(name, " \t") {
		name = name[1:strings.Index(name, ":")] // a Matrix ID is named by its local part
	}
	var words []string
	for w := range strings.FieldsSeq(name) {
		if i := strings.IndexFunc(w, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }); i >= 0 {
			r, _ := utf8.DecodeRuneInString(w[i:])
			words = append(words, string(r))
		}
	}
	if len(words) == 0 {
		return "?"
	}
	out := words[0]
	if len(words) > 1 {
		out += words[len(words)-1]
	}
	return strings.ToUpper(out)
}

// face is a person's or a room's picture: person "" for the room's own.
type face struct {
	room   domain.RoomID
	person string
}

// layoutFace draws a face size dp square: its picture once fetched (version is the one
// kithd names, "" for none), else its initials on its hue.
func (u *ui) layoutFace(ctx context.Context, gtx C, f face, version, id, name string, size unit.Dp) D {
	if version != "" && u.pal.pictures {
		if d, ok := u.layoutPicture(ctx, gtx, f, size); ok {
			return d
		}
	}
	return u.layoutGlyph(gtx, id, initials(name), size)
}

// layoutIcon draws a rail row's icon size dp square: its picture once fetched (its
// initials till then), else its text on its hue.
func (u *ui) layoutIcon(gtx C, row *domain.RailRow, size unit.Dp) D {
	if !domain.IsPictureIcon(row.Icon) {
		return u.layoutGlyph(gtx, row.Key, row.Icon, size)
	}
	if d, ok := u.layoutPicture(context.Background(), gtx, face{person: row.Icon}, size); ok {
		return d
	}
	return u.layoutGlyph(gtx, row.Key, initials(row.Label), size)
}

// layoutPicture draws f's picture size dp square once fetched, starting the fetch the
// first time; false till it is there.
func (u *ui) layoutPicture(ctx context.Context, gtx C, f face, size unit.Dp) (D, bool) {
	px := gtx.Dp(size)
	box := image.Pt(px, px)
	radius := gtx.Dp(6)
	if u.narrow {
		radius = px / 2 // a phone's faces are round
	}
	p := u.faces[f]
	if p == nil {
		p = new(picture)
		u.faces[f] = p
		go u.loadFace(ctx, f, p, px)
	}
	if !p.ok {
		return D{}, false
	}
	defer clip.UniformRRect(image.Rectangle{Max: box}, radius).Push(gtx.Ops).Pop()
	gtx.Constraints = layout.Exact(box)
	return widget.Image{Src: p.op, Fit: widget.Cover}.Layout(gtx), true
}

// layoutGlyph draws text (initials, an icon) on id's hue in a face size dp square.
func (u *ui) layoutGlyph(gtx C, id, text string, size unit.Dp) D {
	px := gtx.Dp(size)
	box := image.Pt(px, px)
	radius := gtx.Dp(6)
	if u.narrow {
		radius = px / 2
	}
	hue := u.pal.hues[hueOf(id, len(u.pal.hues))]
	paint.FillShape(gtx.Ops, hue, clip.UniformRRect(image.Rectangle{Max: box}, radius).Op(gtx.Ops))
	l := material.Label(u.th, unit.Sp(float32(size)*0.38), text)
	l.Font.Weight, l.Color = font.Bold, faceInk
	gtx.Constraints = layout.Exact(box)
	layout.Center.Layout(gtx, l.Layout)
	return D{Size: box}
}

// faceInk is the letters on a face's hue.
var faceInk = color.NRGBA{R: 0x11, G: 0x12, B: 0x14, A: 0xff}

// forgetFailedFaces has every picture not there fetched again when next drawn: kith-proxy
// answers from its store at each start and holds few of them, so what was asked before it
// reached the bridge failed. One still being fetched may be about to fail too.
func (u *ui) forgetFailedFaces() {
	maps.DeleteFunc(u.faces, func(_ face, p *picture) bool { return !p.ok })
}

// loadFace reads f's picture at px square, the size it is first drawn at.
// shortcut: a picture that is not square fits in px×px and Cover then enlarges it, a
// little soft; scale its short side to px if non-square faces turn up.
func (u *ui) loadFace(ctx context.Context, f face, p *picture, px int) {
	data, err := u.backend.LoadPicture(ctx, f.room, f.person)
	var img paint.ImageOp
	got := false
	if err == nil && len(data) > 0 {
		img, err = decode(data, px, px)
		got = err == nil
	}
	u.mu.Lock()
	if got {
		p.op, p.ok = img, true
	}
	p.err = err
	u.mu.Unlock()
	u.w.Invalidate()
}
