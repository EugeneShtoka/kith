package setup

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/notify"
)

// PlaceEntries refuses place entries that declare no kind, plus the naming checks.
func PlaceEntries(cfg config.Config) error {
	if err := naming(cfg); err != nil {
		return err
	}
	lists := map[string][]string{
		"codes.include":      cfg.Codes.Include,
		"codes.exclude":      cfg.Codes.Exclude,
		"agent.read.rooms":   cfg.Agent.Read.Rooms,
		"agent.read.except":  cfg.Agent.Read.Except,
		"agent.write.rooms":  cfg.Agent.Write.Rooms,
		"agent.write.except": cfg.Agent.Write.Except,
		"agent.write.send":   cfg.Agent.Write.Send,
		"send.rooms":         cfg.Send.Rooms,
		"assist.rooms":       cfg.Assist.Rooms,
		"assist.except":      cfg.Assist.Except,
	}
	for i := range cfg.Display.Tracked.Rules {
		lists[fmt.Sprintf("tracked.rule[%d].in", i)] = cfg.Display.Tracked.Rules[i].In
		lists[fmt.Sprintf("tracked.rule[%d].except", i)] = cfg.Display.Tracked.Rules[i].Except
	}
	for i := range cfg.Filters {
		lists[fmt.Sprintf("filter[%d].in", i)] = cfg.Filters[i].In
	}
	// An empty notification match is the account-wide rule, not a mistyped place.
	for i := range cfg.Notifications.Rules {
		if match := cfg.Notifications.Rules[i].Match; match != "" {
			lists[fmt.Sprintf("notifications.rule[%d].match", i)] = []string{match}
		}
	}
	for i, h := range cfg.Agent.Write.Hours {
		if h.Match != "" {
			lists[fmt.Sprintf("agent.write.hours[%d].match", i)] = []string{h.Match}
		}
	}
	if err := placeLists(lists); err != nil {
		return err
	}
	return homeEntries(cfg)
}

// devicePlaceEntries is PlaceEntries for a device's lists of places.
func devicePlaceEntries(dev config.Device) error {
	if err := dev.Keys.Jump.Validate(); err != nil {
		return fmt.Errorf("setup: %w", err)
	}
	d := dev.Display
	lists := map[string][]string{
		"display.direction.rtl": d.Direction.RTL,
		"display.direction.ltr": d.Direction.LTR,
	}
	for i := range dev.UserCommands {
		lists[fmt.Sprintf("command[%d].in", i)] = dev.UserCommands[i].In
	}
	if err := placeLists(lists); err != nil {
		return err
	}
	for _, entry := range d.Direction.RTL {
		if slices.Contains(d.Direction.LTR, entry) {
			return fmt.Errorf("setup: display.direction: %q is in both rtl and ltr", entry)
		}
	}
	return checkLists(deviceRuleLists(dev))
}

// placeLists refuses an entry of the place vocabulary that declares no kind. One naming
// a tag that does not exist is an empty tag, not an error (DanglingTags warns of it).
func placeLists(lists map[string][]string) error {
	for what, entries := range lists {
		if err := domain.ValidateEntries(what, entries); err != nil {
			return fmt.Errorf("setup: %w", err)
		}
	}
	return nil
}

// What a list naming rail rows may hold besides space:, tag: and place: entries.
const (
	homePrefixes  = "space:, tag:, place:"
	railWords     = "* or -"
	ruleWords     = "a room ID"
	filingPrefix  = "space:, place:"
	filingWords   = "a space's ID"
	jumpPrefixes  = "room:, space:, tag:, place:"
	railSeparator = "-"
)

// placeList is one setting's entries and the forms it takes.
type placeList struct {
	what, prefixes, words string
	entries               []string
	ok                    func(string) bool
}

// homeEntries refuses an entry naming rail rows without a prefix: a bare name could be
// a space, a tag or a row's label.
func homeEntries(cfg config.Config) error {
	return checkLists(slices.Concat(railLists(cfg.Display), ruleLists(cfg)))
}

func isHomeEntry(entry string) bool { _, _, ok := domain.ParseHomeEntry(entry); return ok }

// isIDEntry reports a room or event ID: complete on its own.
func isIDEntry(entry string) bool {
	entry = strings.TrimSpace(entry)
	return domain.IsRoomID(entry) || domain.IsMatrixEventID(entry)
}

