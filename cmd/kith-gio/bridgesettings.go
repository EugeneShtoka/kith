//go:build gio

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/api"
	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
)

// The settings page's bridge settings, as the desktop's (BridgeSettings.tsx, config.ts):
// config.toml's, every device's, as kithd lists them (ConfigSettings), each set at once
// over the file as the page read it (SetConfigSetting at its revision). Told the file
// changed since, the page reads the settings again and sets its one onto them, unless
// that setting was changed meanwhile: then the other writer's value is kept and the page
// says so. A key the mesh's bridges wrote concurrently is marked as the TUI marks it. The
// page reads them again on every config change; a read started before a change of the
// page's own is dropped, as it shows the file from before it.

// bridgeGroups are the TUI's settings groups, in its order, by its names.
var bridgeGroups = [][2]string{
	{"notifications", "Notifications"}, {"names", "Names"}, {"display", "Messages"},
	{"rooms", "Rail and room list"}, {"composer", "Composer"}, {"media", "Images and media"},
	{"emoji", "Emoji and reactions"}, {"look", "Look"}, {"spelling", "Spelling"},
	{"completion", "Completion"}, {"assist", "Assistant"}, {"codes", "Codes and clipboard"},
	{"filters", "Filters"}, {"agent", "AI agent access"}, {"networks", "Accounts and networks"},
	{"advanced", "Commands, logs and schedule"},
}

// conflictNote is what a setting the mesh's bridges disagree on says, as the TUI's.
const conflictNote = " · bridges disagree: kith config conflicts"

// bridgeView is the page's bridge settings: as kithd last answered (nil until it does),
// what the page says of them, and each row's widgets by its path.
type bridgeView struct {
	read  *v1.ConfigSettingsResponse
	note  string
	reads int // counts reads and changes begun: a read answered after a later one is dropped
	rows  map[string]*bridgeRow
}

// bridgeRow is one setting's widgets.
type bridgeRow struct {
	choices     []widget.Clickable // a toggle's one, a choice's each
	pick        dropdown           // a choice's
	entry       widget.Editor      // a typed setting's, a list's entry to add
	shownEntry  string             // what entry was last filled with
	problem     string             // why what was typed is not taken
	drop        []widget.Clickable // a list's entries'
	reset, what widget.Clickable
	showDoc     bool
}

// row is path's widgets, made on first use.
func (b *bridgeView) row(path string) *bridgeRow {
	if b.rows == nil {
		b.rows = map[string]*bridgeRow{}
	}
	r := b.rows[path]
	if r == nil {
		r = &bridgeRow{}
		singleLine(&r.entry, "")
		b.rows[path] = r
	}
	return r
}

// configValueAt is what the file sets path to; nil where it sets nothing, or path is not
// listed.
func configValueAt(read *v1.ConfigSettingsResponse, path string) *v1.ConfigValue {
	for _, s := range read.GetSettings() {
		if s.GetPath() == path {
			return s.GetValue()
		}
	}
	return nil
}

// sameConfig is whether two values say the same: both unset, or equal (a list in order).
func sameConfig(a, b *v1.ConfigValue) bool {
	if a == nil || b == nil {
		return a == b
	}
	switch x := a.GetValue().(type) {
	case *v1.ConfigValue_Flag:
		y, ok := b.GetValue().(*v1.ConfigValue_Flag)
		return ok && x.Flag == y.Flag
	case *v1.ConfigValue_Number:
		y, ok := b.GetValue().(*v1.ConfigValue_Number)
		return ok && x.Number == y.Number
	case *v1.ConfigValue_Text:
		y, ok := b.GetValue().(*v1.ConfigValue_Text)
		return ok && x.Text == y.Text
	case *v1.ConfigValue_List:
		y, ok := b.GetValue().(*v1.ConfigValue_List)
		return ok && slices.Equal(x.List.GetEntries(), y.List.GetEntries())
	}
	return b.GetValue() == nil
}

// withSetting is read with one setting as kithd answered it after a write, at the file's
// new revision.
func withSetting(read *v1.ConfigSettingsResponse, written *v1.SetConfigSettingResponse) *v1.ConfigSettingsResponse {
	out := &v1.ConfigSettingsResponse{Revision: written.GetRevision(), Settings: slices.Clone(read.GetSettings())}
	for i, s := range out.GetSettings() {
		if s.GetPath() == written.GetSetting().GetPath() {
			out.Settings[i] = written.GetSetting()
		}
	}
	return out
}

