//go:build gio

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"maps"
	"reflect"
	"slices"
	"strings"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// The settings page, as the desktop's (SettingsPage.tsx, settings.ts): this device's
// settings shared with the TUI (device.toml), each change written at once. A change is
// written over the file as the page read it (config.UpdateDeviceAt at its revision);
// told another writer (the TUI's settings editor, a hand edit, another window) changed
// it since, the page reads it again and writes its change onto that, unless the same
// setting was changed meanwhile: then it keeps the other writer's value and says so,
// rather than undo a change it never showed. What the window draws by follows each
// change at once.

// changeTries is how often one change is written, each try lost to another writer,
// before the page gives up: the desktop's.
const changeTries = 4

// choice is one word a setting takes, and what it means ("" when the word says it).
type choice struct{ word, what string }

// setting is one of device.toml's the page changes: what it is called, how the window
// reads it (resolved as the TUI resolves it), how it is written into the file, and for
// a word, the words it takes.
type setting struct {
	label   string
	get     func(config.Device) any
	set     func(*config.Device, any)
	choices []choice
}

// flagSetting is a setting of a *bool the file may leave unset (on resolves it).
func flagSetting(label string, field func(*config.Device) **bool, on func(config.Device) bool) setting {
	return setting{label: label, get: func(d config.Device) any { return on(d) }, set: func(d *config.Device, v any) {
		b, _ := v.(bool)
		*field(d) = &b
	}}
}

// plainFlag is a setting of a bool.
func plainFlag(label string, field func(*config.Device) *bool) setting {
	return setting{label: label, get: func(d config.Device) any { return *field(&d) }, set: func(d *config.Device, v any) {
		*field(d), _ = v.(bool)
	}}
}

// wordSetting is a setting of one of choices, the first when the file leaves it unset.
func wordSetting(label string, field func(*config.Device) *string, choices []choice) setting {
	return setting{
		label: label, choices: choices,
		get: func(d config.Device) any {
			return cmp.Or(strings.ToLower(strings.TrimSpace(*field(&d))), choices[0].word)
		},
		set: func(d *config.Device, v any) { *field(d), _ = v.(string) },
	}
}

// plainWords are choices with nothing to say of them.
func plainWords(all []string) []choice {
	out := make([]choice, len(all))
	for i, w := range all {
		out[i] = choice{word: w}
	}
	return out
}

// The settings the page changes, as device.toml names them.
var deviceSettings = map[string]setting{
	"send_receipts": flagSetting("Send read receipts", func(d *config.Device) **bool { return &d.Display.SendReceipts }, func(d config.Device) bool { return d.Display.SendsReceipts() }),
	"read_rules": {
		label: "Read receipt rules",
		get:   func(d config.Device) any { return d.Display.ReadRules },
		set:   func(d *config.Device, v any) { d.Display.ReadRules, _ = v.([]config.ReadRule) },
	},
	"unread_line": flagSetting("Unread line", func(d *config.Device) **bool { return &d.Display.UnreadLine }, func(d config.Device) bool { return d.Display.ShowUnreadLine() }),
	"markdown":    flagSetting("Send Markdown rendered", func(d *config.Device) **bool { return &d.Composer.Markdown }, func(d config.Device) bool { return d.Composer.MarkdownEnabled() }),
	"confirm_sms": flagSetting("Ask before sending as SMS", func(d *config.Device) **bool { return &d.Composer.ConfirmSMS }, func(d config.Device) bool { return d.Composer.ConfirmsSMS() }),
	"send_typing": flagSetting("Send typing", func(d *config.Device) **bool { return &d.Display.SendTyping }, func(d config.Device) bool { return d.Display.SendsTyping() }),
	"skin_tone":   wordSetting("Emoji skin tone", func(d *config.Device) *string { return &d.Display.SkinTone }, plainWords(config.SkinToneNames())),
	"emoji_set":   wordSetting("Emoji set", func(d *config.Device) *string { return &d.Display.Emoji.Set }, plainWords(config.EmojiTiers())),
	"emoji_extra": {
		label: "Extra emoji shortcodes",
		get:   func(d config.Device) any { return d.Display.Emoji.Extra },
		set:   func(d *config.Device, v any) { d.Display.Emoji.Extra, _ = v.(map[string]string) },
	},
	"reactions_scope": wordSetting("Reaction palette ranking", func(d *config.Device) *string { return &d.Display.Reactions.Scope }, []choice{
		{"room", "this conversation, then its space, then everywhere"},
		{"space", "the space, then everywhere"},
		{"global", "one ranking everywhere"},
		{"static", "no ranking: the list below"},
	}),
	"reactions_static": {
		label: "Reaction palette",
		get:   func(d config.Device) any { return d.Display.Reactions.Static },
		set:   func(d *config.Device, v any) { d.Display.Reactions.Static, _ = v.([]string) },
	},
	"spell_underline": wordSetting("Misspellings marked", func(d *config.Device) *string { return &d.Spell.Underline }, []choice{
		{config.SpellCurly, ""}, {config.SpellLine, ""}, {config.SpellNoUnderline, "still checked, for alt+S"},
	}),
	"rare_underline": wordSetting("Rare words marked", func(d *config.Device) *string { return &d.Spell.RareUnderline }, plainWords(config.RareUnderlines())),
	"autocorrect": {
		label: "Autocorrect",
		get:   func(d config.Device) any { return cmp.Or(string(d.Spell.Autocorrect), config.AutocorrectOff) },
		set: func(d *config.Device, v any) {
			s, _ := v.(string)
			d.Spell.Autocorrect = config.Autocorrect(s)
		},
		choices: []choice{
			{config.AutocorrectOff, ""}, {config.AutocorrectMisspellings, "a word with one certain fix"},
			{config.AutocorrectRare, "a rare word kithd is sure of"}, {config.AutocorrectAll, "both"},
		},
	},
	"check_before_send": plainFlag("Check spelling before sending", func(d *config.Device) *bool { return &d.Spell.CheckBeforeSend }),
	"rare_before_send":  plainFlag("Rare words hold up a send", func(d *config.Device) *bool { return &d.Spell.RareBeforeSend }),
	"complete":          flagSetting("Word completion", func(d *config.Device) **bool { return &d.Complete.Enabled }, func(d config.Device) bool { return d.Complete.CompleteEnabled() }),
	"complete_ghost":    flagSetting("Suggestions drawn after the caret", func(d *config.Device) **bool { return &d.Complete.Ghost }, func(d config.Device) bool { return d.Complete.GhostEnabled() }),
	"complete_scope": wordSetting("Words weighed from", func(d *config.Device) *string { return &d.Complete.Scope }, []choice{
		{config.CompleteScopeRoom, "this conversation first"}, {config.CompleteScopeSpace, "its space first"},
		{config.CompleteScopeGlobal, "everywhere alike"},
	}),
	"notifications": plainFlag("Notifications", func(d *config.Device) *bool { return &d.Notifications.Enabled }),
}

