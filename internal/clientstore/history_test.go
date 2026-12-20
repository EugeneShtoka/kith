package clientstore_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/clientstore"
)

func strs(rows [][]byte) []string {
	out := make([]string, len(rows))
	for i, b := range rows {
		out[i] = string(b)
	}
	return out
}

// A room's messages come in the bridge's order: by time, then its order among one
// time's, then numbered IDs by length and text; Around reads a message's neighbors in
// that order, as kithd's MessagesAround does, and none for a message not held.
func TestMessagesComeInTheBridgesOrder(t *testing.T) {
	t.Parallel()
	s := open(t, filepath.Join(t.TempDir(), "proxy.db"), newKey(t))
	ctx := t.Context()
	at := func(event string, ms int, ord int64) clientstore.Message {
		return clientstore.Message{Event: event, At: time.UnixMilli(int64(ms)), Order: ord, Message: []byte(event)}
	}
	// Written in another order than the room's, so the store's own numbering cannot pass.
	if err := s.PutStream(ctx, "!r", []clientstore.Message{
		at("$100", 5, 0), at("$late", 9, 0), at("$b", 5, 2), at("$99", 5, 0), at("$a", 5, 1), at("$first", 1, 0),
	}, "messages", "e", 1); err != nil {
		t.Fatal(err)
	}
	all := []string{"$first", "$99", "$100", "$a", "$b", "$late"}
	rows, err := s.Timeline(ctx, "!r", 10)
	if err != nil || !slices.Equal(strs(rows), all) {
		t.Errorf("Timeline = %q, %v; want %q", strs(rows), err, all)
	}
	rows, err = s.Timeline(ctx, "!r", 2)
	if err != nil || !slices.Equal(strs(rows), all[4:]) {
		t.Errorf("Timeline's newest 2 = %q, %v; want %q", strs(rows), err, all[4:])
	}
	for _, tc := range []struct {
		event         string
		before, after int
		want          []string
	}{
		{"$a", 2, 1, all[1:5]},
		{"$a", 0, 0, []string{"$a"}},
		{"$first", 3, 0, []string{"$first"}},
		{"$late", 100, 0, all},
		{"$none", 3, 3, nil},
	} {
		rows, err := s.Around(ctx, "!r", tc.event, tc.before, tc.after)
		if err != nil || !slices.Equal(strs(rows), tc.want) {
			t.Errorf("Around(%s, %d, %d) = %q, %v; want %q", tc.event, tc.before, tc.after, strs(rows), err, tc.want)
		}
	}
}

// A newest page has the room asked back from its oldest message; each older page from
// its own; a page short of the bridge's end leaves nothing behind. Behind names the
// room with the newest message first.
func TestPagesWalkBackToTheEnd(t *testing.T) {
	t.Parallel()
	s := open(t, filepath.Join(t.TempDir(), "proxy.db"), newKey(t))
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	page := func(room string, msgs []clientstore.Message, end bool) {
		t.Helper()
		asked, err := s.Ask(ctx)
		must(err)
		must(s.PutPage(ctx, room, msgs, asked, end))
	}
	behind := func(wantRoom, wantBack string) {
		t.Helper()
		room, back, ok, err := s.Behind(ctx)
		if err != nil || ok != (wantRoom != "") || room != wantRoom || back != wantBack {
			t.Errorf("Behind = %s %s %v %v; want %q %q", room, back, ok, err, wantRoom, wantBack)
		}
	}
	must(s.SetRooms(ctx, "Home", []string{"!old", "!new"}))
	unfilled, err := s.Unfilled(ctx)
	if err != nil || len(unfilled) != 2 {
		t.Fatalf("Unfilled = %v, %v", unfilled, err)
	}
	page("!old", []clientstore.Message{msg("$o5", 5, "o5"), msg("$o6", 6, "o6")}, false)
	page("!new", []clientstore.Message{msg("$n8", 8, "n8"), msg("$n9", 9, "n9")}, false)
	behind("!new", "$n8")
	page("!new", []clientstore.Message{msg("$n6", 6, "n6"), msg("$n7", 7, "n7")}, false)
	behind("!new", "$n6")
	page("!new", []clientstore.Message{msg("$n5", 5, "n5")}, true)
	behind("!old", "$o5")
	page("!old", nil, true)
	behind("", "")
	if got := bodies(t, s, "!new"); !slices.Equal(got, []string{"n5", "n6", "n7", "n8", "n9"}) {
		t.Errorf("!new = %q", got)
	}
	// Filled again from its newest: every room is asked from it, then back again.
	must(s.Unfill(ctx))
	behind("", "")
	page("!new", []clientstore.Message{msg("$n8", 8, "n8"), msg("$n9", 9, "n9")}, false)
	behind("!new", "$n8")
}