// changeConfigSetting sets path to now (nil clears it), changed from what the page showed
// (shown), at shown's revision. Told the file changed since, it reads the settings again:
// if path still holds what the page showed, the change is set onto the file as it is now,
// at most changeTries times; if another writer changed path, theirs is kept (kept true). A
// failure other than the file changing, or the last try's, is returned.
func (u *ui) changeConfigSetting(ctx context.Context, shown *v1.ConfigSettingsResponse, path string, now *v1.ConfigValue) (read *v1.ConfigSettingsResponse, kept bool, err error) {
	was := configValueAt(shown, path)
	read = shown
	for tries := 1; ; tries++ {
		at := configValueAt(read, path)
		if sameConfig(at, now) {
			return read, false, nil
		}
		if !sameConfig(at, was) {
			return read, true, nil
		}
		written, err := u.backend.SetConfigSetting(ctx, read.GetRevision(), path, now)
		if err == nil {
			return withSetting(read, written), false, nil
		}
		if !errors.Is(err, api.ErrConfigMoved) || tries >= changeTries {
			return nil, false, fmt.Errorf("setting %s: %w", path, err)
		}
		if read, err = u.backend.ConfigSettings(ctx); err != nil {
			return nil, false, fmt.Errorf("reading the bridge's settings: %w", err)
		}
	}
}

