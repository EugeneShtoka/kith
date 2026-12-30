//go:build gio

package main

import (
	"context"
	"image"
	"slices"
	"testing"

	"connectrpc.com/connect"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// namesKithd is configKithd that lists people, and serves a room's cache.
type namesKithd struct {
	bulkKithd
	cached []*v1.Message
}

var namedPeople = []*v1.Member{{UserId: "@dana:x", DisplayName: "Dana Levi", KnownAs: "Dana Levi"}, {UserId: "@bo:x", DisplayName: "Bo Lind"}}

func (k *namesKithd) Members(context.Context, *connect.Request[v1.MembersRequest]) (*connect.Response[v1.MembersResponse], error) {
	return connect.NewResponse(&v1.MembersResponse{Members: namedPeople}), nil
}

func (k *namesKithd) SearchSenders(context.Context, *connect.Request[v1.SearchSendersRequest]) (*connect.Response[v1.SearchSendersResponse], error) {
	return connect.NewResponse(&v1.SearchSendersResponse{Members: namedPeople}), nil
}

func (k *namesKithd) CachedTimeline(context.Context, *connect.Request[v1.CachedTimelineRequest]) (*connect.Response[v1.CachedTimelineResponse], error) {
	return connect.NewResponse(&v1.CachedTimelineResponse{Messages: k.cached}), nil
}

// drawNames draws the card, and the question over it.
func drawNames(t *testing.T, u *ui) {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	var r input.Router
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(800, 1200)), Source: r.Source()}
	if u.placeNames != nil {
		u.layoutPlaceNames(t.Context(), gtx)
	}
	if u.prompting != nil {
		u.layoutPrompt(gtx)
	}
}

// openNames opens the card as open does, and waits for the rules and the people.
func openNames(t *testing.T, u *ui, open func()) *placeNames {
	t.Helper()
	u.mu.Lock()
	open()
	p := u.placeNames
	u.mu.Unlock()
	if p == nil {
		t.Fatal("no card")
	}
	settled(t, u, "the rules read", func() bool { return p.read && len(p.people) > 0 })
	drawNames(t, u)
	return p
}

// pressNames clicks btn and waits for the write to be shown.
func pressNames(t *testing.T, u *ui, p *placeNames, btn *widget.Clickable) {
	t.Helper()
	u.mu.Lock()
	btn.Click()
	u.mu.Unlock()
	drawNames(t, u)
	settled(t, u, "the change shown", func() bool { return !p.busy })
	drawNames(t, u)
}

func namesUI(t *testing.T, k *namesKithd) *ui {
	u, _ := bulkUI(t, &k.bulkKithd)
	served := kithdUI(t, k)
	u.backend = served.backend
	u.rail.served = map[domain.RoomID]domain.ServedRoom{"!a": {Home: "tag:Work"}}
	return u
}

// A place's own rule is changed from the card, that place's alone: begun from the one it
// follows, every other rule kept.
func TestNamesHereChangeThatPlaceAlone(t *testing.T) {
	friends := config.NameRule{Match: "tag:Friends", FirstNameOnly: new(true)}
	label := config.NameRule{Match: "place:Work", Strip: `\(WA\)`}
	k := &namesKithd{}
	k.cfg.Display.NameRules = []config.NameRule{friends, label}
	u := namesUI(t, k)
	rules := func() []config.NameRule { return k.config().Display.NameRules }

	p := openNames(t, u, func() { u.namePlace(t.Context(), 0) })
	if p.strip.Text() != label.Strip {
		t.Errorf("strip shown %q, want the rule it follows", p.strip.Text())
	}
	pressNames(t, u, p, &p.firstBtns[1])
	pressNames(t, u, p, &p.roomBtns[2])
	got := rules()
	if len(got) != 3 || got[0].Match != friends.Match || got[1].Match != label.Match || got[1].FirstNameOnly != nil {
		t.Fatalf("rules %+v, want the two others as they were and Work's own", got)
	}
	if own := got[2]; own.Match != "tag:Work" || own.Strip != label.Strip || !*own.FirstNameOnly || own.RoomNames == nil || *own.RoomNames {
		t.Errorf("Work's rule %+v, want first names on, room names off, the strip it followed", own)
	}

	// A room of Work's starts from Work's rule.
	p = openNames(t, u, func() { u.nameRoomPeople(t.Context(), "!a") })
	pressNames(t, u, p, &p.roomBtns[1])
	if own := rules()[3]; own.Match != "!a" || !*own.FirstNameOnly || own.Strip != label.Strip || !*own.RoomNames {
		t.Errorf("the room's rule %+v, want Work's with room names on", own)
	}
	pressNames(t, u, p, &p.drop)
	if got := rules(); len(got) != 3 || p.owns(p.rule()) || p.rule().Match != "tag:Work" {
		t.Errorf("rule removed: %+v, following %q; want Work's again", got, p.rule().Match)
	}

	// Another writer's rule, made as this one is written, is kept.
	k.mu.Lock()
	k.before = func(c *config.Config) {
		c.Display.NameRules = append(c.Display.NameRules, config.NameRule{Match: "tag:Family"})
	}
	k.mu.Unlock()
	pressNames(t, u, p, &p.firstBtns[2])
	if got := rules(); len(got) != 5 || got[3].Match != "tag:Family" || got[4].Match != "!a" {
		t.Errorf("rules %+v, want Family's kept beside the room's", got)
	}
}