// sameValue is whether two values of a setting say the same: an empty list or map is none.
func sameValue(a, b any) bool {
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if k := va.Kind(); k == vb.Kind() && (k == reflect.Slice || k == reflect.Map) && va.Len() == 0 && vb.Len() == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

// changeDevice writes s = now over the device file at path, changed from what the page
// showed (shown, read at revision). Told the file changed since, it reads it again: if s
// still holds what the page showed, the change is written onto the file as it is now, at
// most changeTries times; if another writer changed s, theirs is kept (kept true). It
// returns what the file then holds, and its revision. A failure other than the file
// changing, or the last try's, is returned.
func changeDevice(path string, shown config.Device, revision string, s setting, now any) (read config.Device, at string, kept bool, err error) {
	was := s.get(shown)
	read, at = shown, revision
	for tries := 1; ; tries++ {
		if sameValue(s.get(read), now) {
			return read, at, false, nil
		}
		if !sameValue(s.get(read), was) {
			return read, at, true, nil
		}
		written, wat, err := config.UpdateDeviceAt(path, at, func(file config.Device) (config.Device, error) {
			s.set(&file, now)
			return file, setup.ValidateDevice(file)
		})
		if err == nil {
			return written, wat, false, nil
		}
		if !errors.Is(err, config.ErrDeviceChanged) || tries >= changeTries {
			return config.Device{}, "", false, fmt.Errorf("%s not saved: %w", s.label, err)
		}
		if read, at, err = config.ReadDevice(path); err != nil {
			return config.Device{}, "", false, fmt.Errorf("reading the device file again: %w", err)
		}
	}
}

// settingsPage is the page while it is open: the file as last read and its revision
// (loaded false until then), and while a change is written, busy.
type settingsPage struct {
	read      config.Device
	rev       string
	loaded    bool
	busy      bool
	note      string
	theme     themeView
	bridge    bridgeView
	sizes     [len(fontSizes)]widget.Clickable
	widths    [len(roomListWidths)]widget.Clickable
	iconsOnly widget.Clickable
	themeNote string
	// themeFiles is the Theme's import and gallery.
	themeFiles themeFiles
	icons      placeIcons
	list       widget.List
	done       widget.Clickable
	find       widget.Clickable
	channels   widget.Clickable              // Android's settings for the app's notifications
	btns       map[string][]widget.Clickable // each setting's: a flag's one, a word's each choice
	drops      map[string]*dropdown          // each word's, the text size's and each read rule's send

	ruleSend    [][3]widget.Clickable
	ruleDrop    []widget.Clickable
	ruleMatch   widget.Editor
	ruleSender  widget.Editor
	ruleNew     int // the new rule's send: 0 inherit, 1 announce, 2 private
	ruleNewBtns [3]widget.Clickable
	addRule     widget.Clickable
	codeDrop    []widget.Clickable
	code, glyph widget.Editor
	addCode     widget.Clickable
	paletteDrop []widget.Clickable
	paletteNew  widget.Editor
	addPalette  widget.Clickable
}

// sends are a read rule's send as the page offers it.
var sends = [3]string{"inherit", "announce", "private"}

// sendOf is rule's send as the page offers it.
func sendOf(r config.ReadRule) int {
	switch {
	case r.Send == nil:
		return 0
	case *r.Send:
		return 1
	}
	return 2
}

// sendFrom is the page's send as a rule spells it.
func sendFrom(i int) *bool {
	if i == 0 {
		return nil
	}
	return new(i == 1)
}

// settingsButton is the toolbar's Settings: the page, or back from it.
func (u *ui) settingsButton(ctx context.Context) layout.Widget {
	return func(gtx C) D {
		if u.nav.settings.Clicked(gtx) {
			if u.settings == nil {
				u.showSettings(ctx)
			} else {
				u.settings = nil
			}
		}
		return u.toolbarIcon(gtx, &u.nav.settings, settingsIcon, "Settings", u.settings != nil)
	}
}

// showSettings opens the page and reads what it shows from kithd.
func (u *ui) showSettings(ctx context.Context) {
	u.openSettings()
	go u.readTheme(ctx, u.settings)
	go u.readBridge(ctx, u.settings)
	go u.readNetworks(ctx)
	go u.readDevices(ctx)
}

// openSettings opens the page, the device file read afresh.
func (u *ui) openSettings() {
	p := &settingsPage{list: widget.List{List: layout.List{Axis: layout.Vertical}}, btns: map[string][]widget.Clickable{}, ruleNew: 2}
	for _, ed := range []*widget.Editor{&p.ruleMatch, &p.ruleSender, &p.code, &p.glyph, &p.paletteNew} {
		singleLine(ed, "")
	}
	read, rev, err := config.ReadDevice(u.devicePath)
	if err != nil {
		p.note = "Could not read the device file: " + err.Error()
	} else {
		p.read, p.rev, p.loaded = read, rev, true
	}
	u.settings = p
}

// changeSetting writes key = now, as changeDevice does; what the window draws by follows.
func (u *ui) changeSetting(key string, now any) {
	p := u.settings
	if p == nil || p.busy || !p.loaded {
		return
	}
	s := deviceSettings[key]
	p.busy, p.note = true, ""
	shown, rev, path := p.read, p.rev, u.devicePath
	go func() {
		read, at, kept, err := changeDevice(path, shown, rev, s, now)
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		p.busy = false
		if err != nil {
			p.note = err.Error()
			return
		}
		p.read, p.rev = read, at
		if kept {
			p.note = s.label + " was changed elsewhere meanwhile: it is shown as it is now, and yours was not written."
		}
		drawn := read.Clone()
		drawn.Keys.FillDefaults()
		u.useSettings(u.pal, drawn)
		if key == "notifications" {
			go runInBackground(read.Notifications.Enabled)
			u.shadeChanged()
		}
	}()
}

// drop is key's dropdown, made on first use.
func (p *settingsPage) drop(key string) *dropdown {
	if p.drops == nil {
		p.drops = map[string]*dropdown{}
	}
	if p.drops[key] == nil {
		p.drops[key] = &dropdown{}
	}
	return p.drops[key]
}

// dropdown is a row's choices folded under one button naming the one it holds: a tap
// opens them under it, and picking one (where it is clicked) or the button again folds them.
type dropdown struct {
	toggle widget.Clickable
	open   bool
}

// layoutDropdown is d, its choices labels on btns, on the one held (-1 for none).
func (u *ui) layoutDropdown(gtx C, d *dropdown, btns []widget.Clickable, labels []string, on int, enabled bool) D {
	if d.toggle.Clicked(gtx) {
		d.open = !d.open
	}
	held := "none"
	if on >= 0 && on < len(labels) {
		held = labels[on]
	}
	head := func(gtx C) D { return u.button(gtx, &d.toggle, held+" ▾", enabled, d.open) }
	if !d.open || !enabled {
		return head(gtx)
	}
	rows := []layout.FlexChild{layout.Rigid(head)}
	for i, l := range labels {
		rows = append(rows, layout.Rigid(func(gtx C) D {
			return layout.Inset{Top: unit.Dp(2)}.Layout(gtx, func(gtx C) D { return u.button(gtx, &btns[i], l, enabled, i == on) })
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
}

// buttons is key's clickables, n of them.
func (p *settingsPage) buttons(key string, n int) []widget.Clickable {
	if len(p.btns[key]) != n {
		p.btns[key] = make([]widget.Clickable, n)
	}
	return p.btns[key]
}

// settingsClicks acts on the page's clicks before it is drawn: each changes one setting.
func (u *ui) settingsClicks(ctx context.Context, gtx C, p *settingsPage) {
	if p.done.Clicked(gtx) {
		u.settings = nil
		return
	}
	if p.channels.Clicked(gtx) {
		if err := openNotificationSettings(); err != nil {
			p.note = err.Error()
		}
	}
	if p.find.Clicked(gtx) {
		u.say("Reading what you write for its languages")
		go u.offerLanguages(ctx, true)
	}
	if u.profiles.open.Clicked(gtx) {
		u.profiles.picking = true
	}
	u.windowClicks(gtx, p)
	for key, s := range deviceSettings {
		btns := p.btns[key]
		for i := range btns {
			if !btns[i].Clicked(gtx) {
				continue
			}
			switch {
			case s.choices != nil:
				u.changeSetting(key, s.choices[i].word)
				p.drop(key).open = false
			default:
				on, _ := s.get(p.read).(bool)
				u.changeSetting(key, !on)
				if key == "notifications" && !on {
					go u.askToNotify() // off the frame: it waits on the window's thread
				}
			}
		}
	}
	u.listClicks(gtx, p)
	u.themeClicks(ctx, gtx, p)
	u.iconClicks(ctx, gtx, p)
	u.bridgeClicks(ctx, gtx, p)
	u.accountsClicks(ctx, gtx)
	u.devicesClicks(ctx, gtx)
	u.importClicks(ctx, gtx)
}

// windowClicks acts on This window's rows.
func (u *ui) windowClicks(gtx C, p *settingsPage) {
	for i := range p.sizes {
		if p.sizes[i].Clicked(gtx) {
			u.scale.set(func(s *windowScale) { s.FontSize = fontSizes[i] })
			p.drop("size").open = false
		}
	}
	for i := range p.widths {
		if p.widths[i].Clicked(gtx) {
			u.scale.set(func(s *windowScale) { s.RoomList = roomListWidths[i] })
			p.drop("room list").open = false
		}
	}
	if p.iconsOnly.Clicked(gtx) {
		u.scale.set(func(s *windowScale) { s.SpaceIcons = !s.SpaceIcons })
	}
}

// listClicks acts on the read rules', the shortcodes' and the palette's rows and fields.
func (u *ui) listClicks(gtx C, p *settingsPage) {
	u.ruleClicks(gtx, p)
	u.codeClicks(gtx, p)
	u.paletteClicks(gtx, p)
}

// ruleClicks acts on the read rules: a send picked, Remove, a new rule added.
func (u *ui) ruleClicks(gtx C, p *settingsPage) {
	rules := p.read.Display.ReadRules
	for i := range min(len(rules), len(p.ruleSend)) {
		for j := range p.ruleSend[i] {
			if p.ruleSend[i][j].Clicked(gtx) {
				next := slices.Clone(rules)
				next[i].Send = sendFrom(j)
				u.changeSetting("read_rules", next)
				p.drop(fmt.Sprint("rule ", i)).open = false
			}
		}
		if p.ruleDrop[i].Clicked(gtx) {
			u.changeSetting("read_rules", slices.Delete(slices.Clone(rules), i, i+1))
		}
	}
	for j := range p.ruleNewBtns {
		if p.ruleNewBtns[j].Clicked(gtx) {
			p.ruleNew = j
			p.drop("rule new").open = false
		}
	}
	added, _ := submitted(gtx, &p.ruleMatch)
	if s, _ := submitted(gtx, &p.ruleSender); s || p.addRule.Clicked(gtx) || added {
		match, sender := strings.TrimSpace(p.ruleMatch.Text()), strings.TrimSpace(p.ruleSender.Text())
		if match != "" || sender != "" {
			u.changeSetting("read_rules", append(slices.Clone(rules), config.ReadRule{Match: match, Sender: sender, Send: sendFrom(p.ruleNew)}))
			p.ruleMatch.SetText("")
			p.ruleSender.SetText("")
		}
	}
}

// codeClicks acts on the shortcodes: Remove, a new one added.
func (u *ui) codeClicks(gtx C, p *settingsPage) {
	codes := slices.Sorted(maps.Keys(p.read.Display.Emoji.Extra))
	for i := range min(len(codes), len(p.codeDrop)) {
		if p.codeDrop[i].Clicked(gtx) {
			next := maps.Clone(p.read.Display.Emoji.Extra)
			delete(next, codes[i])
			u.changeSetting("emoji_extra", next)
		}
	}
	added, _ := submitted(gtx, &p.code)
	if s, _ := submitted(gtx, &p.glyph); s || p.addCode.Clicked(gtx) || added {
		name, glyph := strings.Trim(strings.TrimSpace(p.code.Text()), ":"), strings.TrimSpace(p.glyph.Text())
		if name != "" && glyph != "" {
			next := maps.Clone(p.read.Display.Emoji.Extra)
			if next == nil {
				next = map[string]string{}
			}
			next[name] = glyph
			u.changeSetting("emoji_extra", next)
			p.code.SetText("")
			p.glyph.SetText("")
		}
	}
}

// paletteClicks acts on the palette: an emoji removed, a new one added.
func (u *ui) paletteClicks(gtx C, p *settingsPage) {
	static := p.read.Display.Reactions.Static
	for i := range min(len(static), len(p.paletteDrop)) {
		if p.paletteDrop[i].Clicked(gtx) {
			u.changeSetting("reactions_static", slices.Delete(slices.Clone(static), i, i+1))
		}
	}
	if s, _ := submitted(gtx, &p.paletteNew); s || p.addPalette.Clicked(gtx) {
		if e := strings.TrimSpace(p.paletteNew.Text()); e != "" {
			u.changeSetting("reactions_static", append(slices.Clone(static), e))
			p.paletteNew.SetText("")
		}
	}
}

// settingsKey is a [keys] action while the page is open and none of its fields has the
// focus: back closes it.
func (u *ui) settingsKey(path string) bool {
	if path == "nav.back" || path == "picker.close" {
		u.settings = nil
		return true
	}
	return false
}

// layoutSettings draws the page in the panes' place.
func (u *ui) layoutSettings(ctx context.Context, gtx C) D {
	p := u.settings
	u.settingsClicks(ctx, gtx, p)
	if u.settings != p {
		return D{Size: gtx.Constraints.Max}
	}
	rows := []layout.Widget{
		func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, material.H5(u.th, "Settings").Layout),
				layout.Rigid(func(gtx C) D { return u.button(gtx, &p.done, "Done", true, false) }),
			)
		},
		u.detail("This device's settings, shared with the terminal client (device.toml). Each change is saved at once."),
	}
	if p.note != "" {
		rows = append(rows, u.detail(p.note))
	}
	if p.loaded {
		rows = append(rows, u.settingRows(p)...)
	}
	return layout.UniformInset(unit.Dp(16)).Layout(gtx, func(gtx C) D {
		return material.List(u.th, &p.list).Layout(gtx, len(rows), func(gtx C, i int) D {
			return layout.Inset{Bottom: unit.Dp(6)}.Layout(gtx, rows[i])
		})
	})
}

// settingRows are the page's sections, as the desktop's: reading, notifications,
// writing, emoji, spelling and completion.
func (u *ui) settingRows(p *settingsPage) []layout.Widget {
	var emoji, spelling, completion column // a flag's label is its box's, in no column
	rows := []layout.Widget{u.section("Reading"), u.settingRow(p, nil, "send_receipts")}
	rows = append(rows, u.ruleRows(p)...)
	rows = append(rows, u.settingRow(p, nil, "unread_line"),
		u.section("Notifications"), u.settingRow(p, nil, "notifications"))
	if ruleChannels {
		rows = append(rows, func(gtx C) D {
			return u.row(gtx,
				rigid(func(gtx C) D { return u.button(gtx, &p.channels, "Sound and vibration per rule", true, false) }),
				rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
				grow(1, u.detail("in Android's settings: each rule with a name is a channel of its own there")),
			)
		})
	}
	rows = append(rows, u.section("Writing"), u.settingRow(p, nil, "markdown"), u.settingRow(p, nil, "confirm_sms"), u.settingRow(p, nil, "send_typing"),
		u.section("Emoji"), u.settingRow(p, &emoji, "skin_tone"), u.settingRow(p, &emoji, "emoji_set"))
	rows = append(rows, u.codeRows(p, &emoji)...)
	rows = append(rows, u.settingRow(p, &emoji, "reactions_scope"))
	rows = append(rows, u.paletteRows(p)...)
	rows = append(append(rows,
		u.section("Spelling"),
		u.detail("Checked by kithd, with the dictionaries and your own words the terminal client uses."),
		u.settingRow(p, &spelling, "spell_underline"), u.settingRow(p, &spelling, "rare_underline"), u.settingRow(p, &spelling, "autocorrect"),
		u.settingRow(p, nil, "check_before_send"), u.settingRow(p, nil, "rare_before_send"),
		func(gtx C) D {
			return u.row(gtx,
				rigid(func(gtx C) D { return u.button(gtx, &p.find, "Find dictionaries for what I write", !p.busy, false) }),
				rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
				grow(1, u.detail("reads every message kept here for its languages, and offers what they need")),
			)
		},
		u.section("Completion"), u.settingRow(p, nil, "complete"), u.settingRow(p, nil, "complete_ghost"), u.settingRow(p, &completion, "complete_scope"),
	), slices.Concat(u.profileRows(), u.windowRows(p), u.themeRows(p), u.placeIconRows(p), u.bridgeRows(p), u.accountsRows(), u.devicesRows())...)
	if picksFiles {
		rows = append(rows, u.importRows()...)
	}
	return rows
}

// section starts a section of the page: a rule across it, then its title.
func (u *ui) section(title string) layout.Widget {
	return func(gtx C) D {
		return layout.Inset{Top: unit.Dp(22), Bottom: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
			size := image.Pt(gtx.Constraints.Max.X, gtx.Dp(2))
			paint.FillShape(gtx.Ops, u.pal.border, clip.Rect{Max: size}.Op())
			l := material.H6(u.th, title)
			l.Font.Weight, l.Color = font.Bold, u.pal.accent
			return layout.Inset{Top: unit.Dp(14)}.Layout(gtx, l.Layout)
		})
	}
}

// detail is a line in the muted color.
func (u *ui) detail(text string) layout.Widget {
	return func(gtx C) D {
		l := material.Body2(u.th, text)
		l.Color = u.pal.muted
		return l.Layout(gtx)
	}
}

// cell is one part of a settings row: drawn at its own width, or with weight > 0
// sharing what the row leaves.
type cell struct {
	w      layout.Widget
	weight float32
}

func rigid(w layout.Widget) cell                { return cell{w: w} }
func grow(weight float32, w layout.Widget) cell { return cell{w: w, weight: weight} }

// column is one column of a category's rows, made anew each frame. A row joins it (with
// ui.in) as the page's rows are listed, before any is drawn, so it is as wide as its
// widest cell whether or not that one is scrolled into view.
type column struct {
	cells []layout.Widget
	width int // 0 until a row of it is drawn
}

// A column grows to columnMax dp at most, a longer cell wrapping in it, and columnGap dp
// follow it.
const (
	columnMax = 400
	columnGap = 12
)

// in is w as a cell of col, so what follows it in each of col's rows starts at one x. A
// phone's rows have no columns: there it is w alone.
func (u *ui) in(col *column, w layout.Widget) layout.Widget {
	if u.narrow {
		return w
	}
	col.cells = append(col.cells, w)
	return func(gtx C) D {
		gtx.Constraints.Min.X = 0
		if col.width == 0 {
			mgtx := gtx.Disabled()
			mgtx.Constraints.Max.X = gtx.Dp(columnMax)
			for _, c := range col.cells {
				m := op.Record(gtx.Ops)
				col.width = max(col.width, c(mgtx).Size.X)
				m.Stop() // measured, not drawn
			}
		}
		gap := gtx.Dp(columnGap)
		gtx.Constraints.Max.X = max(0, min(col.width, gtx.Constraints.Max.X-gap))
		dims := w(gtx)
		dims.Size.X = gtx.Constraints.Max.X + gap
		return dims
	}
}

// short keeps w, an input that fills the width it is given, to 320 dp of a wide window.
func (u *ui) short(w layout.Widget) layout.Widget {
	if u.narrow {
		return w
	}
	return func(gtx C) D {
		gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(320))
		gtx.Constraints.Min.X = min(gtx.Constraints.Min.X, gtx.Constraints.Max.X)
		return w(gtx)
	}
}

