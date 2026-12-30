package domain_test

import (
	"regexp"
	"testing"

	"github.com/EugeneShtoka/kith/internal/domain"
)

func TestNameRulesShapeByTheNarrowestRule(t *testing.T) {
	t.Parallel()

	on, off := true, false
	rules := domain.NameRules{Rules: []domain.NameRule{
		{Match: "tag:Work", FirstNameOnly: &on},
		{Match: "!wa:example.org", Strip: regexp.MustCompile(`\s*\(WA\)$`)},
		{Match: "!plain:example.org", FirstNameOnly: &off},
		{Match: "tag:Work", Sender: "@sveta:example.org", Name: "Sveta"},
	}}
	work := func(room, sender string) domain.Scope {
		return domain.Scope{RoomID: room, Space: "tag:Work", Sender: sender}
	}
	cases := []struct {
		name  string
		rules domain.NameRules
		scope domain.Scope
		in    string
		want  string
	}{
		{"no rule names the room: the name as it is", rules, domain.Scope{RoomID: "!x:example.org", Space: "Friends"}, "Dana Levi", "Dana Levi"},
		{"the global choice where no rule names the room", domain.NameRules{FirstNameOnly: true}, domain.Scope{RoomID: "!x:example.org"}, "Dana Levi", "Dana"},
		{"the space's rule", rules, work("!x:example.org", "@dana:example.org"), "Dana Levi", "Dana"},
		{"a room's rule wins whole over the space's", rules, work("!wa:example.org", "@dana:example.org"), "Dana Levi (WA)", "Dana Levi"},
		{"a room's rule turns the space's first names off", rules, work("!plain:example.org", "@dana:example.org"), "Dana Levi", "Dana Levi"},
		{"one person's fixed name in the space", rules, work("!x:example.org", "@sveta:example.org"), "neke", "Sveta"},
		{"a strip that removes the whole name keeps it", domain.NameRules{Rules: []domain.NameRule{{Match: "!x:example.org", Strip: regexp.MustCompile(`.*`)}}}, domain.Scope{RoomID: "!x:example.org"}, "Dana", "Dana"},
	}
	for _, c := range cases {
		if got := c.rules.Shape(c.scope, c.in); got != c.want {
			t.Errorf("%s: Shape(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

// A rule shapes the label of a room named after its members, and no other; the narrowest
// rule's RoomNames says whether, else the global choice, else yes.
func TestNameRulesShapeRoomLabels(t *testing.T) {
	t.Parallel()

	on, off := true, false
	first := func(rooms *bool) domain.NameRule {
		return domain.NameRule{Match: "space:Work", FirstNameOnly: &on, RoomNames: rooms}
	}
	pair := []string{"Dana", "Dana Levi", "Bo Lind (WA)"}
	wa := regexp.MustCompile(`\s*\(WA\)`)
	for _, c := range []struct {
		name  string
		rules domain.NameRules
		label string
		want  string
	}{
		{"unset everywhere is on", domain.NameRules{Rules: []domain.NameRule{first(nil)}}, "Dana Levi, Bo Lind (WA) and 2 others", "Dana, Bo and 2 others"},
		{"unset follows the global choice", domain.NameRules{RoomNames: &off, Rules: []domain.NameRule{first(nil)}}, "Dana Levi", "Dana Levi"},
		{"the rule's own wins: on", domain.NameRules{RoomNames: &off, Rules: []domain.NameRule{first(&on)}}, "Dana Levi", "Dana"},
		{"the rule's own wins: off", domain.NameRules{RoomNames: &on, Rules: []domain.NameRule{first(&off)}}, "Dana Levi", "Dana Levi"},
		{"what it strips goes too", domain.NameRules{Rules: []domain.NameRule{{Match: "space:Work", Strip: wa}}}, "Dana Levi, Bo Lind (WA)", "Dana Levi, Bo Lind"},
		{"a title keeps its words", domain.NameRules{Rules: []domain.NameRule{first(nil)}}, "Dana Levi's team", "Dana Levi's team"},
	} {
		if got := c.rules.In(domain.Scope{Space: "Work"}).ShapeRoom(c.label, pair); got != c.want {
			t.Errorf("%s: ShapeRoom(%q) = %q, want %q", c.name, c.label, got, c.want)
		}
	}
}
