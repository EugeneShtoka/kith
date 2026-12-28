// SPDX-License-Identifier: Unlicense OR MIT

package seltext

import (
	"image"
	"testing"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"
)

// laidOut draws spans width px wide with Go's fonts only, so the boxes are the same on
// every machine, and returns the state the frame left.
func laidOut(t *testing.T, width int, spans ...SpanStyle) (*State, layout.Dimensions) {
	t.Helper()
	shaper := text.NewShaper(text.NoSystemFonts(), text.WithCollection(gofont.Collection()))
	gtx := layout.Context{
		Ops:         new(op.Ops),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(width, 1000)},
	}
	st := new(State)
	dims := Text(st, shaper, spans...).Layout(gtx)
	return st, dims
}

func span(s string) SpanStyle { return SpanStyle{Size: 16, Content: s} }

// The clusters cover every byte once, in order, across spans and wrapped lines, so any
// selection maps back to the text exactly.
func TestClustersCoverTheTextInOrder(t *testing.T) {
	for name, spans := range map[string][]SpanStyle{
		"one line":   {span("Hello "), {Size: 16, Content: "world", Font: font.Font{Weight: font.Bold}}},
		"wrapped":    {span("the quick brown fox jumps over the lazy dog again and again")},
		"newlines":   {span("first\nsecond\n"), span("third")},
		"multi-byte": {span("Лев Толстой — ü"), span(" ok")},
	} {
		t.Run(name, func(t *testing.T) {
			st, _ := laidOut(t, 120, spans...)
			at := 0
			for _, c := range st.clusters {
				if c.start != at || c.end <= c.start {
					t.Fatalf("cluster %d..%d after byte %d: the clusters leave a gap or overlap", c.start, c.end, at)
				}
				at = c.end
			}
			if at != len(st.text) {
				t.Fatalf("clusters end at byte %d of %d", at, len(st.text))
			}
		})
	}
}

func TestOffsetAtFollowsThePointer(t *testing.T) {
	st, dims := laidOut(t, 120, span("the quick brown fox jumps over the lazy dog"))
	first := st.clusters[0].box
	if got := st.offsetAt(f32.Pt(0, float32(first.Min.Y+1))); got != 0 {
		t.Errorf("the left edge of the first line is byte %d, want 0", got)
	}
	if got := st.offsetAt(f32.Pt(float32(dims.Size.X+50), float32(dims.Size.Y+50))); got != len(st.text) {
		t.Errorf("past the end of the text is byte %d, want %d", got, len(st.text))
	}
	lines := map[int]bool{}
	for _, c := range st.clusters {
		lines[c.box.Min.Y] = true
	}
	if len(lines) < 2 {
		t.Fatalf("the text did not wrap at 120px (%d line)", len(lines))
	}
	// The middle of each cluster's right half is that cluster's end.
	for _, c := range st.clusters {
		mid := c.box.Min.X + c.box.Dx()*3/4
		if c.box.Dx() < 4 {
			continue
		}
		if got := st.offsetAt(f32.Pt(float32(mid), float32(c.box.Min.Y+1))); got != c.end {
			t.Fatalf("right half of %q is byte %d, want %d", st.text[c.start:c.end], got, c.end)
		}
	}
}

func TestSelectedTextIsTheBytesBetween(t *testing.T) {
	st, _ := laidOut(t, 400, span("copy "), SpanStyle{Size: 16, Content: "this", Font: font.Font{Weight: font.Bold}}, span(" part"))
	st.anchor, st.caret = 10, 5 // dragged right to left
	if got := st.SelectedText(); got != "this " {
		t.Errorf("selected %q, want %q", got, "this ")
	}
}

func TestLinkAtIsWhereTheLinkIsDrawn(t *testing.T) {
	st, _ := laidOut(t, 400, span("see "), SpanStyle{Size: 16, Content: "kith", Link: "https://example.org"}, span(" now"))
	var in, out image.Point
	for _, c := range st.clusters {
		mid := image.Pt((c.box.Min.X+c.box.Max.X)/2, (c.box.Min.Y+c.box.Max.Y)/2)
		switch st.text[c.start:c.end] {
		case "i":
			in = mid
		case "w":
			out = mid
		}
	}
	if got := st.linkAt(f32.Pt(float32(in.X), float32(in.Y))); got != "https://example.org" {
		t.Errorf("link under the link's letters is %q", got)
	}
	if got := st.linkAt(f32.Pt(float32(out.X), float32(out.Y))); got != "" {
		t.Errorf("link under plain text is %q, want none", got)
	}
}

