//go:build gio

package main

import (
	"image"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gioui.org/app"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// settingsUI is a window whose device file holds device, the settings page open on it.
func settingsUI(t *testing.T, device string) *ui {
	t.Helper()
	path := filepath.Join(t.TempDir(), "device.toml")
	if err := os.WriteFile(path, []byte(device), 0o600); err != nil {
		t.Fatal(err)
	}
	u := &ui{w: new(app.Window), devicePath: path, th: material.NewTheme(), pal: themeOf(config.Config{}, config.Device{})}
	u.mu.Lock()
	u.openSettings()
	u.mu.Unlock()
	if !u.settings.loaded {
		t.Fatal(u.settings.note)
	}
	return u
}

// meanwhile is another writer's change to the device file, after the page read it.
func meanwhile(t *testing.T, u *ui, change func(*config.Device)) {
	t.Helper()
	_, at, err := config.ReadDevice(u.devicePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = config.UpdateDeviceAt(u.devicePath, at, func(d config.Device) (config.Device, error) {
		change(&d)
		return d, nil
	}); err != nil {
		t.Fatal(err)
	}
}

// change makes the page's change of key to now and waits until it is written.
func change(t *testing.T, u *ui, key string, now any) {
	t.Helper()
	u.mu.Lock()
	u.changeSetting(key, now)
	p := u.settings
	u.mu.Unlock()
	settled(t, u, "the change written", func() bool { return !p.busy })
}

// onFile is the device file as it is now.
func onFile(t *testing.T, u *ui) config.Device {
	t.Helper()
	d, _, err := config.ReadDevice(u.devicePath)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// A change is written over the file as the page read it. Another writer's change since,
// to another setting, is kept and the change written onto it; one to the same setting is
// kept and the page's is not written (it says so); one that made the same change leaves
// nothing to write; one that spells the same value otherwise is no change. The window
// draws by what is written.
func TestASettingIsWrittenOverTheFileAsShownAndKeepsAnotherWriters(t *testing.T) {
	const device = "[display]\nsend_typing = true\n\n[display.emoji]\nset = \"curated\"\n"
	for _, tc := range []struct {
		label  string
		other  func(*config.Device)
		set    string // what the file holds after
		typing bool
		kept   bool
	}{
		{"alone", nil, "standard", true, false},
		{"another setting changed meanwhile", func(d *config.Device) { d.Display.SendTyping = new(false) }, "standard", false, false},
		{"the same change made meanwhile", func(d *config.Device) { d.Display.Emoji.Set = "standard" }, "standard", true, false},
		{"the same setting changed otherwise meanwhile", func(d *config.Device) { d.Display.Emoji.Set = "complete" }, "complete", true, true},
		{"the same setting spelled otherwise meanwhile", func(d *config.Device) {
			d.Display.Emoji.Set, d.Display.SendTyping = " Curated", new(false)
		}, "standard", false, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			u := settingsUI(t, device)
			if tc.other != nil {
				meanwhile(t, u, tc.other)
			}
			change(t, u, "emoji_set", "standard")
			got := onFile(t, u)
			u.mu.Lock()
			defer u.mu.Unlock()
			p := u.settings
			if got.Display.Emoji.Set != tc.set || got.Display.SendsTyping() != tc.typing || (p.note != "") != tc.kept {
				t.Fatalf("file: set %q typing %v; note %q", got.Display.Emoji.Set, got.Display.SendsTyping(), p.note)
			}
			if shown := deviceSettings["emoji_set"].get(p.read); shown != tc.set {
				t.Fatalf("the page shows %v, the file holds %q", shown, tc.set)
			}
			if tc.other == nil && u.display.Emoji.Set != tc.set {
				t.Fatalf("the window draws with set %q", u.display.Emoji.Set)
			}
		})
	}
}

// A list changed is the list as the page showed it with the one change: another
// writer's change to that list meanwhile is kept, a rule's own delay (which the page does
// not show) is kept with it.
func TestAListIsChangedAsShown(t *testing.T) {
	const device = "[[display.read_rule]]\nmatch = \"tag:work\"\nsend = false\ndelay = 30\n\n[[display.read_rule]]\nmatch = \"tag:home\"\n"
	u := settingsUI(t, device)
	u.mu.Lock()
	rules := append([]config.ReadRule(nil), u.settings.read.Display.ReadRules...)
	u.mu.Unlock()
	rules[0].Send = new(true)
	change(t, u, "read_rules", rules)
	got := onFile(t, u).Display.ReadRules
	if len(got) != 2 || got[0].Send == nil || !*got[0].Send || got[0].Delay == nil || *got[0].Delay != 30 {
		t.Fatalf("rules %+v", got)
	}

	meanwhile(t, u, func(d *config.Device) { d.Display.ReadRules = d.Display.ReadRules[:1] })
	change(t, u, "read_rules", rules[1:])
	if got = onFile(t, u).Display.ReadRules; len(got) != 1 || got[0].Match != "tag:work" {
		t.Fatalf("another writer's rules were not kept: %+v", got)
	}
	u.mu.Lock()
	if u.settings.note == "" {
		u.mu.Unlock()
		t.Fatal("the page did not say the rules were changed elsewhere")
	}
	u.mu.Unlock()

	// A rule the TUI would not read is refused, and the file left as it was.
	change(t, u, "read_rules", append(onFile(t, u).Display.ReadRules, config.ReadRule{Match: "!c:x"}))
	if got = onFile(t, u).Display.ReadRules; len(got) != 1 {
		t.Fatalf("a bare room ID was written: %+v", got)
	}
	u.mu.Lock()
	if u.settings.note == "" {
		u.mu.Unlock()
		t.Fatal("the page did not say the rule was refused")
	}
	u.mu.Unlock()

	// A list emptied is none: the next change of it, after another writer's elsewhere,
	// is not taken for theirs.
	change(t, u, "reactions_static", []string{"👍"})
	change(t, u, "reactions_static", []string{})
	meanwhile(t, u, func(d *config.Device) { d.Display.SendTyping = new(false) })
	change(t, u, "reactions_static", []string{"🎉"})
	if got := onFile(t, u).Display.Reactions.Static; len(got) != 1 || got[0] != "🎉" {
		t.Fatalf("palette %v", got)
	}
}

// drawSettings lays the page out once, as a frame does.
func drawSettings(t *testing.T, u *ui) {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	var r input.Router
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(1200, 4000)), Source: r.Source()}
	if u.settings != nil {
		u.layoutSettings(t.Context(), gtx)
	}
}

