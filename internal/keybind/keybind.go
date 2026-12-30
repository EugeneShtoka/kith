// Package keybind resolves the device's [keys], jumps, tags and command keys into what each
// key does in each mode, with the clashes among them: the rules every client that edits
// bindings follows.
package keybind

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// Scope is the mode a binding applies in; handlers consult scopes most specific first. They
// are in the order the help lists them.
type Scope int

// Global is live in every mode including text entry, so only keys producing no text
// belong there; Command is every mode where you are not typing.
const (
	Global Scope = iota
	Command
	Nav
	Rail
	Rooms
	Timeline
	Search
	Insert
	Completion
	// Spell owns the keyboard while the correction walk is up.
	Spell
	Emoji
	Picker
	React
	// Player is consulted ahead of the focused pane while a voice note is loaded.
	Player
	Prompt
	Confirm
	Verify
	// Edit edits the text of whichever field takes typing, after its own scope.
	Edit
)

// Map is the bindings resolved. A binding may be a sequence ("gg" or "g g"), stored as steps
// joined by a space.
type Map struct {
	// Binds is the path each sequence is bound to, by scope.
	Binds map[Scope]map[string]string
	// Prefixes maps each incomplete sequence to its owning scopes, so a press waits for its
	// partner only where the binding lives.
	Prefixes map[string]map[Scope]bool
	// Issues are the config problems, reported rather than fatal.
	Issues []string
	// Labels is each path's keys in resolution order.
	Labels map[Scope]map[string][]string
	// Jumps, TagKeys and Scripts are sequences bound to a place ([keys.jump]), a tag
	// ([keys.tag], by name) or a user command.
	Jumps   map[string]domain.JumpTarget
	TagKeys map[string]string
	Scripts map[string]string
}

// Unbound deliberately leaves an action keyless (empty means "unset" to FillDefaults).
const Unbound = "-"

// WithScripts returns k with user-command bindings added, k untouched: Model copies share k's
// maps, which bindScripts writes into.
func (k Map) WithScripts(scripts []config.Command) Map {
	k.Issues = slices.Clone(k.Issues)
	k.Scripts = maps.Clone(k.Scripts)
	prefixes := make(map[string]map[Scope]bool, len(k.Prefixes))
	for seq, scopes := range k.Prefixes {
		prefixes[seq] = maps.Clone(scopes)
	}
	k.Prefixes = prefixes
	k.bindScripts(scripts)
	return k
}

// For builds the whole keymap: the action table, then [keys.jump] and user-command
// bindings, refused where they collide with the table.
func For(dev config.Device) Map {
	km := New(dev.Keys)
	km.bindScripts(dev.UserCommands)
	return km
}

// New builds the action keymap. Problems become issues, never fatal; an action whose
// keys are all taken falls back to its built-in binding.
func New(keys config.Keys) Map {
	km := Map{
		Binds:    map[Scope]map[string]string{},
		Prefixes: map[string]map[Scope]bool{},
		Labels:   map[Scope]map[string][]string{},
	}
	defaults := config.DefaultKeys()
	for _, row := range Rows {
		if strings.TrimSpace(row.keys(keys)) == Unbound {
			continue // deliberately given no key
		}
		wanted := config.SplitKeys(row.keys(keys))
		usable := make([]string, 0, len(wanted))
		for _, key := range wanted {
			if !config.SequenceValid(key) {
				km.Issues = append(km.Issues,
					fmt.Sprintf("%s: %q is not a key name the terminal reports; ignored", row.Path, key))
				continue
			}
			usable = append(usable, key)
		}
		for _, key := range usable {
			if why := km.prefixShadow(row.Scope, key); why != "" {
				km.Issues = append(km.Issues, row.Path+": "+why)
			}
		}
		bound, clashes := km.bindAll(row.Scope, row.Path, usable)
		for _, key := range clashes {
			km.Issues = append(km.Issues, km.clash(row.Scope, row.Path, key))
		}
		if bound > 0 {
			continue
		}
		fallback := row.keys(defaults)
		if n, _ := km.bindAll(row.Scope, row.Path, config.SplitKeys(fallback)); n > 0 {
			km.Issues = append(km.Issues,
				fmt.Sprintf("%s: nothing left to bind, fell back to %q", row.Path, fallback))
		} else if !isEssential(row.Scope, row.Path) { // keepEssentials reports those
			km.Issues = append(km.Issues, row.Path+": no key left to bind it to")
		}
	}

	km.keepEssentials(defaults)
	km.bindJumps(keys.Jump.Map())
	km.bindTagKeys(keys.Tag.Map())
	return km
}