// detailRow is a row of a name in col, a detail and a control: the control beside the
// name and the detail after it, or on a phone the detail on a line between them.
func (u *ui) detailRow(col *column, name, detail string, control layout.Widget) layout.Widget {
	label, about := u.in(col, material.Body1(u.th, name+"  ").Layout), u.detail(detail)
	return func(gtx C) D {
		if u.narrow {
			return u.row(gtx, rigid(label), grow(1, about), rigid(control))
		}
		return u.row(gtx, rigid(label), rigid(control), rigid(layout.Spacer{Width: unit.Dp(columnGap)}.Layout), grow(1, about))
	}
}

// row lays cells side by side, centered on one line; a phone's row wraps instead.
func (u *ui) row(gtx C, cells ...cell) D {
	if u.narrow {
		return wrap(gtx, cells)
	}
	children := make([]layout.FlexChild, len(cells))
	for i, c := range cells {
		children[i] = layout.Rigid(c.w)
		if c.weight > 0 {
			children[i] = layout.Flexed(c.weight, c.w)
		}
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
}

// wrap lays cells left to right, each on the first line it fits, centered on that line;
// a cell with a weight takes a line of its own, and a gap (no height) never starts one.
// The lines are 4 dp apart.
func wrap(gtx C, cells []cell) D {
	width := gtx.Constraints.Max.X
	type part struct {
		call op.CallOp
		size image.Point
	}
	var line []part
	var lineW, y, w int
	flush := func() {
		if y > 0 {
			y += gtx.Dp(4) // apart, as a tap target needs
		}
		h := 0
		for _, p := range line {
			h = max(h, p.size.Y)
		}
		x := 0
		for _, p := range line {
			t := op.Offset(image.Pt(x, y+(h-p.size.Y)/2)).Push(gtx.Ops)
			p.call.Add(gtx.Ops)
			t.Pop()
			x += p.size.X
		}
		w, y, line, lineW = max(w, x), y+h, nil, 0
	}
	for _, c := range cells {
		cg := gtx
		cg.Constraints = layout.Constraints{Max: gtx.Constraints.Max}
		if c.weight > 0 {
			cg.Constraints.Min.X = width
		}
		m := op.Record(gtx.Ops)
		size := c.w(cg).Size
		call := m.Stop()
		if len(line) > 0 && lineW+size.X > width {
			flush()
		}
		if len(line) == 0 && size.Y == 0 {
			continue
		}
		line, lineW = append(line, part{call, size}), lineW+size.X
	}
	flush()
	return D{Size: image.Pt(w, y)}
}

// settingRow is a flag's row (a click turns it) or a word's (a dropdown of its choices,
// and what the one it holds means), its label in col.
func (u *ui) settingRow(p *settingsPage, col *column, key string) layout.Widget {
	s := deviceSettings[key]
	value := s.get(p.read)
	if s.choices == nil {
		btns := p.buttons(key, 1)
		on, _ := value.(bool)
		return func(gtx C) D { return u.checkRow(gtx, &btns[0], on, s.label) }
	}
	btns := p.buttons(key, len(s.choices))
	labels, on, what := make([]string, len(s.choices)), -1, ""
	for i, c := range s.choices {
		labels[i] = c.word
		if c.word == value {
			on, what = i, c.what
		}
	}
	label := u.in(col, material.Body1(u.th, s.label+"  ").Layout)
	return func(gtx C) D {
		cells := []cell{
			rigid(label),
			rigid(func(gtx C) D { return u.layoutDropdown(gtx, p.drop(key), btns, labels, on, !p.busy) }),
		}
		if what != "" {
			cells = append(cells, rigid(u.detail("  "+what)))
		}
		return u.row(gtx, cells...)
	}
}

// sendButtons is a rule's send, a dropdown of the three, at on.
func (u *ui) sendButtons(gtx C, d *dropdown, btns *[3]widget.Clickable, on int, enabled bool) D {
	return layout.Inset{Right: unit.Dp(4)}.Layout(gtx, func(gtx C) D { return u.layoutDropdown(gtx, d, btns[:], sends[:], on, enabled) })
}

// ruleRows are [[display.read_rule]]: each rule's room and sender, its send and Remove;
// then a new rule's fields.
func (u *ui) ruleRows(p *settingsPage) []layout.Widget {
	rules := p.read.Display.ReadRules
	if len(p.ruleSend) != len(rules) {
		p.ruleSend, p.ruleDrop = make([][3]widget.Clickable, len(rules)), make([]widget.Clickable, len(rules))
	}
	rows := []layout.Widget{u.detail(deviceSettings["read_rules"].label + " (the narrowest that names a room or a sender decides there)")}
	var places, does column
	for i, r := range rules {
		where, from := cmp.Or(r.Match, "any room"), "from anyone"
		if r.Sender != "" {
			from = "from " + r.Sender
		}
		label := u.in(&places, material.Body1(u.th, where+"  "+from).Layout)
		send := u.in(&does, func(gtx C) D {
			return u.sendButtons(gtx, p.drop(fmt.Sprint("rule ", i)), &p.ruleSend[i], sendOf(r), !p.busy)
		})
		rows = append(rows, func(gtx C) D {
			return u.row(gtx,
				grow(1, label),
				rigid(send),
				rigid(func(gtx C) D { return u.button(gtx, &p.ruleDrop[i], "Remove", !p.busy, false) }),
			)
		})
	}
	return append(rows, func(gtx C) D {
		gap := rigid(layout.Spacer{Width: unit.Dp(6)}.Layout)
		return u.row(gtx,
			grow(1, u.short(func(gtx C) D { return u.field(gtx, u.editor(&p.ruleMatch, "room ID, space:, tag: or place:").Layout) })), gap,
			grow(1, u.short(func(gtx C) D { return u.field(gtx, u.editor(&p.ruleSender, "sender ID (empty: anyone)").Layout) })), gap,
			rigid(func(gtx C) D { return u.sendButtons(gtx, p.drop("rule new"), &p.ruleNewBtns, p.ruleNew, true) }),
			rigid(func(gtx C) D { return u.button(gtx, &p.addRule, "Add rule", !p.busy, false) }),
		)
	})
}

// codeRows are [display.emoji] extra: your own :shortcodes:, each with Remove; then a
// new one's fields.
func (u *ui) codeRows(p *settingsPage, col *column) []layout.Widget {
	extra := p.read.Display.Emoji.Extra
	codes := slices.Sorted(maps.Keys(extra))
	if len(p.codeDrop) != len(codes) {
		p.codeDrop = make([]widget.Clickable, len(codes))
	}
	rows := []layout.Widget{u.detail(deviceSettings["emoji_extra"].label)}
	for i, name := range codes {
		label := u.in(col, material.Body1(u.th, ":"+name+":  "+extra[name]).Layout)
		rows = append(rows, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, label),
				layout.Rigid(func(gtx C) D { return u.button(gtx, &p.codeDrop[i], "Remove", !p.busy, false) }),
			)
		})
	}
	return append(rows, func(gtx C) D {
		gap := rigid(layout.Spacer{Width: unit.Dp(6)}.Layout)
		return u.row(gtx,
			grow(1, u.short(func(gtx C) D { return u.field(gtx, u.editor(&p.code, "shortcode").Layout) })), gap,
			grow(1, u.short(func(gtx C) D { return u.field(gtx, u.editor(&p.glyph, "emoji").Layout) })), gap,
			rigid(func(gtx C) D { return u.button(gtx, &p.addCode, "Add shortcode", !p.busy, false) }),
		)
	})
}