// readBridge reads the bridge's settings for p's page; an answer to a read or change
// begun since is newer, and this one is dropped.
func (u *ui) readBridge(ctx context.Context, p *settingsPage) {
	u.mu.Lock()
	p.bridge.reads++
	mine := p.bridge.reads
	u.mu.Unlock()
	read, err := u.backend.ConfigSettings(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	defer u.w.Invalidate()
	if p.bridge.reads != mine {
		return
	}
	if err != nil {
		p.bridge.note = "Could not read the bridge's settings: " + err.Error()
		return
	}
	p.bridge.read = read
}

// changeBridge sets path to now (nil clears it) as changeConfigSetting does; the page
// shows the settings as kithd then holds them.
func (u *ui) changeBridge(ctx context.Context, path string, now *v1.ConfigValue) {
	p := u.settings
	if p == nil || p.busy || p.bridge.read == nil {
		return
	}
	p.busy, p.bridge.note = true, ""
	p.bridge.reads++ // a read under way shows the file from before this change
	shown := p.bridge.read
	go func() {
		read, kept, err := u.changeConfigSetting(ctx, shown, path, now)
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		p.busy = false
		if err != nil {
			p.bridge.note = err.Error()
			return
		}
		p.bridge.read = read
		if kept {
			p.bridge.note = path + " was changed elsewhere meanwhile: it is shown as it is now, and yours was not set."
		}
	}()
}

// inForce is a setting's value in force: the file's, else its default; nil for neither.
func inForce(s *v1.ConfigSetting) *v1.ConfigValue {
	if s.GetValue() != nil {
		return s.GetValue()
	}
	return s.GetFallback()
}

// bounds is what a number setting may be, in words ("from 1 to 5"); "" for any.
func bounds(s *v1.ConfigSetting) string {
	if s.GetKind() != v1.ConfigSettingKind_CONFIG_SETTING_KIND_NUMBER {
		return ""
	}
	switch {
	case s.Least != nil && s.Most != nil:
		return fmt.Sprintf("from %d to %d", s.GetLeast(), s.GetMost())
	case s.Least != nil:
		return fmt.Sprintf("%d or more", s.GetLeast())
	case s.Most != nil:
		return fmt.Sprintf("%d or less", s.GetMost())
	}
	return ""
}

// settingLine is a setting's bounds and whether the bridges disagree on it; "" for
// neither.
func settingLine(s *v1.ConfigSetting) string {
	line := bounds(s)
	if s.GetConflict() {
		line = strings.TrimPrefix(line+conflictNote, " · ")
	}
	return line
}

// reflowed is a setting's doc, broken by hand for a terminal's width, for a page that
// wraps it itself: a paragraph's lines are one, a list item (a line indented by up to
// four spaces) starts its own and takes in the deeper-indented lines under it, and the
// spaces that lined up columns are one.
func reflowed(doc string) string {
	paras := strings.Split(doc, "\n\n")
	for i, para := range paras {
		var lines []string
		for l := range strings.SplitSeq(para, "\n") {
			indent := len(l) - len(strings.TrimLeft(l, " "))
			words := strings.Join(strings.Fields(l), " ")
			switch {
			case words == "":
			case len(lines) > 0 && (indent == 0 || indent > 4):
				lines[len(lines)-1] += " " + words
			default:
				lines = append(lines, words)
			}
		}
		paras[i] = strings.Join(lines, "\n")
	}
	return strings.Join(paras, "\n\n")
}

// typedConfig is what the page sets for a typed entry: a whole number within the
// setting's bounds, a length of time as Go writes one, or text; nil (clear) for nothing
// typed. problem says why an entry is not one.
func typedConfig(s *v1.ConfigSetting, entry string) (v *v1.ConfigValue, problem string) {
	t := strings.TrimSpace(entry)
	if t == "" {
		return nil, ""
	}
	switch s.GetKind() {
	case v1.ConfigSettingKind_CONFIG_SETTING_KIND_NUMBER:
		n, err := strconv.ParseInt(t, 10, 64)
		if err != nil {
			return nil, t + " is not a whole number"
		}
		if (s.Least != nil && n < s.GetLeast()) || (s.Most != nil && n > s.GetMost()) {
			return nil, t + " is not " + bounds(s)
		}
		return &v1.ConfigValue{Value: &v1.ConfigValue_Number{Number: n}}, ""
	case v1.ConfigSettingKind_CONFIG_SETTING_KIND_DURATION:
		if d, err := time.ParseDuration(t); err != nil || d < 0 {
			return nil, t + " is not a length of time: write 90s, 10m or 1h30m"
		}
		return &v1.ConfigValue{Value: &v1.ConfigValue_Text{Text: t}}, ""
	case v1.ConfigSettingKind_CONFIG_SETTING_KIND_UNSPECIFIED, v1.ConfigSettingKind_CONFIG_SETTING_KIND_TOGGLE,
		v1.ConfigSettingKind_CONFIG_SETTING_KIND_CHOICE, v1.ConfigSettingKind_CONFIG_SETTING_KIND_TEXT,
		v1.ConfigSettingKind_CONFIG_SETTING_KIND_LIST:
	}
	return &v1.ConfigValue{Value: &v1.ConfigValue_Text{Text: entry}}, ""
}

// listOf is a list value of entries.
func listOf(entries []string) *v1.ConfigValue {
	return &v1.ConfigValue{Value: &v1.ConfigValue_List{List: &v1.ConfigList{Entries: entries}}}
}

// choicesOf are the values a choice setting's row offers: the file's own first, where it
// is none of them.
func choicesOf(s *v1.ConfigSetting) []string {
	var out []string
	for _, c := range s.GetChoices() {
		out = append(out, c.GetValue())
	}
	if now := inForce(s).GetText(); !slices.Contains(out, now) {
		out = append([]string{now}, out...)
	}
	return out
}

// bridgeClicks acts on the bridge settings' rows before the page is drawn.
func (u *ui) bridgeClicks(ctx context.Context, gtx C, p *settingsPage) {
	for _, s := range p.bridge.read.GetSettings() {
		r := p.bridge.rows[s.GetPath()]
		if r == nil {
			continue // not drawn yet
		}
		path := s.GetPath()
		if r.reset.Clicked(gtx) {
			u.changeBridge(ctx, path, nil)
		}
		if r.what.Clicked(gtx) {
			r.showDoc = !r.showDoc
		}
		u.controlClicks(ctx, gtx, s, r)
	}
}

// controlClicks acts on one setting's control.
func (u *ui) controlClicks(ctx context.Context, gtx C, s *v1.ConfigSetting, r *bridgeRow) {
	path := s.GetPath()
	switch s.GetKind() {
	case v1.ConfigSettingKind_CONFIG_SETTING_KIND_TOGGLE:
		if len(r.choices) > 0 && r.choices[0].Clicked(gtx) {
			u.changeBridge(ctx, path, &v1.ConfigValue{Value: &v1.ConfigValue_Flag{Flag: !inForce(s).GetFlag()}})
		}
	case v1.ConfigSettingKind_CONFIG_SETTING_KIND_CHOICE:
		words := choicesOf(s)
		for i := range min(len(r.choices), len(words)) {
			if r.choices[i].Clicked(gtx) {
				u.changeBridge(ctx, path, &v1.ConfigValue{Value: &v1.ConfigValue_Text{Text: words[i]}})
				r.pick.open = false
			}
		}
	case v1.ConfigSettingKind_CONFIG_SETTING_KIND_LIST:
		entries := inForce(s).GetList().GetEntries()
		for i := range min(len(r.drop), len(entries)) {
			if r.drop[i].Clicked(gtx) {
				u.changeBridge(ctx, path, listOf(slices.Delete(slices.Clone(entries), i, i+1)))
			}
		}
		if submit, _ := submitted(gtx, &r.entry); submit && strings.TrimSpace(r.entry.Text()) != "" {
			u.changeBridge(ctx, path, listOf(append(slices.Clone(entries), strings.TrimSpace(r.entry.Text()))))
			r.entry.SetText("")
		}
	case v1.ConfigSettingKind_CONFIG_SETTING_KIND_UNSPECIFIED, v1.ConfigSettingKind_CONFIG_SETTING_KIND_NUMBER,
		v1.ConfigSettingKind_CONFIG_SETTING_KIND_DURATION, v1.ConfigSettingKind_CONFIG_SETTING_KIND_TEXT:
		if submit, _ := submitted(gtx, &r.entry); submit {
			v, problem := typedConfig(s, r.entry.Text())
			if r.problem = problem; problem == "" {
				u.changeBridge(ctx, path, v)
			}
		}
	}
}

// bridgeRows are the bridge settings' rows, by the TUI's groups.
func (u *ui) bridgeRows(p *settingsPage) []layout.Widget {
	rows := []layout.Widget{
		func(gtx C) D {
			return layout.Inset{Top: unit.Dp(10)}.Layout(gtx, material.H6(u.th, "Every device's settings").Layout)
		},
		u.detail("The bridge's own (config.toml), shared with the terminal client and every device. Programs, folders, addresses, accounts, keys, the log and what an assistant may reach are set in the terminal client or the file."),
	}
	if p.bridge.note != "" {
		rows = append(rows, u.detail(p.bridge.note))
	}
	if p.bridge.read == nil {
		if p.bridge.note == "" {
			rows = append(rows, u.detail("Reading the bridge's settings"))
		}
		return rows
	}
	settings := p.bridge.read.GetSettings()
	known := func(s *v1.ConfigSetting) bool {
		return slices.ContainsFunc(bridgeGroups, func(g [2]string) bool { return g[0] == s.GetGroup() })
	}
	groups := append(slices.Clone(bridgeGroups), [2]string{"", "Other"})
	for _, g := range groups {
		head := false
		for _, s := range settings {
			if (g[0] == "" && known(s)) || (g[0] != "" && s.GetGroup() != g[0]) {
				continue
			}
			if !head {
				head = true
				rows = append(rows, func(gtx C) D {
					return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, material.Subtitle1(u.th, g[1]).Layout)
				})
			}
			rows = append(rows, u.bridgeRow(p, s)...)
		}
	}
	return rows
}

