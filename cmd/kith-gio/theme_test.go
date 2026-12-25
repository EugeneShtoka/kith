//go:build gio

package main

import (
	"image/color"
	"slices"
	"testing"

	"github.com/EugeneShtoka/kith/internal/config"
)

// The theme files draw as the desktop draws them: a mode naming one in its base, its
// colors over the built-in ones and [gui.theme.<base>]'s over its; "system" (and a mode
// naming no file) as the scheme says, light's or dark's file over the built-in ones.
func TestThemeFilesDrawAsTheDesktopDrawsThem(t *testing.T) {
	file := func(base string, roles map[string]string) config.GUIThemeFile {
		f := config.GUIThemeFile{Base: base}
		for role, c := range roles {
			f.SetRole(role, c)
		}
		return f
	}
	themes := map[string]config.GUIThemeFile{
		"dusk":  file("light", map[string]string{"accent": "#ff8800", "text": "#111111"}),
		"light": file("light", map[string]string{"text": "#222222"}),
		"dark":  file("dark", nil),
	}
	hex := func(s string) color.NRGBA {
		c, _ := hexColor(s)
		return c
	}
	for _, tc := range []struct {
		name         string
		set          map[string]string // [gui.theme], every device's
		scheme       scheme
		accent, text string
		background   string
	}{
		{"a mode naming a file", map[string]string{"mode": "dusk"}, schemeDark, "#ff8800", "#111111", builtIn["light"]["background"]},
		{"its base's pick over the file", map[string]string{"mode": "dusk", "light.accent": "#00ff00"}, schemeDark, "#00ff00", "#111111", builtIn["light"]["background"]},
		{"the other mode's pick not", map[string]string{"mode": "dusk", "dark.accent": "#00ff00"}, schemeDark, "#ff8800", "#111111", builtIn["light"]["background"]},
		{"system, light: light's file", map[string]string{}, schemeLight, builtIn["light"]["accent"], "#222222", builtIn["light"]["background"]},
		{"system, dark: dark's file", map[string]string{}, schemeDark, builtIn["dark"]["accent"], builtIn["dark"]["text"], builtIn["dark"]["background"]},
		{"light names light's file", map[string]string{"mode": "light"}, schemeDark, builtIn["light"]["accent"], "#222222", builtIn["light"]["background"]},
		{"a mode naming no file draws as system", map[string]string{"mode": "gone"}, schemeLight, builtIn["light"]["accent"], "#222222", builtIn["light"]["background"]},
	} {
		var shared config.GUITheme
		for k, v := range tc.set {
			shared.Set(k, v)
		}
		p := themeFrom(shared, config.GUITheme{}, themes, tc.scheme)
		if p.accent != hex(tc.accent) || p.text != hex(tc.text) || p.background != hex(tc.background) {
			t.Errorf("%s: accent %v text %v background %v; want %s %s %s", tc.name, p.accent, p.text, p.background, tc.accent, tc.text, tc.background)
		}
	}
}

// Settings' mode offers the theme files' names after system, light and dark.
func TestTheModeOffersTheThemeFiles(t *testing.T) {
	u := &ui{pal: palette{themes: map[string]config.GUIThemeFile{"light": {}, "dark": {}, "dusk": {}, "cobalt": {}}}}
	if got, want := u.themeChoices("mode"), []string{"system", "light", "dark", "cobalt", "dusk"}; !slices.Equal(got, want) {
		t.Fatalf("the mode offers %v, want %v", got, want)
	}
}
