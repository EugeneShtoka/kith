package clientstore_test

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/clientstore"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// said is a message whose bytes are its event, with what search reads of it.
func said(event string, at int, body, sender, name string) clientstore.Message {
	return clientstore.Message{Event: event, At: time.UnixMilli(int64(at)), Message: []byte(event),
		Searched: clientstore.Searched{Body: body, Sender: sender, SenderName: name}}
}

// searchStore holds !a and !b in Home and !c in Work, with what each message says.
func searchStore(t *testing.T, msgs map[string][]clientstore.Message) *clientstore.Store {
	t.Helper()
	s := open(t, filepath.Join(t.TempDir(), "proxy.db"), newKey(t))
	ctx := t.Context()
	if err := s.SetRooms(ctx, "Home", []string{"!a", "!b"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRooms(ctx, "Work", []string{"!c"}); err != nil {
		t.Fatal(err)
	}
	change := int64(0)
	for _, room := range []string{"!a", "!b", "!c"} {
		change++
		if err := s.PutStream(ctx, room, msgs[room], "messages", "e", change); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// found is the events s finds, in order.
func found(t *testing.T, s *clientstore.Store, q clientstore.Search) []string {
	t.Helper()
	if q.Limit == 0 {
		q.Limit = 50
	}
	hits, err := s.Search(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = string(h.Message)
	}
	return out
}

// Terms find the messages holding a word they begin, newest first across rooms, each
// with its match bracketed; a named profile narrows to its rooms, whatever rooms were
// asked; no rooms asked is none.
func TestSearchFindsWhatIsHeldNewestFirst(t *testing.T) {
	t.Parallel()
	s := searchStore(t, map[string][]clientstore.Message{
		"!a": {said("$a1", 1, "deploy on friday", "@x", "X"), said("$a2", 4, "lunch", "@x", "X")},
		"!b": {said("$b1", 3, "the deployment failed", "@y", "Y")},
		"!c": {said("$c1", 5, "deploy the fix", "@z", "Z")},
	})
	match := domain.MatchQuery("depl")
	if got := found(t, s, clientstore.Search{Match: match, AllRooms: true}); !slices.Equal(got, []string{"$c1", "$b1", "$a1"}) {
		t.Errorf("every room = %v, want newest first", got)
	}
	if got := found(t, s, clientstore.Search{Match: match, AllRooms: true, Profile: "Home"}); !slices.Equal(got, []string{"$b1", "$a1"}) {
		t.Errorf("every room in Home = %v, want Home's", got)
	}
	if got := found(t, s, clientstore.Search{Match: match, Rooms: []string{"!a", "!c"}, Profile: "Home"}); !slices.Equal(got, []string{"$a1"}) {
		t.Errorf("!a and !c in Home = %v, want !a's only", got)
	}
	if got := found(t, s, clientstore.Search{Match: match, Profile: "Home"}); len(got) != 0 {
		t.Errorf("no rooms = %v, want none", got)
	}
	if got := found(t, s, clientstore.Search{Match: match, AllRooms: true, Limit: 1}); !slices.Equal(got, []string{"$c1"}) {
		t.Errorf("a limit of 1 = %v, want the newest", got)
	}
	hits, err := s.Search(t.Context(), clientstore.Search{Match: match, Rooms: []string{"!b"}, Limit: 5, Start: "[", End: "]", Tokens: 12})
	if err != nil || len(hits) != 1 || hits[0].Snippet != "the [deployment] failed" {
		t.Errorf("the snippet = %v, %v; want the match bracketed", hits, err)
	}
}

// What a message says now is what is found: an edit's new words and not its old, and
// nothing once it is redacted.
func TestAnEditOrARedactionChangesWhatIsFound(t *testing.T) {
	t.Parallel()
	s := searchStore(t, map[string][]clientstore.Message{"!a": {said("$1", 1, "alpha", "@x", "X")}})
	ctx := t.Context()
	search := func(term string) []string {
		return found(t, s, clientstore.Search{Match: domain.MatchQuery(term), AllRooms: true})
	}
	if got := search("alpha"); !slices.Equal(got, []string{"$1"}) {
		t.Fatalf("before the edit = %v", got)
	}
	if err := s.PutStream(ctx, "!a", []clientstore.Message{said("$1", 1, "beta", "@x", "X")}, "messages", "e", 10); err != nil {
		t.Fatal(err)
	}
	if got, now := search("alpha"), search("beta"); len(got) != 0 || !slices.Equal(now, []string{"$1"}) {
		t.Errorf("after the edit alpha = %v, beta = %v; want only beta", got, now)
	}
	gone := said("$1", 1, "beta", "@x", "X")
	gone.Redacted = true
	if err := s.PutStream(ctx, "!a", []clientstore.Message{gone}, "messages", "e", 11); err != nil {
		t.Fatal(err)
	}
	if got := search("beta"); len(got) != 0 {
		t.Errorf("after the redaction = %v, want none", got)
	}
}

// Without terms the filters alone search, as kithd's do: a sender's ID or name, the
// senders named (none being no one), mentions, attachments, times, tracked words (none
// tracked matching nothing).
func TestTheFiltersNarrow(t *testing.T) {
	t.Parallel()
	mention := said("$m", 2, "hey you", "@y:x", "Yael")
	mention.Mentioned = true
	file := said("$f", 3, "photo.jpg", "@x:x", "Xavier")
	file.File = true
	s := searchStore(t, map[string][]clientstore.Message{
		"!a": {said("$1", 1, "deploy 50%_done", "@x:x", "Xavier"), mention, file, said("$4", 4, "later", "@z:x", "Zoe")},
	})
	for _, tc := range []struct {
		name string
		q    clientstore.Search
		want []string
	}{
		{"a name's fragment", clientstore.Search{Sender: "avi"}, []string{"$f", "$1"}},
		{"an ID's fragment", clientstore.Search{Sender: "@z"}, []string{"$4"}},
		{"a fragment with a wildcard", clientstore.Search{Sender: "%"}, nil},
		{"the senders named", clientstore.Search{Senders: []string{"@y:x", "@z:x"}}, []string{"$4", "$m"}},
		{"no sender named", clientstore.Search{Senders: []string{}}, nil},
		{"mentions", clientstore.Search{Mentioned: true}, []string{"$m"}},
		{"attachments", clientstore.Search{File: true}, []string{"$f"}},
		{"since and until", clientstore.Search{Since: time.UnixMilli(2), Until: time.UnixMilli(4)}, []string{"$f", "$m"}},
		{"tracked words", clientstore.Search{Tracked: true, Words: []string{"*_DONE*", "later"}}, []string{"$4", "$1"}},
		{"none tracked", clientstore.Search{Tracked: true, Words: []string{" * "}}, nil},
	} {
		tc.q.AllRooms = true
		if got := found(t, s, tc.q); !slices.Equal(got, tc.want) {
			t.Errorf("%s = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// What the bound trims is not found, nor by the words it said when a message newer than
// it takes its place in the file: a page of older history is written last, so the
// bound trims the last rows written.
func TestWhatTheBoundTrimsIsNotFound(t *testing.T) {
	t.Parallel()
	s := searchStore(t, nil)
	ctx := t.Context()
	var msgs []clientstore.Message
	for i := range 10 {
		m := said("$"+string(rune('a'+i)), 10*i, "word", "@x", "X")
		m.Message = []byte(strings.Repeat("x", 90) + m.Event) // what the bound counts
		msgs = append(msgs, m)
	}
	if err := s.PutStream(ctx, "!a", msgs, "messages", "e", 5); err != nil {
		t.Fatal(err)
	}
	if err := s.SetBound(ctx, 500); err != nil {
		t.Fatal(err)
	}
	if err := s.Trim(ctx); err != nil {
		t.Fatal(err)
	}
	held := bodies(t, s, "!a")
	got := found(t, s, clientstore.Search{Match: domain.MatchQuery("word"), AllRooms: true})
	slices.Reverse(got)
	if len(held) == 10 || !slices.Equal(got, held) {
		t.Errorf("after the trim the search found %v, the store holds %v", got, held)
	}

	asked, err := s.Ask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Older than every message held, newer than what the bound trimmed: kept.
	page := said("$older", 55, "ancient", "@x", "X")
	page.Message = []byte(strings.Repeat("x", 400))
	if err := s.PutPage(ctx, "!b", []clientstore.Message{page}, asked, false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetBound(ctx, 600); err != nil {
		t.Fatal(err)
	}
	if err := s.Trim(ctx); err != nil {
		t.Fatal(err)
	}
	if got := found(t, s, clientstore.Search{Match: domain.MatchQuery("ancient"), AllRooms: true}); len(got) != 0 {
		t.Fatalf("the page was not trimmed: %v", got)
	}
	if err := s.PutStream(ctx, "!b", []clientstore.Message{said("$newer", 200, "fresh", "@x", "X")}, "messages", "e", 6); err != nil {
		t.Fatal(err)
	}
	if got := found(t, s, clientstore.Search{Match: domain.MatchQuery("ancient"), AllRooms: true}); len(got) != 0 {
		t.Errorf("a message trimmed is found as %v, written after it", got)
	}
}

// Senders rank as kithd's cache ranks them, who wrote most first, then who wrote
// last, each by the name on their newest message, in the rooms asked that a named
// profile holds.
func TestSendersRankByCountThenRecency(t *testing.T) {
	t.Parallel()
	s := searchStore(t, map[string][]clientstore.Message{
		"!a": {said("$1", 1, "", "@x", "Old X"), said("$2", 5, "", "@x", "X"), said("$3", 2, "", "@y", "Y")},
		"!b": {said("$4", 6, "", "@z", "Z"), said("$5", 3, "", "", "")},
		"!c": {said("$6", 7, "", "@w", "W"), said("$7", 8, "", "@w", "W"), said("$8", 9, "", "@w", "W"), said("$9", 10, "", "@x", "X at work")},
	})
	ctx := t.Context()
	got := func(rooms []string, all bool, profile string, limit int) []clientstore.Sender {
		t.Helper()
		senders, err := s.Senders(ctx, rooms, all, profile, nil, limit)
		if err != nil {
			t.Fatal(err)
		}
		return senders
	}
	if s := got(nil, true, "Home", 0); !slices.Equal(s, []clientstore.Sender{{"@x", "X"}, {"@z", "Z"}, {"@y", "Y"}}) {
		t.Errorf("Home's senders = %v", s)
	}
	if s := got(nil, true, "", 2); !slices.Equal(s, []clientstore.Sender{{"@x", "X at work"}, {"@w", "W"}}) {
		t.Errorf("every room's first two = %v", s)
	}
	if s := got([]string{"!c"}, false, "Home", 0); len(s) != 0 {
		t.Errorf("!c in Home = %v, want none", s)
	}
}

// Lists of hidden senders and stars longer than SQLite's 32,766 bound variables still
// answer, as kithd's do: each is one value.
func TestLongHiddenAndStarListsStillAnswer(t *testing.T) {
	t.Parallel()
	s := searchStore(t, map[string][]clientstore.Message{
		"!a": {said("$kept", 1, "hello", "@x", "X"), said("$hid", 2, "hello", "@h", "H")},
	})
	const n = 40000
	hidden := make([]string, 0, n+1)
	stars := make([]clientstore.Star, 0, n+1)
	for i := range n {
		hidden = append(hidden, fmt.Sprintf("@%d:x", i))
		stars = append(stars, clientstore.Star{Room: "!a", Event: fmt.Sprintf("$%d", i)})
	}
	hidden = append(hidden, "@h")
	stars = append(stars, clientstore.Star{Room: "!a", Event: "$kept"}, clientstore.Star{Room: "!a", Event: "$hid"})
	got := found(t, s, clientstore.Search{Match: domain.MatchQuery("hello"), AllRooms: true, Hidden: hidden, Starred: stars})
	if !slices.Equal(got, []string{"$kept"}) {
		t.Errorf("found %v, want $kept: starred, its sender not hidden", got)
	}
	senders, err := s.Senders(t.Context(), nil, true, "", hidden, 0)
	if err != nil || len(senders) != 1 || senders[0].ID != "@x" {
		t.Errorf("senders = %v, %v; want @x alone", senders, err)
	}
}