// bridgeRow is one setting's rows: its control with ? beside it, its bounds and Reset
// when it has them, and what it does once ? is pressed.
func (u *ui) bridgeRow(p *settingsPage, s *v1.ConfigSetting) []layout.Widget {
	r := p.bridge.row(s.GetPath())
	control := u.bridgeControl(p, s, r)
	out := []layout.Widget{func(gtx C) D {
		if s.GetDoc() == "" {
			return control(gtx)
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, control),
			layout.Rigid(func(gtx C) D {
				return layout.Inset{Left: unit.Dp(8)}.Layout(gtx, func(gtx C) D { return u.toolbarIcon(gtx, &r.what, helpIcon, "What it does", r.showDoc) })
			}),
		)
	}}
	line := settingLine(s)
	if line != "" || s.GetValue() != nil {
		out = append(out, func(gtx C) D {
			var cells []cell
			if line != "" {
				cells = append(cells, rigid(func(gtx C) D {
					return layout.Inset{Right: unit.Dp(8)}.Layout(gtx, material.Caption(u.th, line).Layout)
				}))
			}
			if s.GetValue() != nil {
				cells = append(cells, rigid(func(gtx C) D { return u.button(gtx, &r.reset, "Reset", !p.busy, false) }))
			}
			return u.row(gtx, cells...)
		})
	}
	if r.showDoc && s.GetDoc() != "" {
		out = append(out, u.detail(reflowed(s.GetDoc())))
	}
	return out
}

