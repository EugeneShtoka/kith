//go:build gio

package main

import (
	"testing"

	emoji "eliasnaur.com/font/noto/emoji/color"
	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/font/opentype"
	giotext "gioui.org/text"
	"golang.org/x/image/math/fixed"
)

// A space beside an emoji is as wide as any other space: the color emoji font's own
// space is an emoji wide, and the one after an emoji was drawn in it (gio parity 21).
func TestASpaceAfterAnEmojiIsAnOrdinarySpace(t *testing.T) {
	faces, err := opentype.ParseCollection(emoji.TTF)
	if err != nil {
		t.Fatal(err)
	}
	for i := range faces {
		faces[i].Font.Typeface = "emoji"
	}
	sh := giotext.NewShaper(giotext.NoSystemFonts(), giotext.WithCollection(append(gofont.Collection(), faces...)))
	for _, s := range []string{"c 👍 d", "c 👍🏽 d", "c 👍  d", "👍 d"} {
		sh.LayoutString(giotext.Parameters{Font: font.Font{Typeface: "Go, emoji"}, PxPerEm: fixed.I(48), MaxWidth: 1 << 20, MaxLines: 1}, s)
		var spaces []fixed.Int26_6
		for {
			g, ok := sh.NextGlyph()
			if !ok {
				break
			}
			if g.Bounds.Empty() && g.Advance > 0 { // a space draws nothing
				spaces = append(spaces, g.Advance)
			}
		}
		for _, a := range spaces {
			if a != spaces[0] {
				t.Errorf("%q: spaces %v wide, want all alike", s, spaces)
				break
			}
		}
		if len(spaces) == 0 || spaces[0] > fixed.I(20) {
			t.Errorf("%q: spaces %v wide, want an ordinary space's", s, spaces)
		}
	}
}
