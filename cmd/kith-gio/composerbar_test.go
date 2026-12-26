//go:build gio

package main

import (
	"image"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
)

// The formatting bar wraps the selection as the desktop's does (markup.test.ts), in
// runes, so words in any script keep their caret.
func TestMarkedFormatsTheSelectionAsTheDesktop(t *testing.T) {
	for _, tc := range []struct {
		text       string
		start, end int
		name       string
		want       string
		caret      int
	}{
		{"say hi now", 4, 6, "bold", "say **hi** now", 10},
		{"say hi now", 4, 6, "italic", "say *hi* now", 8},
		{"run ls", 4, 6, "code", "run `ls`", 8},
		{"ab", 1, 1, "bold", "a****b", 3},
		{"", 0, 0, "code", "``", 1},
		{"see docs", 4, 8, "link", "see [docs]()", 11},
		{"see ", 4, 4, "link", "see []()", 5},
		{"at https://kith.example/a", 3, 25, "link", "at [](https://kith.example/a)", 4},
		{"אמר שלום", 4, 8, "bold", "אמר **שלום**", 12},
	} {
		got, caret := marked([]rune(tc.text), tc.start, tc.end, tc.name)
		if got != tc.want || caret != tc.caret {
			t.Errorf("%s %q [%d,%d) = %q, caret %d; want %q, %d", tc.name, tc.text, tc.start, tc.end, got, caret, tc.want, tc.caret)
		}
	}
}

// The Later form reads its words as /at and /in do: a time, or what is wrong.
func TestLaterReadsAsAtAndIn(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		in        bool
		when      string
		want      time.Time
		wantWrong bool
	}{
		{false, "", time.Time{}, false},
		{true, "2h", now.Add(2 * time.Hour), false},
		{false, "9pm", time.Date(2026, 12, 19, 21, 0, 0, 0, time.UTC), false},
		{true, "soon", time.Time{}, true},
		{true, "-1h", time.Time{}, true},
	} {
		at, wrong := laterRead(tc.in, tc.when, now)
		if !at.Equal(tc.want) || (wrong != "") != tc.wantWrong {
			t.Errorf("in %v %q = %v, %q; want %v, wrong %v", tc.in, tc.when, at, wrong, tc.want, tc.wantWrong)
		}
	}
}

// On a phone the row under the composer is narrower than its buttons and the model's
// note together: Send keeps its width and the note is cut to one line, so the row
// stands as high as on a wide window rather than Send's letters going one per line.
func TestSendKeepsItsWidthOnANarrowPhone(t *testing.T) {
	u, _, _ := phoneUI(t)
	u.spells = map[*widget.Editor]*spelling{&u.composer: {model: modelAsk{refused: true}}}
	attach := new(widget.Clickable)
	height := func(width int) int {
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(width, 500)}}
		return u.layoutComposerActions(gtx, &u.composer, attach).Size.Y
	}
	wide := height(1000)
	for _, w := range []int{360, 320} {
		if got := height(w); got != wide {
			t.Errorf("at %dpx the row is %dpx high, on a wide window %dpx", w, got, wide)
		}
	}
}