// A right-to-left run draws inside the text's box: its first letter in logical order is
// its rightmost, and the rest are left of it, not left of the box.
func TestRightToLeftDrawsInsideTheBox(t *testing.T) {
	st, dims := laidOut(t, 120, span("שלום לכולם, מה שלומכם היום? hello"))
	for _, c := range st.clusters {
		if c.box.Min.X < 0 || c.box.Max.X > dims.Size.X {
			t.Fatalf("%q is drawn at x %d..%d, outside the box 0..%d", st.text[c.start:c.end], c.box.Min.X, c.box.Max.X, dims.Size.X)
		}
	}
}

// box returns where the cluster of s's text starting at byte start was drawn.
func box(t *testing.T, st *State, start int) image.Rectangle {
	t.Helper()
	for _, c := range st.clusters {
		if c.start == start {
			return c.box
		}
	}
	t.Fatalf("no cluster starts at byte %d", start)
	return image.Rectangle{}
}

// A paragraph whose first letter is right-to-left (Hebrew or Arabic) ends at the box's
// right edge, as the desktop's unicode-bidi: plaintext draws it; the next paragraph,
// English, starts at the left.
func TestRightToLeftParagraphSitsRight(t *testing.T) {
	for _, rtl := range []string{"שלום", "مرحبا"} {
		st, dims := laidOut(t, 400, span(rtl+"\n"), span("hello"))
		if dims.Size.X != 400 {
			t.Errorf("%s: the text is %d wide, want the whole 400", rtl, dims.Size.X)
		}
		if got := box(t, st, 0).Max.X; got != 400 {
			t.Errorf("%s: its first letter ends at x %d, want the right edge 400", rtl, got)
		}
		if got := box(t, st, len(rtl)+1).Min.X; got != 0 {
			t.Errorf("%s: the English after it starts at x %d, want 0", rtl, got)
		}
	}
}

// In a right-to-left paragraph the line's first span is its rightmost, and a number
// after the words goes left of them, not right as a left-to-right paragraph puts it.
func TestRightToLeftParagraphOrdersRightToLeft(t *testing.T) {
	st, _ := laidOut(t, 400, span("שלום "), SpanStyle{Size: 16, Content: "עולם 2", Font: font.Font{Weight: font.Bold}})
	first, second := box(t, st, 0), box(t, st, len("שלום "))
	if first.Min.X < second.Max.X {
		t.Errorf("the first span is at x %d, left of the second's end %d", first.Min.X, second.Max.X)
	}
	if two := box(t, st, len("שלום עולם ")); two.Max.X > second.Min.X {
		t.Errorf("the 2 is at x %d..%d, right of its words at %d", two.Min.X, two.Max.X, second.Min.X)
	}
}

// A text reads right to left when its first strong letter does, whatever comes before
// it; a later paragraph does not decide it.
func TestRightToLeftIsTheFirstStrongLetter(t *testing.T) {
	for s, want := range map[string]bool{
		"שלום":        true,
		"2) מה שלומך": true,
		"مرحبا":       true,
		"hello שלום":  false,
		"hello\nשלום": false,
		"123 ...":     false,
		"":            false,
		"👍 כן":        true,
	} {
		if got := RightToLeft(s); got != want {
			t.Errorf("RightToLeft(%q) = %v, want %v", s, got, want)
		}
	}
}

// A finger's tap wobbles by up to 3dp and still clicks; a press ended by a hold does not.
func TestATapThatWobblesClicksItsLink(t *testing.T) {
	st, _ := laidOut(t, 400, SpanStyle{Size: 16, Content: "https://example.org", Link: "https://example.org"})
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 3, PxPerSp: 3}}
	for _, tc := range []struct {
		name  string
		by    float32
		held  bool
		click bool
	}{{"wobble", 8, false, true}, {"drag", 10, false, false}, {"held", 0, true, false}} {
		at := f32.Pt(20, 8)
		st.pointer(gtx, pointer.Event{Kind: pointer.Press, Buttons: pointer.ButtonPrimary, Position: at})
		at.X += tc.by
		st.pointer(gtx, pointer.Event{Kind: pointer.Drag, Buttons: pointer.ButtonPrimary, Position: at})
		if tc.held {
			st.EndPress()
		}
		st.pointer(gtx, pointer.Event{Kind: pointer.Release, Position: at})
		if _, got := st.Clicked(); got != tc.click {
			t.Errorf("%s: clicked %v, want %v", tc.name, got, tc.click)
		}
	}
}