// railLists are the lists of rail rows: priority and the rail's own.
func railLists(d config.Display) []placeList {
	return slices.Concat(
		[]placeList{{"display.priority", homePrefixes, "", d.Priority, isHomeEntry}},
		railRows("display.rail", d.Rail),
	)
}

// railRows are a rail's own lists, named under what ([display.rail], or a profile's).
func railRows(what string, r config.Rail) []placeList {
	return []placeList{
		{what + ".order", homePrefixes, railWords, r.Order, func(e string) bool {
			e = strings.TrimSpace(e)
			return isHomeEntry(e) || e == "*" || (e != "" && strings.Trim(e, railSeparator) == "")
		}},
		{what + ".hidden", homePrefixes, "", r.Hidden, isHomeEntry},
		{what + ".hide_when_empty", homePrefixes, "", r.HideWhenEmpty, isHomeEntry},
	}
}

// checkLists refuses an entry a list does not take.
func checkLists(lists []placeList) error {
	for _, l := range lists {
		for _, entry := range l.entries {
			if !l.ok(entry) {
				return fmt.Errorf("setup: %w", domain.NeedsPrefix(l.what, entry, l.prefixes, l.words))
			}
		}
	}
	return nil
}

// ruleLists are the one-entry settings of rules and jumps. An empty match is a
// sender-only rule (or none), an empty group RoomList's to refuse.
func ruleLists(cfg config.Config) []placeList {
	d := cfg.Display
	var out []placeList
	add := func(what, prefixes, words, entry string, ok func(string) bool) {
		if strings.TrimSpace(entry) != "" {
			out = append(out, placeList{what, prefixes, words, []string{entry}, ok})
		}
	}
	for i, r := range d.SpaceRules {
		add(fmt.Sprintf("display.space_rule[%d].space", i), homePrefixes, "", r.Space, isHomeEntry)
	}
	for i, r := range d.NameRules {
		add(fmt.Sprintf("display.name_rule[%d].match", i), homePrefixes, ruleWords, r.Match, func(e string) bool {
			return isHomeEntry(e) || domain.IsRoomID(strings.TrimSpace(e))
		})
	}
	return out
}

// deviceRuleLists are ruleLists' device half, with the filing spaces: its rules'
// places and its jumps' targets.
func deviceRuleLists(dev config.Device) []placeList {
	d := dev.Display
	out := []placeList{{"display.filing_spaces", filingPrefix, filingWords, d.FilingSpaces, func(e string) bool {
		_, isTag := domain.TagOf(e)
		return isIDEntry(e) || (isHomeEntry(e) && !isTag)
	}}}
	add := func(what, prefixes, words, entry string, ok func(string) bool) {
		if strings.TrimSpace(entry) != "" {
			out = append(out, placeList{what, prefixes, words, []string{entry}, ok})
		}
	}
	match := func(e string) bool { return isHomeEntry(e) || isIDEntry(e) }
	for i, r := range d.Rooms.Rules {
		add(fmt.Sprintf("display.rooms.rule[%d].group", i), homePrefixes, "", r.Group, isHomeEntry)
	}
	for i, r := range d.ReadRules {
		add(fmt.Sprintf("display.read_rule[%d].match", i), homePrefixes, ruleWords, r.Match, match)
	}
	for i, r := range d.Threads.Rules {
		add(fmt.Sprintf("display.threads.rule[%d].match", i), homePrefixes, ruleWords, r.Match, match)
	}
	for i := range d.Media.Rules {
		add(fmt.Sprintf("display.media.rule[%d].match", i), homePrefixes, ruleWords, d.Media.Rules[i].Match, match)
	}
	for _, j := range dev.Keys.Jump {
		add(fmt.Sprintf("keys.jump %q", j.Chord), jumpPrefixes, "", j.Target, domain.HasJumpPrefix)
	}
	return out
}

// DanglingTags names each setting, in either file, that names a tag the bridge does not
// have ("display.direction.rtl: tag:Work names no [[tag]]"). Such an entry matches no
// room, as an empty tag's would, so it is warned of, never refused. Every string
// setting is read, so a list added later is covered too.
func DanglingTags(s config.Settings) []string {
	var out []string
	named := func(path, entry string) {
		body, _ := notTerm(entry)
		name, ok := domain.TagOf(body)
		if ok && name != "" && !slices.ContainsFunc(s.Bridge.Tags, func(t config.Tag) bool { return sameTag(t.Name, name) }) {
			out = append(out, fmt.Sprintf("%s: %s names no [[tag]]", path, strings.TrimSpace(entry)))
		}
	}
	eachString(reflect.ValueOf(s.Bridge), "", named)
	eachString(reflect.ValueOf(s.Device), "", named)
	return out
}