// paletteRows are [display.reactions] static: the emoji the quick palette starts from,
// each with ×; then a new one's field.
func (u *ui) paletteRows(p *settingsPage) []layout.Widget {
	static := p.read.Display.Reactions.Static
	if len(p.paletteDrop) != len(static) {
		p.paletteDrop = make([]widget.Clickable, len(static))
	}
	return []layout.Widget{
		u.detail(deviceSettings["reactions_static"].label + " (none: the built-in ones)"),
		func(gtx C) D {
			cells := make([]cell, 0, len(static))
			for i, e := range static {
				cells = append(cells, rigid(func(gtx C) D {
					return layout.Inset{Right: unit.Dp(4)}.Layout(gtx, func(gtx C) D { return u.button(gtx, &p.paletteDrop[i], e+" ×", !p.busy, false) })
				}))
			}
			return u.row(gtx, cells...)
		},
		func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, u.short(func(gtx C) D { return u.field(gtx, u.editor(&p.paletteNew, "emoji").Layout) })),
				layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
				layout.Rigid(func(gtx C) D { return u.button(gtx, &p.addPalette, "Add", !p.busy, false) }),
			)

		},
	}
}

// windowRows are This window's: kept by the window alone (scale.json), its text size and,
// where they are side by side, its columns.
func (u *ui) windowRows(p *settingsPage) []layout.Widget {
	scale := u.scale.get().valid()
	var col column
	size := u.in(&col, material.Body1(u.th, "Text size  ").Layout)
	rows := []layout.Widget{
		u.section("This window"),
		u.detail("Kept by this window alone, not in device.toml. ctrl+= and ctrl+- zoom it, ctrl+0 sets it back."),
		func(gtx C) D {
			labels, on := make([]string, len(fontSizes)), -1
			for i, px := range fontSizes {
				labels[i] = fmt.Sprintf("%d px", px)
				if px == defaultScale.FontSize {
					labels[i] += " (the default)"
				}
				if px == scale.FontSize {
					on = i
				}
			}
			return u.row(gtx, rigid(size),
				rigid(func(gtx C) D { return u.layoutDropdown(gtx, p.drop("size"), p.sizes[:], labels, on, true) }))
		},
	}
	if u.narrow {
		return rows
	}
	list := u.in(&col, material.Body1(u.th, "Room list width  ").Layout)
	return append(rows,
		func(gtx C) D {
			labels := make([]string, len(roomListWidths))
			for i, w := range roomListWidths {
				labels[i] = fmt.Sprint(w)
				if w == defaultScale.RoomList {
					labels[i] += " (the default)"
				}
			}
			on := slices.Index(roomListWidths[:], scale.RoomList)
			return u.row(gtx, rigid(list),
				rigid(func(gtx C) D { return u.layoutDropdown(gtx, p.drop("room list"), p.widths[:], labels, on, true) }))
		},
		func(gtx C) D {
			return u.checkRow(gtx, &p.iconsOnly, scale.SpaceIcons, "Spaces as icons only")
		})
}
