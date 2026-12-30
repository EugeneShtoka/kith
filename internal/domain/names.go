package domain

import (
	"regexp"
	"slices"
	"strings"
)

// Name rules: how a person's name is shown in one place, global → space → room, each
// rung narrowed by sender, on the scope ladder every setting uses.

// NameRule is one place's way of showing names. The narrowest rule naming a place wins
// whole; a FirstNameOnly or RoomNames it leaves unset follows the global choice.
type NameRule struct {
	// Match is a room ID or a home entry (NamesHome); Sender a person's ID.
	Match  string
	Sender string
	// Name is a fixed name, shown instead of any other; empty shapes the name.
	Name string
	// Strip is removed from the name wherever it matches (a bridge's suffix); nil none.
	Strip         *regexp.Regexp
	FirstNameOnly *bool
	// RoomNames is whether it shapes a room's label too (ShapeRoom); nil is on.
	RoomNames *bool
}

// NameRules is the global choice and the rules that narrow it.
type NameRules struct {
	FirstNameOnly bool
	RoomNames     *bool // nil is on
	Rules         []NameRule
}

// In is the rule in force at scope: the narrowest naming it, else the global choice.
func (r NameRules) In(scope Scope) NameRule {
	var rule NameRule
	if at, ok := Narrowest(Matches(r.Rules, func(n NameRule) Match {
		return Match{Place: n.Match, Sender: n.Sender}
	}), scope); ok {
		rule = r.Rules[at]
	}
	if rule.FirstNameOnly == nil {
		rule.FirstNameOnly = &r.FirstNameOnly
	}
	if rule.RoomNames == nil {
		rule.RoomNames = r.RoomNames
	}
	return rule
}

// Shape is name as scope's rule shows it.
func (r NameRules) Shape(scope Scope, name string) string { return r.In(scope).Shape(name) }

// FirstOnly reports whether the rule keeps first names only.
func (n NameRule) FirstOnly() bool { return n.FirstNameOnly != nil && *n.FirstNameOnly }

// Shape is name as the rule shows it: its fixed name, else name with Strip removed (all
// of it removed keeps name), cut to its first word where FirstOnly.
func (n NameRule) Shape(name string) string {
	if n.Name != "" {
		return n.Name
	}
	if n.Strip != nil {
		if stripped := strings.TrimSpace(n.Strip.ReplaceAllString(name, "")); stripped != "" {
			name = stripped
		}
	}
	if n.FirstOnly() {
		name = FirstName(name)
	}
	return name
}

// ShapesRooms reports whether the rule shapes the labels of rooms named after people.
func (n NameRule) ShapesRooms() bool { return n.RoomNames == nil || *n.RoomNames }

// ShapeRoom is a room's label as the rule shows it: each of members within it shaped, only
// where the rule shapes rooms and the label is all members' names plus list punctuation.
// Longest members match first, so overlapping names are not partially replaced.
func (n NameRule) ShapeRoom(label string, members []string) string {
	if !n.ShapesRooms() {
		return label
	}
	ordered := slices.Clone(members)
	slices.SortStableFunc(ordered, func(a, b string) int { return len(b) - len(a) })
	shaped, residue := label, label
	for _, member := range ordered {
		if member == "" || !strings.Contains(residue, member) {
			continue
		}
		shaped = strings.Replace(shaped, member, n.Shape(member), 1)
		residue = strings.Replace(residue, member, "", 1)
	}
	if peopleNameResidue(residue) != "" {
		return label
	}
	return shaped
}

// peopleNameResidue is what remains after removing member names and list punctuation (",",
// "and", "N others"); non-empty means the name is a title.
func peopleNameResidue(s string) string {
	fields := strings.Fields(strings.ReplaceAll(s, ",", " "))
	kept := make([]string, 0, len(fields))
	for i := 0; i < len(fields); i++ {
		if fields[i] == "and" {
			continue
		}
		// Drop a trailing "N others"/"N other" count from FormatHeroes.
		if isAllDigits(fields[i]) && i+1 < len(fields) &&
			(fields[i+1] == "others" || fields[i+1] == "other") {
			i++
			continue
		}
		kept = append(kept, fields[i])
	}
	return strings.Join(kept, " ")
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
