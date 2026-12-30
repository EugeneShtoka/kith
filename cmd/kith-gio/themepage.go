//go:build gio

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"maps"
	"slices"
	"strings"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/api"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// The settings page's Theme, as the desktop's (ThemeRow.tsx, theme.ts changeTheme): the
// mode (as the system is, light or dark), how faces are drawn, each mode's colors, each
// account's and each picked person's. A key is every device's (the bridge's config,
// written through kithd) unless its "only this device" is on (device.toml, over every
// device's); Reset takes it out of the file it is in. A change is written over the file
// as the page read it, read again and written onto when another writer changed it since,
// unless that writer changed the same key there: then theirs is kept and the page says so.

// themeLayers is the theme as the page read it: every device's (the bridge's config, and
// its revision) and this device's (device.toml, and its revision).
type themeLayers struct {
	shared    config.Config
	sharedRev string
	own       config.Device
	ownRev    string
}

// layer is what own's file (this device's, else every device's) holds of key, "" for
// nothing.
func (t themeLayers) layer(key string, own bool) string {
	l := t.shared.GUI.Theme
	if own {
		l = t.own.GUI.Theme
	}
	v, _ := l.Get(key)
	return v
}

// value is key as the window draws it: this device's, else every device's.
func (t themeLayers) value(key string) string {
	return cmp.Or(t.layer(key, true), t.layer(key, false))
}

// ownsKey is whether this device's file sets key: its row writes there.
func (t themeLayers) ownsKey(key string) bool { return t.layer(key, true) != "" }

// readLayers reads both files afresh.
func (u *ui) readLayers(ctx context.Context) (themeLayers, error) {
	snap, err := u.backend.GetConfig(ctx)
	if err != nil {
		return themeLayers{}, fmt.Errorf("reading the bridge's config: %w", err)
	}
	dev, rev, err := config.ReadDevice(u.devicePath)
	if err != nil {
		return themeLayers{}, fmt.Errorf("reading the device file: %w", err)
	}
	return themeLayers{shared: snap.Config, sharedRev: snap.Revision, own: dev, ownRev: rev}, nil
}

// writeKey writes key = now into own's file over base, refused (config.ErrDeviceChanged,
// api.ErrConfigMoved) when that file changed since base read it; it returns base with
// that file as written.
func (u *ui) writeKey(ctx context.Context, base themeLayers, key string, own bool, now string) (themeLayers, error) {
	return u.writeKeys(ctx, base, map[string]string{key: now}, own)
}

// writeKeys writes each of keys (a path's value) into own's file over base, as writeKey
// writes one; none writes nothing.
func (u *ui) writeKeys(ctx context.Context, base themeLayers, keys map[string]string, own bool) (themeLayers, error) {
	if len(keys) == 0 {
		return base, nil
	}
	set := func(l *config.GUITheme) {
		for key, now := range keys {
			l.Set(key, now)
		}
	}
	if own {
		dev, rev, err := config.UpdateDeviceAt(u.devicePath, base.ownRev, func(file config.Device) (config.Device, error) {
			set(&file.GUI.Theme)
			return file, setup.ValidateDevice(file)
		})
		if err != nil {
			return themeLayers{}, fmt.Errorf("writing the device file: %w", err)
		}
		base.own, base.ownRev = dev, rev
		return base, nil
	}
	cfg := base.shared.Clone()
	set(&cfg.GUI.Theme)
	if err := setup.GUITheme(cfg.GUI.Theme); err != nil {
		return themeLayers{}, fmt.Errorf("the bridge's config: %w", err)
	}
	rev, err := u.backend.UpdateConfig(ctx, base.sharedRev, cfg)
	if err != nil {
		return themeLayers{}, fmt.Errorf("writing the bridge's config: %w", err)
	}
	base.shared, base.sharedRev = cfg, rev
	return base, nil
}

