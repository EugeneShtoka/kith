//go:build gio

package main

import (
	"image"
	"image/color"
	"testing"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/richtext"
	"github.com/EugeneShtoka/kith/internal/seltext"
)

func TestBareLinksStopBeforePunctuation(t *testing.T) {
	body := "see https://example.org/a?b=1, and (https://example.net/x)."
	_, spans := drawn(domain.Message{Body: body}, body)
	var got []string
	for _, s := range spans {
		got = append(got, body[s.Start:s.End])
	}
	want := []string{"https://example.org/a?b=1", "https://example.net/x"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("links = %q, want %q", got, want)
	}
}

func TestStylesCutAtEveryEdge(t *testing.T) {
	u := &ui{th: material.NewTheme(), pal: themeOf(config.Config{}, config.Device{})}
	text := "plain bold code link"
	spans := []richtext.Span{
		{Start: 6, End: 15, Bold: true},
		{Start: 11, End: 15, Code: true},
		{Start: 16, End: 20, Link: true, Href: "https://example.org"},
	}
	st := u.styles(text, spans, u.pal.text)
	var pieces []string
	for _, s := range st {
		pieces = append(pieces, s.Content)
	}
	want := []string{"plain ", "bold ", "code", " ", "link"}
	if len(pieces) != len(want) {
		t.Fatalf("pieces = %q, want %q", pieces, want)
	}
	for i := range want {
		if pieces[i] != want[i] {
			t.Fatalf("pieces = %q, want %q", pieces, want)
		}
	}
	if st[1].Font.Weight != font.Bold || st[2].Font.Typeface != "monospace" || st[2].Font.Weight != font.Bold {
		t.Error("bold and code do not both reach the piece under both")
	}
	if st[4].Link != "https://example.org" || st[0].Link != "" {
		t.Error("only the link is clickable")
	}
	if st[2].Background == (color.NRGBA{}) || st[1].Background != (color.NRGBA{}) {
		t.Error("only code has a background")
	}
}

func TestOnlyWebAndMailLinksOpen(t *testing.T) {
	for href, opens := range map[string]bool{
		"https://example.org": true, "HTTP://example.org": true, "mailto:a@example.org": true,
		"file:///etc/passwd": false, "javascript:alert(1)": false, "ssh://host": false, "": false,
	} {
		if got := webOrMail(href); got != opens {
			t.Errorf("webOrMail(%q) = %v, want %v", href, got, opens)
		}
	}
}

// A right-to-left message's reactions sit at the right: their row takes the whole
// width, its pills pushed to the end. A left-to-right message's row is only as wide
// as its pills.
func TestReactionsFollowTheMessagesSide(t *testing.T) {
	u := &ui{th: material.NewTheme(), pal: themeOf(config.Config{}, config.Device{})}
	rs := []domain.Reaction{{ID: "$a", Key: "👍"}, {ID: "$b", Key: "😂"}}
	for _, tc := range []struct {
		body string
		full bool
	}{{"כן, זה לא פשוט", true}, {"sounds good", false}} {
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(600, 400)}}
		dims := u.layoutReactions(gtx, rs, seltext.RightToLeft(tc.body))
		if full := dims.Size.X == 600; full != tc.full {
			t.Errorf("%q: reactions %d wide of 600, want the whole width %v", tc.body, dims.Size.X, tc.full)
		}
	}
}