// The page's rows change what they show: a flag's row turns it, a word's choice picks
// it, a shortcode typed is added, a palette emoji removed; Done closes the page.
func TestThePagesRowsChangeTheirSettings(t *testing.T) {
	u := settingsUI(t, "[display.reactions]\nstatic = [\"👍\", \"🎉\"]\n")
	drawSettings(t, u)
	p := u.settings
	click := func(what string, btn func() *widget.Clickable) {
		t.Helper()
		u.mu.Lock()
		btn().Click()
		u.mu.Unlock()
		drawSettings(t, u)
		settled(t, u, what, func() bool { return !p.busy })
		drawSettings(t, u)
	}
	click("send_typing turned", func() *widget.Clickable { return &p.btns["send_typing"][0] })
	click("autocorrect picked", func() *widget.Clickable { return &p.btns["autocorrect"][2] })
	u.mu.Lock()
	p.code.SetText(":shrug:")
	p.glyph.SetText("🤷")
	u.mu.Unlock()
	click("a shortcode added", func() *widget.Clickable { return &p.addCode })
	click("a palette emoji removed", func() *widget.Clickable { return &p.paletteDrop[0] })
	got := onFile(t, u)
	if got.Display.SendsTyping() || got.Spell.Autocorrect != config.AutocorrectRare ||
		got.Display.Emoji.Extra["shrug"] != "🤷" || len(got.Display.Reactions.Static) != 1 || got.Display.Reactions.Static[0] != "🎉" {
		t.Fatalf("typing %v, autocorrect %q, extra %v, palette %v", got.Display.SendsTyping(), got.Spell.Autocorrect, got.Display.Emoji.Extra, got.Display.Reactions.Static)
	}
	u.mu.Lock()
	p.done.Click()
	u.mu.Unlock()
	drawSettings(t, u)
	if u.settings != nil {
		t.Fatal("Done did not close the page")
	}
}