// changeLayers writes key = now in own's file, changed from what the page showed
// (shown). Told that file changed since, it reads both again: if the file still holds
// what the page showed of key, the change is written onto it as it is now, at most
// changeTries times; if another writer changed key there, theirs is kept (kept true). A
// failure other than the file changing, or the last try's, is returned.
func (u *ui) changeLayers(ctx context.Context, shown themeLayers, key string, own bool, now string) (read themeLayers, kept bool, err error) {
	was := shown.layer(key, own)
	read = shown
	for tries := 1; ; tries++ {
		if read.layer(key, own) == now {
			return read, false, nil
		}
		if read.layer(key, own) != was {
			return read, true, nil
		}
		written, err := u.writeKey(ctx, read, key, own, now)
		if err == nil {
			return written, false, nil
		}
		moved := errors.Is(err, config.ErrDeviceChanged) || errors.Is(err, api.ErrConfigMoved)
		if !moved || tries >= changeTries {
			return themeLayers{}, false, err
		}
		if read, err = u.readLayers(ctx); err != nil {
			return themeLayers{}, false, err
		}
	}
}

// themeLabel is what the page calls key in what it says of a change.
func themeLabel(key string) string {
	table, rest, _ := strings.Cut(key, ".")
	switch table {
	case "mode":
		return "The mode"
	case "faces":
		return "How faces are drawn"
	case "light", "dark":
		return "The " + table + " " + rest + " color"
	case config.GUIThemeAccounts:
		return "The color of account " + rest
	}
	return "The color of " + rest
}

// themeView is the page's Theme while it is read and shown: every device's config
// (sharedRead false until kithd answers), the accounts kithd serves, and each row's
// widgets by its key.
type themeView struct {
	sharedRead bool
	shared     config.Config
	sharedRev  string
	accounts   []domain.Account
	rows       map[string]*themeRow
}

// themeRow is one key's widgets: its value's field (a color's) or choices (the mode's,
// faces'), "only this device" and Reset.
type themeRow struct {
	field       widget.Editor
	shownValue  string // the value the field was last filled with
	choices     []widget.Clickable
	pick        dropdown // the mode's or faces' choices
	only, reset widget.Clickable
	picker      colorPicker // a color's: its swatch opens it
}

// row is key's widgets, made on first use.
func (t *themeView) row(key string) *themeRow {
	if t.rows == nil {
		t.rows = map[string]*themeRow{}
	}
	r := t.rows[key]
	if r == nil {
		r = &themeRow{}
		singleLine(&r.field, "")
		t.rows[key] = r
	}
	return r
}

