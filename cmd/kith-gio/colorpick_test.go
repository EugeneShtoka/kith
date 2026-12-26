//go:build gio

package main

import (
	"image/color"
	"slices"
	"testing"

	"github.com/EugeneShtoka/kith/internal/config"
)

// The Theme page lists every role of a mode once, under a group, with a plain name.
func TestEveryRoleIsListedOnceUnderAGroup(t *testing.T) {
	var listed []string
	for _, g := range roleGroups {
		for _, r := range g.roles {
			if r.name == "" || r.name == r.role {
				t.Errorf("%s has no plain name", r.role)
			}
			listed = append(listed, r.role)
		}
	}
	want := config.GUIThemeRoles()
	slices.Sort(listed)
	slices.Sort(want)
	if !slices.Equal(listed, want) {
		t.Errorf("listed %v, want each of %v once", listed, want)
	}
}

// A color read into the sliders and back is the color it was, to a step of the 0–255
// scale: picking near a color starts at it.
func TestTheSlidersHoldAColor(t *testing.T) {
	for _, hex := range append(slices.Clone(swatches), "#123456", "#fedcba", "#0b3d0b", "#7f7f80") {
		c, _ := hexColor(hex)
		h, s, l := hslOf(c)
		back := fromHSL(h, s, l)
		near := func(a, b uint8) bool { return a-b <= 1 || b-a <= 1 }
		if !near(back.R, c.R) || !near(back.G, c.G) || !near(back.B, c.B) || back.A != 0xff {
			t.Errorf("%s came back as %s", hex, hexOf(back))
		}
	}
	if got := hexOf(color.NRGBA{R: 0x0b, G: 0x3d, B: 0x0b, A: 0xff}); got != "#0b3d0b" {
		t.Errorf("hexOf = %s", got)
	}
}

// The swatch opens the picker; a ready color, or Use with the sliders, writes the color
// where the row writes (every device's, else this device's where it holds the key);
// Cancel writes nothing.
func TestThePickerWritesWhereTheRowWrites(t *testing.T) {
	k := &configKithd{}
	u := themeUI(t, k, "[gui.theme.dark]\naccent = \"#000001\"\n")
	drawSettings(t, u)
	pick := func(key string, act func(p *colorPicker)) {
		t.Helper()
		u.mu.Lock()
		r := u.settings.theme.row(key)
		r.picker.open.Click()
		u.mu.Unlock()
		drawSettings(t, u)
		u.mu.Lock()
		if !r.picker.shown {
			u.mu.Unlock()
			t.Fatalf("%s: the swatch did not open the picker", key)
		}
		act(&r.picker)
		p := u.settings
		u.mu.Unlock()
		drawSettings(t, u)
		settled(t, u, "the theme written", func() bool { return !p.busy })
		drawSettings(t, u) // the page reads the files again
	}
	pick("dark.unread", func(p *colorPicker) { p.ready[slices.Index(swatches, "#ffc600")].Click() })
	if got := k.shared("dark.unread"); got != "#ffc600" {
		t.Errorf("every device's dark.unread = %q, want the ready color", got)
	}
	pick("dark.accent", func(p *colorPicker) { p.h.Value, p.s.Value, p.l.Value = 0, 1, 0.5; p.done.Click() })
	if got := own(t, u, "dark.accent"); got != "#ff0000" {
		t.Errorf("this device's dark.accent = %q, want the sliders' red", got)
	}
	if got := k.shared("dark.accent"); got != "" {
		t.Errorf("every device's dark.accent = %q, want it left alone", got)
	}
	pick("dark.muted", func(p *colorPicker) { p.cancel.Click() })
	if got := k.shared("dark.muted") + own(t, u, "dark.muted"); got != "" {
		t.Errorf("Cancel wrote dark.muted = %q", got)
	}
}