// Past the bound, the oldest messages across every room go first, down to a tenth
// below it; a page older than what went is not filled back, and ends its room's fill.
// A bound changed has every room filled back again.
func TestTheBoundTrimsTheOldestAcrossRooms(t *testing.T) {
	t.Parallel()
	s := open(t, filepath.Join(t.TempDir(), "proxy.db"), newKey(t))
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	body := func(i int) string { return strings.Repeat("x", 99) + string(rune('a'+i%26)) }
	must(s.SetRooms(ctx, "Home", []string{"!a", "!b"}))
	must(s.SetBound(ctx, 1000))
	for i := range 6 { // 600 bytes in each room, alternating in time
		must(s.PutStream(ctx, "!a", []clientstore.Message{msg("$a"+body(i)[99:], 10+2*i, body(i))}, "m", "e", int64(i)))
		must(s.PutStream(ctx, "!b", []clientstore.Message{msg("$b"+body(i)[99:], 11+2*i, body(i))}, "m", "e", int64(i)))
	}
	must(s.Trim(ctx))
	a, b := bodies(t, s, "!a"), bodies(t, s, "!b")
	// 1200 bytes down to 900: the three oldest, at 10 and 12 in !a and 11 in !b.
	if !slices.Equal(a, []string{body(2), body(3), body(4), body(5)}) || !slices.Equal(b, []string{body(1), body(2), body(3), body(4), body(5)}) {
		t.Errorf("after the trim !a = %d, !b = %d messages, want the newest 4 and 5", len(a), len(b))
	}
	// !b's newest page, then the page before it reaching past the trim: what is older
	// than the trim is left out, and the room filled back no further.
	asked, err := s.Ask(ctx)
	must(err)
	must(s.PutPage(ctx, "!b", []clientstore.Message{msg("$b"+body(5)[99:], 21, body(5))}, asked, false))
	asked, err = s.Ask(ctx)
	must(err)
	must(s.PutPage(ctx, "!b", []clientstore.Message{msg("$old", 1, "old"), msg("$b"+body(4)[99:], 19, body(4))}, asked, false))
	if got := bodies(t, s, "!b"); slices.Contains(got, "old") {
		t.Errorf("a page reaching past the trim filled back %q", got)
	}
	if room, _, ok, berr := s.Behind(ctx); berr != nil || ok {
		t.Errorf("Behind after a page past the trim = %s, %v; want none: it reached the bound", room, berr)
	}
	// A bound grown has every room filled again from its newest, so as far back as it
	// now reaches, and nothing the trim took is skipped.
	must(s.SetBound(ctx, 2000))
	if rooms, uerr := s.Unfilled(ctx); uerr != nil || len(rooms) != 2 {
		t.Errorf("Unfilled after the bound grew = %v, %v; want both rooms", rooms, uerr)
	}
	asked, err = s.Ask(ctx)
	must(err)
	must(s.PutPage(ctx, "!b", []clientstore.Message{msg("$older", 0, "older")}, asked, true))
	if got := bodies(t, s, "!b"); !slices.Contains(got, "older") {
		t.Errorf("after the bound grew a page older than the trim was left out: %q", got)
	}
}

// What the trim freed is given back to the disk at the next open.
func TestTheFileShrinksAtOpenAfterATrim(t *testing.T) {
	t.Parallel()
	path, key := filepath.Join(t.TempDir(), "proxy.db"), newKey(t)
	s, err := clientstore.Open(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	big := strings.Repeat("y", 1<<20)
	for i := range 48 {
		if err := s.PutStream(ctx, "!r", []clientstore.Message{msg(string(rune('A'+i)), i, big)}, "m", "e", int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetBound(ctx, 4<<20); err != nil {
		t.Fatal(err)
	}
	if err := s.Trim(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	size := func() int64 {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info.Size()
	}
	before := size()
	s = open(t, path, key)
	if after := size(); after > before/4 {
		t.Errorf("the file is %d bytes after the open, %d before: not rewritten", after, before)
	}
	if got := bodies(t, s, "!r"); len(got) != 3 {
		t.Errorf("the store holds %d messages after the rewrite, want the 3 the bound kept", len(got))
	}
}

// The bound counts what is held: a message written again at its new size, a room no
// profile holds gone with its messages, and a trim's own deletions, so a second trim
// finds nothing more to take.
func TestTheBoundCountsWhatIsHeld(t *testing.T) {
	t.Parallel()
	s := open(t, filepath.Join(t.TempDir(), "proxy.db"), newKey(t))
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	hundred := strings.Repeat("z", 100)
	must(s.SetRooms(ctx, "Home", []string{"!a", "!b"}))
	must(s.SetBound(ctx, 1000))
	for i := range 5 {
		must(s.PutStream(ctx, "!a", []clientstore.Message{msg("$a"+string(rune('0'+i)), 10+i, hundred)}, "m", "e", 1))
		must(s.PutStream(ctx, "!b", []clientstore.Message{msg("$b"+string(rune('0'+i)), 20+i, hundred)}, "m", "e", 1))
	}
	must(s.Trim(ctx))
	if n := len(bodies(t, s, "!a")) + len(bodies(t, s, "!b")); n != 10 {
		t.Fatalf("a store at its bound was trimmed to %d messages", n)
	}
	// !b goes, and !a grows back to the bound: nothing to trim.
	must(s.SetRooms(ctx, "Home", []string{"!a"}))
	for i := 5; i < 10; i++ {
		must(s.PutStream(ctx, "!a", []clientstore.Message{msg("$a"+string(rune('0'+i)), 30+i, hundred)}, "m", "e", 1))
	}
	must(s.Trim(ctx))
	if n := len(bodies(t, s, "!a")); n != 10 {
		t.Fatalf("after !b went, a store at its bound was trimmed to %d messages", n)
	}
	// An edit makes !a's newest 300 bytes: 1200, trimmed to 900 by its 3 oldest.
	must(s.PutStream(ctx, "!a", []clientstore.Message{msg("$a9", 39, strings.Repeat("w", 300))}, "m", "e", 2))
	must(s.Trim(ctx))
	if n := len(bodies(t, s, "!a")); n != 7 {
		t.Errorf("after an edit grew the store past its bound, %d messages are held, want 7", n)
	}
	must(s.Trim(ctx))
	if n := len(bodies(t, s, "!a")); n != 7 {
		t.Errorf("a second trim left %d messages, want the 7 the first left", n)
	}
}