// One person is picked from the place's people, named there, and unnamed again.
func TestNamesHereNamesOnePerson(t *testing.T) {
	k := &namesKithd{}
	u := namesUI(t, k)
	p := openNames(t, u, func() { u.namePlace(t.Context(), 0) })
	u.mu.Lock()
	u.nameOne(t.Context(), p)
	who := u.prompting
	if want := []string{"Dana Levi · @dana:x", "Bo Lind · @bo:x"}; !slices.Equal(who.choices, want) {
		t.Errorf("offered %q, want %q", who.choices, want)
	}
	who.take(who.choices[0])
	u.prompting.take("Dani")
	u.mu.Unlock()
	settled(t, u, "the name shown", func() bool { return !p.busy && len(p.persons()) == 1 })
	want := config.NameRule{Match: "tag:Work", Sender: "@dana:x", Name: "Dani"}
	if got := k.config().Display.NameRules; len(got) != 1 || got[0] != want {
		t.Errorf("rules %+v, want %+v", got, want)
	}
	drawNames(t, u)
	pressNames(t, u, p, &p.personBtns[0])
	if got := k.config().Display.NameRules; len(got) != 0 {
		t.Errorf("rules %+v after Remove, want none", got)
	}
}

// kithd naming people differently shows at once on what the open room holds, a message
// newer than the read keeping its words.
func TestNamesFollowKithd(t *testing.T) {
	k := &namesKithd{cached: []*v1.Message{{Id: "$1", RoomId: "!a", Sender: "@dana:x", SenderName: "Dana Levi", SenderKnownAs: "Dana Levi", SenderShownAs: "Dana", Body: "old"}}}
	u := namesUI(t, k)
	held := domain.Message{ID: "$1", RoomID: "!a", Sender: "@dana:x", SenderName: "Dana Levi", Body: "edited"}
	quoted := domain.Message{ID: "$0", Sender: "@dana:x", SenderName: "Dana Levi"}
	u.mu.Lock()
	u.timeline.room, u.timeline.msgs = "!a", []domain.Message{held, {ID: "$2", Sender: "@bo:x", SenderName: "Bo Lind"}}
	u.timeline.quotes = map[domain.EventID]*domain.Message{"$0": &quoted, "$asked": nil}
	u.mu.Unlock()
	u.changed(t.Context(), domain.ChangeNames)
	settled(t, u, "the names", func() bool { return sender(u.timeline.msgs[0]) == "Dana" })
	u.mu.Lock()
	defer u.mu.Unlock()
	if m := u.timeline.msgs[0]; m.Body != "edited" || knownAs(m) != "Dana Levi" || sender(quoted) != "Dana" || sender(u.timeline.msgs[1]) != "Bo Lind" {
		t.Errorf("held %+v, quote %q, the other %q", m, sender(quoted), sender(u.timeline.msgs[1]))
	}
}

// ⋮ offers Names here for one room or place, never several, nor the row of every room.
func TestNamesHereIsOfferedForOne(t *testing.T) {
	u := namesUI(t, &namesKithd{})
	offered := func(b *bulk) bool {
		return slices.ContainsFunc(u.bulkActions(b), func(a bulkAction) bool { return a.label == "Names here" })
	}
	for _, tc := range []struct {
		name string
		b    *bulk
		want bool
	}{
		{"a room", &bulk{rooms: map[domain.RoomID]bool{"!a": true}}, true},
		{"two rooms", &bulk{rooms: map[domain.RoomID]bool{"!a": true, "!b": true}}, false},
		{"a place", &bulk{places: true, rows: map[string]bool{"tag:Work": true}}, true},
		{"two places", &bulk{places: true, rows: map[string]bool{"tag:Work": true, "Fam": true}}, false},
		{"every room", &bulk{places: true, rows: map[string]bool{domain.RailFallbackKey: true}}, false},
	} {
		if offered(tc.b) != tc.want {
			t.Errorf("%s: offered %v, want %v", tc.name, !tc.want, tc.want)
		}
	}
}