// eachString calls f with every string reachable from v and its TOML path: a table's
// keys by their names, an array of tables' by index.
func eachString(v reflect.Value, path string, f func(path, s string)) {
	switch v.Kind() {
	case reflect.String:
		f(path, v.String())
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			eachString(v.Elem(), path, f)
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			if v.Index(i).Kind() == reflect.String {
				eachString(v.Index(i), path, f)
			} else {
				eachString(v.Index(i), fmt.Sprintf("%s[%d]", path, i), f)
			}
		}
	case reflect.Map:
		keys := v.MapKeys()
		slices.SortFunc(keys, func(a, b reflect.Value) int { return strings.Compare(a.String(), b.String()) })
		for _, key := range keys {
			eachString(v.MapIndex(key), tomlPath(path, key.String()), f)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			field := v.Type().Field(i)
			name, _, _ := strings.Cut(field.Tag.Get("toml"), ",")
			if !field.IsExported() || name == "-" {
				continue
			}
			if name == "" {
				name = strings.ToLower(field.Name)
			}
			eachString(v.Field(i), tomlPath(path, name), f)
		}
	default:
	}
}

// tomlPath is key under the table at path ("" the top).
func tomlPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// HomeNamer reports, for one home (a space's name, or tag:<name>), whether a home entry
// names it, given the label its rail row shows under the display's renames.
func HomeNamer(d config.Display, home string) func(entry string) bool {
	label := ""
	if _, isTag := domain.TagOf(home); !isTag {
		label = d.SpaceLabels()[strings.TrimSpace(home)]
	}
	return func(entry string) bool { return domain.NamesHome(entry, home, label) }
}

// NameRules builds [display] first_name_only and its [[display.name_rule]]s, refusing
// a strip that is no regular expression and a fixed name for no one in particular.
func NameRules(d config.Display) (domain.NameRules, error) {
	out := domain.NameRules{FirstNameOnly: d.FirstNameOnly, RoomNames: d.RoomNameRules, Rules: make([]domain.NameRule, 0, len(d.NameRules))}
	for i, r := range d.NameRules {
		rule := domain.NameRule{Match: r.Match, Sender: r.Sender, Name: r.Name, FirstNameOnly: r.FirstNameOnly, RoomNames: r.RoomNames}
		if r.Name != "" && strings.TrimSpace(r.Sender) == "" {
			return domain.NameRules{}, fmt.Errorf("display.name_rule[%d]: a name needs the sender it is for", i)
		}
		if r.Strip != "" {
			re, err := regexp.Compile(r.Strip)
			if err != nil {
				return domain.NameRules{}, fmt.Errorf("display.name_rule[%d].strip: %w", i, err)
			}
			rule.Strip = re
		}
		out.Rules = append(out.Rules, rule)
	}
	return out, nil
}

// Place adapts the client's place vocabulary to the ranking notify does.
type Place struct{ Room domain.RoomFacts }

// Reach reports how broadly an entry reaches into this room.
func (p Place) Reach(entry string) notify.Breadth {
	kind, ok := p.Room.Match(entry)
	if !ok {
		return notify.NoPlace
	}
	switch kind {
	case domain.EntryRoom:
		return notify.OneRoom
	case domain.EntryClass:
		return notify.ClassOfRooms
	case domain.EntryInvalid:
		return notify.NoPlace
	default:
		return notify.NoPlace
	}
}

// TrackedRules is the `rule` blocks plus bare `words` as one rule that admits
// everywhere.
func TrackedRules(cfg config.Tracked) []domain.TrackedRule {
	out := make([]domain.TrackedRule, 0, len(cfg.Rules)+1)
	if len(cfg.Words) > 0 {
		out = append(out, domain.TrackedRule{Words: cfg.Words})
	}
	for _, rule := range cfg.Rules {
		out = append(out, domain.TrackedRule{
			Words:  rule.Words,
			Where:  domain.PlaceFilter{Include: rule.In, Exclude: rule.Except},
			From:   rule.From,
			Notify: rule.Notify,
		})
	}
	return out
}

// naming checks that name targets declare a kind.
func naming(cfg config.Config) error {
	return NameTargets(cfg.Display)
}