// keepEssentials gives each keyless essential action its defaults back. A default another
// action holds is taken from it (essential outranks ordinary), and that action falls back to
// its own default. Both are reported.
func (k *Map) keepEssentials(defaults config.Keys) {
	for _, e := range essential {
		if len(k.Labels[e.Scope][e.Path]) > 0 {
			continue
		}
		def, _ := defaults.Binding(e.Path)
		if n, _ := k.bindAll(e.Scope, e.Path, config.SplitKeys(def)); n > 0 {
			k.Issues = append(k.Issues, fmt.Sprintf(
				"%s: must keep a key, so no keymap can lock you out; using its default %q", e.Path, def))
			continue
		}
		key := config.SplitKeys(def)[0]
		holder := k.Binds[e.Scope][key]
		k.unbindKey(e.Scope, key, holder)
		k.bind(e.Scope, key, e.Path)
		k.Issues = append(k.Issues, fmt.Sprintf("%s: %q goes back to %s, which must keep a key",
			holder, key, e.Path))
		if len(k.Labels[e.Scope][holder]) == 0 {
			fallback, _ := defaults.Binding(holder)
			if n, _ := k.bindAll(e.Scope, holder, config.SplitKeys(fallback)); n > 0 {
				k.Issues = append(k.Issues, fmt.Sprintf("%s: fell back to %q", holder, fallback))
			}
		}
	}
}

// isEssential reports whether path must keep a key in scope s.
func isEssential(s Scope, path string) bool {
	return slices.Contains(essential, Row{s, path})
}

// unbindKey takes key off path in scope s.
func (k *Map) unbindKey(s Scope, key, path string) {
	delete(k.Binds[s], key)
	k.Labels[s][path] = slices.DeleteFunc(slices.Clone(k.Labels[s][path]), func(l string) bool { return l == key })
}

// bindJumps records sequences bound to places. A bad entry costs only that key; a sequence an
// action holds is refused (unbind the action with "-" to free it).
func (k *Map) bindJumps(jumps map[string]string) {
	if len(jumps) == 0 {
		return
	}
	k.Jumps = make(map[string]domain.JumpTarget, len(jumps))
	for _, binding := range slices.Sorted(maps.Keys(jumps)) {
		seq := config.NormalizeSequence(strings.TrimSpace(binding))
		target, ok := domain.ParseJump(jumps[binding])
		switch {
		case !config.SequenceValid(seq):
			k.Issues = append(k.Issues,
				fmt.Sprintf("jump.%s: %q is not a key name the terminal reports; ignored", binding, binding))
		case !ok:
			k.Issues = append(k.Issues, fmt.Sprintf(
				"jump.%s: %q is not a place — write one of %s followed by a name",
				binding, jumps[binding], strings.Join(domain.JumpKinds(), ", ")))
		case k.JumpConflict(seq) != "":
			k.Issues = append(k.Issues,
				fmt.Sprintf("jump.%s: %s — unbind it with \"-\" first", binding, k.JumpConflict(seq)))
		default:
			k.Jumps[seq] = target
			k.claimPrefixes(Global, seq)
		}
	}
}

// bindTagKeys records sequences bound to tags, under bindJumps' rules. Whether the tag
// exists is asked when the key is pressed: tags change without a new keymap.
func (k *Map) bindTagKeys(tags map[string]string) {
	for _, binding := range slices.Sorted(maps.Keys(tags)) {
		seq := config.NormalizeSequence(strings.TrimSpace(binding))
		switch {
		case !config.SequenceValid(seq):
			k.Issues = append(k.Issues,
				fmt.Sprintf("tag %q: %q is not a key name the terminal reports; ignored", tags[binding], binding))
		case k.JumpConflict(seq) != "":
			k.Issues = append(k.Issues,
				fmt.Sprintf("tag %q: %s — unbind it with \"-\" first", tags[binding], k.JumpConflict(seq)))
		default:
			if k.TagKeys == nil {
				k.TagKeys = map[string]string{}
			}
			k.TagKeys[seq] = strings.TrimSpace(tags[binding])
			k.claimPrefixes(Global, seq)
		}
	}
}

// bindScripts records sequences bound to user commands, under bindJumps' rules; two commands
// on one sequence are refused rather than resolved by file order.
func (k *Map) bindScripts(scripts []config.Command) {
	for _, script := range scripts {
		name := strings.TrimPrefix(strings.TrimSpace(script.Name), "/")
		for _, seq := range config.SplitKeys(script.Keys) {
			switch {
			case !config.SequenceValid(seq):
				k.Issues = append(k.Issues, fmt.Sprintf(
					"command %q: %q is not a key name the terminal reports; ignored", name, seq))
			case k.Scripts[seq] != "":
				k.Issues = append(k.Issues, fmt.Sprintf(
					"command %q: %q already runs /%s", name, SpellSequence(seq), k.Scripts[seq]))
			case k.JumpConflict(seq) != "":
				k.Issues = append(k.Issues, fmt.Sprintf(
					"command %q: %s — unbind it with \"-\" first", name, k.JumpConflict(seq)))
			default:
				if k.Scripts == nil {
					k.Scripts = map[string]string{}
				}
				k.Scripts[seq] = name
				k.claimPrefixes(Global, seq)
			}
		}
	}
}

