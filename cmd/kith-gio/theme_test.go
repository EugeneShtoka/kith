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

// A badge is a pill of unread or mention with the count in its text color (cobalt: yellow
// or pink, the count dark green); a theme that sets the badge role draws every pill in it.
func TestABadgeIsAPillWithItsCountInTheTextColor(t *testing.T) {
	shipped, err := config.LoadGUIThemes("")
	if err != nil {
		t.Fatal(err)
	}
	cobalt := themeFrom(config.GUITheme{Mode: "cobalt"}, config.GUITheme{}, shipped, schemeDark)
	dark := themeFrom(config.GUITheme{Mode: "dark"}, config.GUITheme{}, shipped, schemeDark)
	badged := themeFrom(config.GUITheme{Mode: "dark", Dark: config.GUIRoles{Badge: "#101010"}}, config.GUITheme{}, shipped, schemeDark)
	hex := func(s string) color.NRGBA { c, _ := hexColor(s); return c }
	for _, c := range []struct {
		name    string
		p       palette
		mention bool
		bg, fg  color.NRGBA
	}{
		{"cobalt unread", cobalt, false, hex("#ffc600"), hex("#0b3d0b")},
		{"cobalt mention", cobalt, true, hex("#ff628c"), hex("#0b3d0b")},
		{"badge role unread", badged, false, hex("#101010"), badged.unreadText},
		{"badge role mention", badged, true, hex("#101010"), badged.mentionText},
		{"dark unread", dark, false, dark.unread, dark.unreadText},
		{"dark mention", dark, true, dark.mention, dark.mentionText},
	} {
		if bg, fg := c.p.badgeColors(c.mention); bg != c.bg || fg != c.fg {
			t.Errorf("%s: %v on %v, want %v on %v", c.name, fg, bg, c.fg, c.bg)
		}
		if bg, fg := c.p.badgeColors(c.mention); bg == fg {
			t.Errorf("%s: the count is the color of its ground, %v", c.name, bg)
		}
	}
}