// readTheme reads every device's theme and the accounts for p's Theme.
func (u *ui) readTheme(ctx context.Context, p *settingsPage) {
	snap, err := u.backend.GetConfig(ctx)
	accounts, aerr := u.backend.Accounts(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	defer u.w.Invalidate()
	if err != nil {
		p.themeNote = "Could not read the theme: " + err.Error()
		return
	}
	if aerr == nil {
		p.theme.accounts = accounts
	}
	p.theme.shared, p.theme.sharedRev, p.theme.sharedRead = snap.Config, snap.Revision, true
}

// layers is the theme as p shows it.
func (p *settingsPage) layers() themeLayers {
	return themeLayers{shared: p.theme.shared, sharedRev: p.theme.sharedRev, own: p.read, ownRev: p.rev}
}

// changeTheme writes key = now in own's file, as changeLayers does; the page and what the
// window draws by follow.
func (u *ui) changeTheme(ctx context.Context, key string, own bool, now string) {
	p := u.settings
	if p == nil || p.busy || !p.loaded || !p.theme.sharedRead {
		return
	}
	if err := setup.GUIThemeValue(key, now); err != nil {
		p.themeNote = err.Error()
		return
	}
	p.busy, p.themeNote = true, ""
	shown := p.layers()
	go func() {
		read, kept, err := u.changeLayers(ctx, shown, key, own, now)
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		p.busy = false
		if err != nil {
			p.themeNote = themeLabel(key) + " could not be changed: " + err.Error()
			return
		}
		p.theme.shared, p.theme.sharedRev, p.read, p.rev = read.shared, read.sharedRev, read.own, read.ownRev
		if kept {
			p.themeNote = themeLabel(key) + " was changed elsewhere meanwhile: it is shown as it is now, and yours was not written."
		}
		drawn := read.own.Clone()
		drawn.Keys.FillDefaults()
		u.useSettings(themeFrom(read.shared.GUI.Theme, read.own.GUI.Theme, u.pal.themes, u.pal.scheme), drawn)
	}()
}

// themeClicks acts on the Theme's rows before the page is drawn.
func (u *ui) themeClicks(ctx context.Context, gtx C, p *settingsPage) {
	u.themeFileClicks(ctx, gtx, p)
	t := p.layers()
	for key, r := range p.theme.rows {
		own := t.ownsKey(key)
		if r.only.Clicked(gtx) {
			// On, this device keeps the value it draws by; off, its own goes.
			now := ""
			if !own {
				now = cmp.Or(t.value(key), builtInValue(key))
				if words := u.themeChoices(key); now == "" && len(words) > 0 {
					now = words[0]
				}
			}
			u.changeTheme(ctx, key, true, now)
		}
		if r.reset.Clicked(gtx) {
			u.changeTheme(ctx, key, own, "")
		}
		if submit, _ := submitted(gtx, &r.field); submit {
			u.changeTheme(ctx, key, own, strings.TrimSpace(r.field.Text()))
		}
		u.pickerClicks(ctx, gtx, key, own, cmp.Or(t.value(key), builtInValue(key), "#808080"), &r.picker)
		for i := range r.choices {
			if r.choices[i].Clicked(gtx) {
				u.changeTheme(ctx, key, own, u.themeChoices(key)[i])
				r.pick.open = false
			}
		}
	}
}

// themeFileClicks acts on the Theme's import and gallery.
func (u *ui) themeFileClicks(ctx context.Context, gtx C, p *settingsPage) {
	f := &p.themeFiles
	if f.importBtn.Clicked(gtx) {
		u.importTheme(ctx, p)
	}
	if f.exportBtn.Clicked(gtx) {
		name, text := themeExport(u.pal)
		u.exportFile(ctx, p, name+".toml", text)
	}
	if f.everythingBtn.Clicked(gtx) {
		u.exportFile(ctx, p, "kith-theme-everything.toml", everythingExport(u.pal))
	}
	if f.galleryBtn.Clicked(gtx) {
		if f.gallery == nil {
			f.gallery = &themeGallery{}
			go u.readGallery(ctx, p, f.gallery)
		} else {
			f.gallery = nil
		}
	}
	if g := f.gallery; g != nil {
		for i := range g.entries {
			if g.entries[i].add.Clicked(gtx) {
				u.addFromGallery(ctx, p, &g.entries[i])
			}
		}
	}
}

// themeChoices are the words the mode or faces (key) takes: the mode's own, then the
// names of the theme files kithd serves; none for another key.
func (u *ui) themeChoices(key string) []string {
	switch key {
	case "mode":
		out := config.GUIThemeModes()
		for _, name := range slices.Sorted(maps.Keys(u.pal.themes)) {
			if !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
		return out
	case "faces":
		return config.GUIThemeFaces()
	}
	return nil
}

// builtInValue is what key draws as with none picked: a role's built-in color.
func builtInValue(key string) string {
	mode, role, _ := strings.Cut(key, ".")
	return builtIn[mode][role]
}

// themeRows are the Theme's rows: mode, faces, each mode's roles, the accounts and the
// people picked.
func (u *ui) themeRows(p *settingsPage) []layout.Widget {
	rows := []layout.Widget{
		u.section("Theme"),
		u.detail(`Every device's, kept in the bridge's config. A row with "only this device" on is kept in this device's device.toml instead, over every device's.`),
	}
	if p.themeNote != "" {
		rows = append(rows, u.detail(p.themeNote))
	}
	if !p.theme.sharedRead {
		if p.themeNote == "" {
			rows = append(rows, u.detail("Reading the theme"))
		}
		return rows
	}
	t := p.layers()
	var labels, picks, accounts, others column
	rows = append(rows, u.themeChoiceRow(p, t, &labels, &picks, "mode", "Mode"), u.themeChoiceRow(p, t, &labels, &picks, "faces", "Faces"))
	rows = append(rows, u.themeFileRows(p)...)
	for _, mode := range []string{"light", "dark"} {
		rows = append(rows, u.heading(strings.ToUpper(mode[:1])+mode[1:]+" colors"))
		for _, g := range roleGroups {
			rows = append(rows, u.subheading(g.title))
			var roles column
			for _, r := range g.roles {
				rows = append(rows, u.colorRow(p, t, &roles, mode+"."+r.role, r.name, r.about))
			}
		}
	}
	rows = append(rows, u.heading("Accounts"))
	shownAccounts := map[string]bool{}
	for _, a := range p.theme.accounts {
		key := config.GUIThemeAccounts + "." + string(a.On)
		shownAccounts[key] = true
		rows = append(rows, u.colorRow(p, t, &accounts, key, string(a.Network)+" "+a.Name, ""))
	}
	var people []string
	for _, key := range slices.Concat(t.shared.GUI.Theme.Keys(), t.own.GUI.Theme.Keys()) {
		switch {
		case strings.HasPrefix(key, config.GUIThemeAccounts+".") && !shownAccounts[key]:
			shownAccounts[key] = true // an account kithd no longer serves
			rows = append(rows, u.colorRow(p, t, &accounts, key, strings.TrimPrefix(key, config.GUIThemeAccounts+"."), ""))
		case strings.HasPrefix(key, config.GUIThemePeople+".") && !slices.Contains(people, key):
			people = append(people, key)
		}
	}
	slices.Sort(people)
	rows = append(rows, u.heading("People"))
	if len(people) == 0 {
		rows = append(rows, u.detail("None picked."))
	}
	for _, key := range people {
		rows = append(rows, u.colorRow(p, t, &others, key, strings.TrimPrefix(key, config.GUIThemePeople+"."), ""))
	}
	return rows
}

// themeFileRows are the Theme's import and gallery buttons and, once asked, the
// gallery's themes, each with its Add.
func (u *ui) themeFileRows(p *settingsPage) []layout.Widget {
	f := &p.themeFiles
	gap := rigid(layout.Spacer{Width: unit.Dp(6)}.Layout)
	rows := []layout.Widget{func(gtx C) D {
		return u.row(gtx,
			rigid(func(gtx C) D { return u.button(gtx, &f.importBtn, "Import a theme file", true, false) }), gap,
			rigid(func(gtx C) D { return u.button(gtx, &f.galleryBtn, "Theme gallery", true, f.gallery != nil) }), gap,
			rigid(func(gtx C) D { return u.button(gtx, &f.exportBtn, "Export theme", true, false) }), gap,
			rigid(func(gtx C) D { return u.button(gtx, &f.everythingBtn, "Export everything", true, false) }),
		)
	}}
	g := f.gallery
	switch {
	case g == nil:
	case !g.read:
		rows = append(rows, u.detail("Reading the gallery"))
	case len(g.entries) == 0:
		rows = append(rows, u.detail("The gallery has no themes."))
	}
	if g != nil {
		var names column
		for i := range g.entries {
			e := &g.entries[i]
			name := u.in(&names, material.Body1(u.th, e.name+"  ").Layout)
			label := "Add"
			if _, ok := u.pal.themes[e.name]; ok {
				label = "Update"
			}
			rows = append(rows, func(gtx C) D {
				return u.row(gtx, rigid(name), rigid(func(gtx C) D { return u.button(gtx, &e.add, label, true, false) }))
			})
		}
	}
	return rows
}

// themeTail is a row's "only this device" and, where its file sets the key, Reset.
func (u *ui) themeTail(p *settingsPage, t themeLayers, key string, r *themeRow) []cell {
	own := t.ownsKey(key)
	out := []cell{rigid(func(gtx C) D {
		return layout.Inset{Left: unit.Dp(8)}.Layout(gtx, func(gtx C) D { return u.checkButton(gtx, &r.only, own, !p.busy, "only this device") })
	})}
	if t.layer(key, own) != "" {
		label := "Reset"
		if own {
			label = "Reset here"
		}
		out = append(out, rigid(func(gtx C) D {
			return layout.Inset{Left: unit.Dp(4)}.Layout(gtx, func(gtx C) D { return u.button(gtx, &r.reset, label, !p.busy, false) })
		}))
	}
	return out
}

// themeChoiceRow is the mode's or faces' row: a dropdown of its words, at the one it holds.
func (u *ui) themeChoiceRow(p *settingsPage, t themeLayers, labels, picks *column, key, label string) layout.Widget {
	r := p.theme.row(key)
	words := u.themeChoices(key)
	if len(r.choices) != len(words) {
		r.choices = make([]widget.Clickable, len(words))
	}
	on := slices.Index(words, cmp.Or(t.value(key), words[0]))
	name := u.in(labels, material.Body1(u.th, label+"  ").Layout)
	pick := u.in(picks, func(gtx C) D {
		return layout.Inset{Right: unit.Dp(4)}.Layout(gtx, func(gtx C) D { return u.layoutDropdown(gtx, &r.pick, r.choices, words, on, !p.busy) })
	})
	return func(gtx C) D {
		cells := []cell{rigid(name), rigid(pick)}
		return u.row(gtx, append(cells, u.themeTail(p, t, key, r)...)...)
	}
}

// colorRow is one color of the theme: a swatch of what it draws as, its value's field
// (#rrggbb; Enter writes it, empty takes it out), "only this device" and Reset. The swatch
// and label are in col.
func (u *ui) colorRow(p *settingsPage, t themeLayers, col *column, key, label, about string) layout.Widget {
	r := p.theme.row(key)
	value := t.value(key)
	if value != r.shownValue {
		r.shownValue = value // the field follows the file, not what is half typed
		r.field.SetText(value)
	}
	drawn := cmp.Or(value, builtInValue(key))
	name := u.in(col, func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				// The swatch opens the picker.
				return r.picker.open.Layout(gtx, func(gtx C) D {
					c, ok := hexColor(drawn)
					if !ok {
						return D{Size: image.Pt(gtx.Dp(26), gtx.Dp(26))}
					}
					return box(gtx, c, 26, 26)
				})
			}),
			layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(material.Body1(u.th, label).Layout),
					layout.Rigid(func(gtx C) D {
						if about == "" {
							return D{}
						}
						l := material.Caption(u.th, about)
						l.Color = u.pal.muted
						return l.Layout(gtx)
					}),
				)
			}),
		)
	})
	line := func(gtx C) D {
		cells := []cell{
			grow(1, name),
			rigid(func(gtx C) D {
				gtx.Constraints.Min.X, gtx.Constraints.Max.X = gtx.Dp(120), gtx.Dp(120)
				return u.field(gtx, u.editor(&r.field, cmp.Or(builtInValue(key), "#rrggbb")).Layout)
			}),
		}
		return u.row(gtx, append(cells, u.themeTail(p, t, key, r)...)...)
	}
	return func(gtx C) D {
		if !r.picker.shown {
			return line(gtx)
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(line),
			layout.Rigid(func(gtx C) D { return u.layoutColorPicker(gtx, &r.picker) }),
		)
	}
}

// pickerClicks acts on key's picker: its swatch opens it at drawn, a ready color or Use
// writes that color where the row writes, Cancel closes it.
func (u *ui) pickerClicks(ctx context.Context, gtx C, key string, own bool, drawn string, p *colorPicker) {
	if p.open.Clicked(gtx) {
		if p.shown {
			p.shown = false
		} else {
			p.start(drawn)
		}
	}
	for i := range p.ready {
		if p.ready[i].Clicked(gtx) {
			p.shown = false
			u.changeTheme(ctx, key, own, swatches[i])
		}
	}
	if p.done.Clicked(gtx) {
		p.shown = false
		u.changeTheme(ctx, key, own, p.picked())
	}
	if p.cancel.Clicked(gtx) {
		p.shown = false
	}
}