// Settings names the window's profile, with several, and its button opens the picker.
func TestSettingsOpensTheProfilePicker(t *testing.T) {
	u := settingsUI(t, "")
	drawSettings(t, u)
	if rows := u.profileRows(); rows != nil {
		t.Fatalf("%d profile rows with no choice of one", len(rows))
	}
	u.profiles = profileMenu{names: []string{"Home", "Work"}, current: "Home"}
	var r input.Router
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(1200, 20000)), Source: r.Source()}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.layoutSettings(t.Context(), gtx)
	r.Frame(gtx.Ops)
	if !slices.ContainsFunc(r.AppendSemantics(nil), func(n input.SemanticNode) bool { return n.Desc.Label == "Home" }) {
		t.Fatal("the page does not name the profile")
	}
	u.profiles.open.Click()
	u.layoutSettings(t.Context(), gtx)
	if !u.profiles.picking {
		t.Fatal("the profile's button did not open the picker")
	}
}

// Notifications turns device.toml's notifications.enabled, which kith-notify and the
// phone go by, and keeps the rest of [notifications]; the window follows.
func TestTheNotificationsSwitchTurnsNotificationsEnabled(t *testing.T) {
	u := settingsUI(t, "[notifications]\ncommand = \"notify-send hi\"\n")
	for _, on := range []bool{true, false} {
		change(t, u, "notifications", on)
		if got := onFile(t, u).Notifications; got.Enabled != on || got.Command != "notify-send hi" {
			t.Errorf("turned %v: the file holds %+v", on, got)
		}
		u.mu.Lock()
		drawn := u.device.Notifications.Enabled
		u.mu.Unlock()
		if drawn != on {
			t.Errorf("turned %v: the window goes by %v", on, drawn)
		}
	}
}

// labelsAt draws the page width wide and returns where each text on it starts, by text.
func labelsAt(t *testing.T, u *ui, width int) map[string][]int {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	var r input.Router
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(width, 20000)), Source: r.Source()}
	u.layoutSettings(t.Context(), gtx)
	r.Frame(gtx.Ops)
	at := map[string][]int{}
	nodes := r.AppendSemantics(nil)
	for i := range nodes {
		if d := &nodes[i].Desc; d.Label != "" {
			at[d.Label] = append(at[d.Label], d.Bounds.Min.X)
		}
	}
	return at
}

// On a wide window a category's controls start at one x, just after its widest label,
// whatever the window's width; a narrower category's start at their own.
func TestAWideWindowsControlsLineUpBesideTheirLabels(t *testing.T) {
	u := settingsUI(t, `
[display]
skin_tone = "medium"
[display.emoji]
set = "standard"
extra = { shrug = "🤷", a_much_longer_shortcode_than_that = "🎉" }
[[display.read_rule]]
match = "tag:Work"
send = true
[[display.read_rule]]
match = "space:Family and everyone they know"
`)
	u.rail.rows = []domain.RailRow{{Key: "A", Label: "A"}, {Key: "B", Label: "A space with a long name"}}
	at := labelsAt(t, u, 1600)
	for text, n := range map[string]int{"Remove": 4, "Picture": 2} {
		if len(at[text]) != n {
			t.Fatalf("%d of %q drawn, want %d: %v", len(at[text]), text, n, at)
		}
	}
	rules, codes, places := at["Remove"][:2], at["Remove"][2:], at["Picture"]
	for what, xs := range map[string][]int{"rules": rules, "shortcodes": codes, "places": places} {
		if xs[0] != xs[1] || xs[0] > 800 {
			t.Errorf("the %s' controls start at %v, want one x beside the labels", what, xs)
		}
	}
	// The section's dropdowns share its shortcodes' column.
	for _, held := range []string{"medium ▾", "standard ▾"} {
		if xs := at[held]; len(xs) != 1 || xs[0] != codes[0] {
			t.Errorf("%q starts at %v, want %d", held, xs, codes[0])
		}
	}
	if size, list := at["15 px (the default) ▾"], at["300 (the default) ▾"]; len(size) != 1 || len(list) != 1 || size[0] != list[0] || size[0] >= codes[0] {
		t.Errorf("This window's controls start at %v and %v, want one x, its own", size, list)
	}
	if wider := labelsAt(t, u, 2400); !slices.Equal(wider["Remove"], at["Remove"]) || !slices.Equal(wider["Picture"], at["Picture"]) {
		t.Errorf("a wider window moved the controls: %v, were %v", wider["Remove"], at["Remove"])
	}
}