// prefixShadow says why a multi-step binding can never fire (a shorter prefix is already
// complete in a scope resolved beside it), or "".
func (k Map) prefixShadow(owner Scope, seq string) string {
	steps := strings.Split(seq, " ")
	if len(steps) < 2 {
		return ""
	}
	// Only scopes resolved beside this one can shadow it: `s` in the timeline must not block
	// `s u` in the room list.
	against := append([]Scope{owner}, sharedScopes...)
	for i := 1; i < len(steps); i++ {
		prefix := strings.Join(steps[:i], " ")
		for _, s := range against {
			if path, ok := k.Binds[s][prefix]; ok {
				return fmt.Sprintf("%q can never fire: %q already means %s on its own",
					SpellSequence(seq), SpellSequence(prefix), path)
			}
		}
	}
	return ""
}

// claimPrefixes records a sequence's incomplete forms against the owning scope.
func (k *Map) claimPrefixes(s Scope, seq string) {
	steps := strings.Split(seq, " ")
	for i := 1; i < len(steps); i++ {
		prefix := strings.Join(steps[:i], " ")
		if k.Prefixes[prefix] == nil {
			k.Prefixes[prefix] = map[Scope]bool{}
		}
		k.Prefixes[prefix][s] = true
	}
}

// sharedScopes are consulted alongside whichever pane has focus.
var sharedScopes = []Scope{Global, Nav, Command, Player}

// JumpConflict says why seq cannot be bound to a place, or "": it is an action's key, starts a
// longer binding, or extends a complete one. Rebinding another place is not a conflict.
func (k Map) JumpConflict(seq string) string {
	if path, ok := k.boundTo(seq); ok {
		return "already bound to " + path
	}
	if _, ok := k.Jumps[seq]; ok {
		return "already a jump ([keys.jump])"
	}
	if tag, ok := k.TagKeys[seq]; ok {
		return "already puts rooms in " + tag + " ([keys.tag])"
	}
	if len(k.Prefixes[seq]) > 0 {
		return "the start of a longer binding — that one would become unreachable"
	}
	steps := strings.Split(seq, " ")
	for i := 1; i < len(steps); i++ {
		prefix := strings.Join(steps[:i], " ")
		if path, ok := k.boundTo(prefix); ok {
			return fmt.Sprintf("%q already means %s on its own, so the rest of the sequence would never arrive",
				SpellSequence(prefix), path)
		}
	}
	return ""
}

// boundTo is the path a sequence is bound to, walking scopes in help order so a collision is
// always reported against the same binding.
func (k Map) boundTo(seq string) (string, bool) {
	for s := Global; s <= Edit; s++ {
		if path, ok := k.Binds[s][seq]; ok {
			return path, true
		}
	}
	return "", false
}

// clash explains why key could not be bound to want, naming what holds it.
func (k Map) clash(s Scope, want, key string) string {
	holder := k.Binds[s][key]
	return fmt.Sprintf("%s: %q is already bound to %s in this mode", want, key, holder)
}

// bindAll binds every key it can to path, returning how many landed and which clashed.
func (k *Map) bindAll(s Scope, path string, keys []string) (bound int, clashes []string) {
	for _, key := range keys {
		if held, taken := k.Binds[s][key]; taken && held != path {
			clashes = append(clashes, key)
			continue
		}
		k.bind(s, key, path)
		bound++
	}
	return bound, clashes
}

// claim records key → path (and its prefixes) without labeling it for help.
func (k *Map) claim(s Scope, key, path string) {
	if k.Binds[s] == nil {
		k.Binds[s] = map[string]string{}
		k.Labels[s] = map[string][]string{}
	}
	k.Binds[s][key] = path
	k.claimPrefixes(s, key)
}

// bind records key → path and lists the key under path in the help overlay.
func (k *Map) bind(s Scope, key, path string) {
	k.claim(s, key, path)
	if !slices.Contains(k.Labels[s][path], key) {
		k.Labels[s][path] = append(k.Labels[s][path], key)
	}
}

// SpellSequence renders "g g" as "gg"; a named or modified step keeps its spaces.
func SpellSequence(key string) string {
	steps := strings.Split(key, " ")
	if len(steps) < 2 {
		return key
	}
	for _, step := range steps {
		if len([]rune(step)) != 1 {
			return key
		}
	}
	return strings.Join(steps, "")
}

// Set writes the binding at path ("" restores its default, Unbound binds nothing), refusing
// one that adds a problem (a clash, a shadowed sequence, a key the terminal never reports)
// with its reason. dev's bindings are changed even when refused.
func Set(dev *config.Device, path, value string) error {
	before := For(*dev).Issues
	if err := dev.Keys.SetBinding(path, value); err != nil {
		return err //nolint:wrapcheck // config says what is wrong
	}
	var added []string
	for _, issue := range For(*dev).Issues {
		if !slices.Contains(before, issue) {
			added = append(added, issue)
		}
	}
	if len(added) > 0 {
		return errors.New(strings.Join(added, "; "))
	}
	return nil
}