// bridgeControl is a setting's control, by its kind.
func (u *ui) bridgeControl(p *settingsPage, s *v1.ConfigSetting, r *bridgeRow) layout.Widget {
	now := inForce(s)
	button := func(i int, label string, on bool) cell {
		return rigid(func(gtx C) D {
			return layout.Inset{Right: unit.Dp(4)}.Layout(gtx, func(gtx C) D { return u.button(gtx, &r.choices[i], label, !p.busy, on) })
		})
	}
	label := rigid(material.Body1(u.th, s.GetLabel()+"  ").Layout)
	switch s.GetKind() {
	case v1.ConfigSettingKind_CONFIG_SETTING_KIND_TOGGLE:
		r.choices = sized(r.choices, 1)
		mark := "☐ "
		if now.GetFlag() {
			mark = "☑ "
		}
		return func(gtx C) D { return u.row(gtx, button(0, mark+s.GetLabel(), false)) }
	case v1.ConfigSettingKind_CONFIG_SETTING_KIND_CHOICE:
		words := choicesOf(s)
		r.choices = sized(r.choices, len(words))
		labels := make([]string, len(words))
		for i, w := range words {
			labels[i] = cmp.Or(w, "none")
		}
		on := slices.Index(words, now.GetText())
		return func(gtx C) D {
			return u.row(gtx, label, rigid(func(gtx C) D { return u.layoutDropdown(gtx, &r.pick, r.choices, labels, on, !p.busy) }))
		}
	case v1.ConfigSettingKind_CONFIG_SETTING_KIND_LIST:
		entries := now.GetList().GetEntries()
		r.drop = sized(r.drop, len(entries))
		return func(gtx C) D {
			cells := []cell{label}
			for i, e := range entries {
				cells = append(cells, rigid(func(gtx C) D {
					return layout.Inset{Right: unit.Dp(4)}.Layout(gtx, func(gtx C) D { return u.button(gtx, &r.drop[i], e+" ×", !p.busy, false) })
				}))
			}
			cells = append(cells, rigid(func(gtx C) D {
				gtx.Constraints.Min.X, gtx.Constraints.Max.X = gtx.Dp(200), gtx.Dp(200)
				return u.field(gtx, u.editor(&r.entry, "add, then Enter").Layout)
			}))
			return u.row(gtx, cells...)
		}
	case v1.ConfigSettingKind_CONFIG_SETTING_KIND_UNSPECIFIED, v1.ConfigSettingKind_CONFIG_SETTING_KIND_NUMBER,
		v1.ConfigSettingKind_CONFIG_SETTING_KIND_DURATION, v1.ConfigSettingKind_CONFIG_SETTING_KIND_TEXT:
	}
	return u.bridgeEntry(s, r, label)
}

// bridgeEntry is a typed setting's control (a number, a length of time, text), set on
// Enter.
func (u *ui) bridgeEntry(s *v1.ConfigSetting, r *bridgeRow, label cell) layout.Widget {
	shown := ""
	switch x := inForce(s).GetValue().(type) {
	case *v1.ConfigValue_Number:
		shown = strconv.FormatInt(x.Number, 10)
	case *v1.ConfigValue_Text:
		shown = x.Text
	}
	if shown != r.shownEntry {
		r.shownEntry, r.problem = shown, "" // the field follows the file, not what is half typed
		r.entry.SetText(shown)
	}
	hint := map[v1.ConfigSettingKind]string{
		v1.ConfigSettingKind_CONFIG_SETTING_KIND_DURATION: "90s, 10m or 1h30m",
		v1.ConfigSettingKind_CONFIG_SETTING_KIND_NUMBER:   "a whole number",
	}[s.GetKind()]
	hint = cmp.Or(hint, "then Enter")
	return func(gtx C) D {
		cells := []cell{label, rigid(func(gtx C) D {
			gtx.Constraints.Min.X, gtx.Constraints.Max.X = gtx.Dp(220), gtx.Dp(220)
			return u.field(gtx, u.editor(&r.entry, hint).Layout)
		})}
		if r.problem != "" {
			cells = append(cells, rigid(func(gtx C) D {
				return layout.Inset{Left: unit.Dp(8)}.Layout(gtx, material.Caption(u.th, r.problem).Layout)
			}))
		}
		return u.row(gtx, cells...)

	}
}

// sized is cs with n clickables, kept where it has them already.
func sized(cs []widget.Clickable, n int) []widget.Clickable {
	if len(cs) != n {
		return make([]widget.Clickable, n)
	}
	return cs
}
