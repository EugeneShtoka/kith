//go:build gio

package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// Typing tells the room once, renews the notice every typingRefresh while it goes on,
// stops it when the words are emptied (sent or cleared), and moves it when typing
// goes on in another room: the old room is told first.
func TestTypingNotices(t *testing.T) {
	t.Parallel()
	const a, b = "matrix:4f1c9e2a7b3d5c60/!a:example.org", "matrix:4f1c9e2a7b3d5c60/!b:example.org"
	at := time.Unix(1_700_000_000, 0)
	var out typingOut
	for _, tc := range []struct {
		room  string
		text  string
		after time.Duration
		want  string
	}{
		{a, "h", 0, "[{a true}]"},
		{a, "hi", time.Second, "[]"},
		{a, "hi th", typingRefresh - time.Second, "[]"},
		{a, "hi the", typingRefresh, "[{a true}]"}, // renewed
		{a, "  ", typingRefresh + time.Second, "[{a false}]"},
		{a, "", typingRefresh + 2*time.Second, "[]"}, // nothing to stop
		{a, "x", typingRefresh + 3*time.Second, "[{a true}]"},
		{b, "y", typingRefresh + 4*time.Second, "[{a false} {b true}]"},
	} {
		got := out.typed(domain.RoomID(tc.room), tc.text, at.Add(tc.after))
		if s := short(got, a, b); s != tc.want {
			t.Errorf("%q in %s after %s: %s, want %s", tc.text, tc.room, tc.after, s, tc.want)
		}
	}
	if got := short(out.stop(), a, b); got != "[{b false}]" {
		t.Errorf("leaving b: %s", got)
	}
	if got := out.stop(); got != nil {
		t.Errorf("stopping twice: %v", got)
	}
}

// short names the notices' rooms a and b, for comparing.
func short(ns []typingNotice, a, b string) string {
	if len(ns) == 0 {
		return "[]"
	}
	out := "["
	for i, n := range ns {
		if i > 0 {
			out += " "
		}
		name := map[string]string{a: "a", b: "b"}[string(n.room)]
		out += fmt.Sprintf("{%s %v}", name, n.typing)
	}
	return out + "]"
}
