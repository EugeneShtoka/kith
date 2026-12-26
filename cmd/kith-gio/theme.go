//go:build gio

package main

import (
	"context"
	"image/color"
	"log"
	"strconv"
	"strings"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
)

// palette is the desktop's theme: [gui.theme]'s roles for the mode, the device's over
// the shared config's, each unset one the desktop's built-in (styles.css). The CSS
// variable each stands for is in desktop/src/renderer/theme.ts.
type palette struct {
	accent, background, surface, text, muted, link, selection, unread, mention color.NRGBA
	bar, raised, border, unreadText, mentionText, focus, focusText             color.NRGBA
	lost, waiting                                                              color.NRGBA   // the banner's: kithd lost, kithd waiting
	hues                                                                       []color.NRGBA // --hue-N, initials' faces
	pictures                                                                   bool          // faces = "pictures"
	// What it was resolved from: every device's [gui.theme], this device's, the theme
	// files kithd serves, and the system's scheme ("system" mode's).
	shared, own config.GUITheme
	themes      map[string]config.GUIThemeFile
	scheme      scheme
	// mode is the mode drawn, light or dark; drawn, each role's color as drawn, by its
	// name (config.GUIThemeRoles), one with none left out: what Export theme writes.
	mode  string
	drawn map[string]string
}

// scheme is the desktop's color scheme, as its portal says (org.freedesktop.appearance
// color-scheme): unknown where none answers, which "system" mode draws as dark.
type scheme int

const (
	schemeUnknown scheme = iota
	schemeDark
	schemeLight
)

// builtIn is styles.css's dark and light values, by role.
var builtIn = map[string]map[string]string{
	"dark": {
		"accent": "#4c8dff", "background": "#1e1f22", "surface": "#232428", "text": "#ececef",
		"muted": "#9ea1a8", "link": "#82aaff", "selection": "#283a5c", "unread": "#4c8dff",
		"mention": "#ff5f5f", "bar": "#1a1b1e", "raised": "#2b2d31", "border": "#3a3c42",
		"unread_text": "#ffffff", "mention_text": "#ffffff", "focus": "#4c8dff", "focus_text": "#ffffff",
		"lost": "#ff7b72", "waiting": "#d29922",
	},
	"light": {
		"accent": "#1f6feb", "background": "#ffffff", "surface": "#f4f5f7", "text": "#1d1d1f",
		"muted": "#6b6f78", "link": "#0b5cd5", "selection": "#dbe7fb", "unread": "#1f6feb",
		"mention": "#d1242f", "bar": "#e8eaee", "raised": "#ffffff", "border": "#dcdfe4",
		"unread_text": "#ffffff", "mention_text": "#ffffff", "focus": "#1f6feb", "focus_text": "#ffffff",
		"lost": "#b42318", "waiting": "#9a6700",
	},
}

var builtInHues = map[string][]string{
	"dark":  {"#6ea0ff", "#34d399", "#fbbf24", "#a78bfa", "#f472b6", "#22d3ee", "#a3e635", "#e879f9"},
	"light": {"#1d4ed8", "#047857", "#b45309", "#7c3aed", "#be185d", "#0e7490", "#4d7c0f", "#a21caf"},
}

// themeOf resolves the palette without theme files, "system" mode as dark until the
// portal says otherwise.
func themeOf(cfg config.Config, dev config.Device) palette {
	return themeFrom(cfg.GUI.Theme, dev.GUI.Theme, nil, schemeUnknown)
}

// themeFrom resolves the palette from every device's theme and this device's (each key
// this device's over every device's) and the theme files, as the desktop does: a mode
// naming a theme draws in its base, its colors over the built-in ones; "system" draws
// as the system's scheme says, dark where it says nothing, light's or dark's file over
// the built-in ones. [gui.theme.<base>]'s colors go over a file's.
func themeFrom(shared, own config.GUITheme, themes map[string]config.GUIThemeFile, s scheme) palette {
	get := func(path string) string {
		if v, ok := own.Get(path); ok && v != "" {
			return v
		}
		v, _ := shared.Get(path)
		return v
	}
	name := get("mode")
	file, named := themes[name]
	mode := name
	if named {
		mode = file.Base
	}
	if mode != "light" && mode != "dark" {
		mode = "dark"
		if s == schemeLight {
			mode = "light"
		}
	}
	if !named {
		file = themes[mode]
	}
	pick := func(name string) string {
		for _, v := range []string{get(mode + "." + name), file.Role(name), builtIn[mode][name]} {
			if _, ok := hexColor(v); ok {
				return v
			}
		}
		return ""
	}
	role := func(name string) color.NRGBA {
		c, _ := hexColor(pick(name))
		return c
	}
	p := palette{
		accent: role("accent"), background: role("background"), surface: role("surface"),
		text: role("text"), muted: role("muted"), link: role("link"), selection: role("selection"),
		unread: role("unread"), mention: role("mention"), bar: role("bar"), raised: role("raised"),
		border: role("border"), unreadText: role("unread_text"), mentionText: role("mention_text"),
		focus: role("focus"), focusText: role("focus_text"), lost: role("lost"), waiting: role("waiting"),
		pictures: get("faces") != "initials",
		shared:   shared, own: own, themes: themes, scheme: s,
		mode: mode, drawn: map[string]string{},
	}
	for _, name := range config.GUIThemeRoles() {
		if v := pick(name); v != "" {
			p.drawn[name] = v
		}
	}
	for _, h := range builtInHues[mode] {
		c, _ := hexColor(h)
		p.hues = append(p.hues, c)
	}
	return p
}

// badgeColors is a badge's ground and count: the count on the badge role where the
// theme sets one (cobalt's counts are yellow and pink on it), else on unread or
// mention, as the desktop draws it.
func (p palette) badgeColors(mention bool) (bg, fg color.NRGBA) {
	bg, fg = p.unread, p.unreadText
	if mention {
		bg, fg = p.mention, p.mentionText
	}
	if c, ok := hexColor(p.drawn["badge"]); ok {
		bg = c
	}
	return bg, fg
}

// readThemes is the theme files kithd serves. Where it serves none (one does not check,
// a kithd from before them, or one out of reach before kith-proxy kept them) it is had,
// the ones the window drew by; the shipped ones where it had none.
func readThemes(ctx context.Context, backend *daemon.Remote, had map[string]config.GUIThemeFile) map[string]config.GUIThemeFile {
	themes, err := backend.ThemeFiles(ctx)
	if err == nil {
		return themes
	}
	log.Printf("the theme files: %v (the last ones drawn)", err)
	if had != nil {
		return had
	}
	shipped, _ := config.LoadGUIThemes("")
	return shipped
}

// hexColor reads "#rrggbb".
func hexColor(s string) (color.NRGBA, bool) {
	s = strings.TrimSpace(s)
	if len(s) != 7 || s[0] != '#' {
		return color.NRGBA{}, false
	}
	v, err := strconv.ParseUint(s[1:], 16, 32)
	if err != nil {
		return color.NRGBA{}, false
	}
	return rgb(uint32(v)), true
}
