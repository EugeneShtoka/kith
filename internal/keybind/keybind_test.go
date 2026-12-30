package keybind

import (
	"slices"
	"strings"
	"testing"

	"github.com/EugeneShtoka/kith/internal/config"
)

// Every [keys] path has a scope: one without would never be checked for a clash.
func TestEveryBindingHasAScope(t *testing.T) {
	t.Parallel()
	for path := range config.DefaultKeys().Bindings {
		if !slices.ContainsFunc(Rows, func(r Row) bool { return r.Path == path }) {
			t.Errorf("%s is in no scope", path)
		}
	}
}

// Set takes keys free in the binding's scope, though another pane has them, and refuses the
// rest with the reason.
func TestSetRefusesAClashWithItsReason(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ path, keys, want, why string }{
		{"timeline.reply", "R", "R", ""},
		{"timeline.reply", " ", "r", ""},
		{"timeline.reply", Unbound, Unbound, ""},
		{"timeline.reply", "e", "", "already bound to"},
		{"timeline.reply", "q x", "", "can never fire"},
		{"timeline.reply", "escape", "", "not a key name"},
		{"timeline.reply", "ctrl+g w", "", "jump.ctrl+g w: already bound to timeline.reply"},
		{"timeline.reply", "ctrl+g d", "", `command "deploy"`},
		{"nav.up", Unbound, "", "must keep a key"},
		{"timeline.nothing", "x", "", "no key binding"},
	} {
		dev := config.Device{Keys: config.DefaultKeys(), UserCommands: []config.Command{{Name: "deploy", Keys: "ctrl+g d"}}}
		dev.Keys.Jump = config.Jumps{{Chord: "ctrl+g w", Target: "space:Work"}}
		err := Set(&dev, tc.path, tc.keys)
		if tc.why != "" {
			if err == nil || !strings.Contains(err.Error(), tc.why) {
				t.Errorf("%s = %q: %v, want %q", tc.path, tc.keys, err, tc.why)
			}
			continue
		}
		if got, _ := dev.Keys.Binding(tc.path); err != nil || got != tc.want {
			t.Errorf("%s = %q: bound %q (%v), want %q", tc.path, tc.keys, got, err, tc.want)
		}
	}
}
