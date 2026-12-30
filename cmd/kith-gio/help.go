//go:build gio

package main

import (
	"errors"
	"fmt"
	"image"
	"strings"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/keybind"
)

// The help overlay (`?`, the desktop's help.ts): each key this window binds, with the
// keys [keys] gives it now and [keys]'s own words for it, then the [[keys.jump]].
// [keys.nav] moves its cursor; open, or a click, asks for a row's keys by the TUI settings'
// rules (keybind.Set); help, back or close close it, as a click outside does.
// shortcut: one flat list in the window's action order, not the desktop's sections.

// helpRow is one line of the overlay: its keys, what they do, and their [keys] path, "" for
// a [[keys.jump]], which /shortcut binds.
type helpRow struct{ keys, what, path string }

// helpView is the overlay while it is up.
type helpView struct {
	list  widget.List
	at    int                // the row under the cursor
	btns  []widget.Clickable // each row's
	close widget.Clickable
	card  widget.Clickable // takes the card's clicks, so only one outside closes it
}

// helpRows are keys' rows for the window's actions, unbound ones as none.
func helpRows(keys config.Keys) []helpRow {
	var out []helpRow
	for _, a := range actions {
		binding, _ := keys.Binding(a.path)
		what, _ := config.KeyDoc(a.path)
		if strings.HasPrefix(a.path, "picker.") {
			continue // the chooser's own, told by the chooser
		}
		out = append(out, helpRow{spellKeys(binding), what, a.path})
	}
	for _, j := range keys.Jump {
		out = append(out, helpRow{j.Chord, "go to " + j.Target, ""})
	}
	return out
}

// spellKeys is a binding as the overlay reads it, "none" for no key.
func spellKeys(binding string) string {
	if strings.TrimSpace(binding) == keybind.Unbound {
		return "none"
	}
	return strings.Join(config.SplitKeys(binding), ", ")
}

// browseHelp is a [keys] action while the overlay is up; false for one it does not take.
func (u *ui) browseHelp(path string, count int) bool {
	h := u.helping
	if to, ok := moved(path, count, h.at, h.list.Position.Count, len(u.helpRows)); ok {
		h.at = to
		reveal(&h.list.List, to, len(u.helpRows))
		return true
	}
	switch path {
	case "nav.open":
		u.askKeys(h.at)
		return true
	case "help", "nav.back", "picker.close":
		u.helping = nil
		return true
	}
	return false
}

// askKeys asks for the keys of the overlay's row at, starting from its own.
func (u *ui) askKeys(at int) {
	if at >= len(u.helpRows) || u.helpRows[at].path == "" {
		return
	}
	r := u.helpRows[at]
	binding, _ := u.keyConf.Binding(r.path)
	def, _ := config.DefaultKeys().Binding(r.path)
	u.promptKeys(r, binding, "Comma-separated: k,up; g g for a sequence. Empty restores "+spellKeys(def)+", - binds nothing.")
}

// promptKeys asks for r's keys with words typed and note under them; keys refused are asked
// again with the reason.
func (u *ui) promptKeys(r helpRow, words, note string) {
	p := u.newPrompt("Keys: "+r.what, "", words, func(words string) {
		if err := u.rebind(r.path, words); err != nil {
			u.promptKeys(r, words, err.Error())
		}
	})
	p.note = note
	u.prompting = p
}

// rebind writes the binding at path to the device file as the file is now, and binds it at
// once; keys that clash there are refused with the reason.
// shortcut: written on the UI goroutine, a file lock and a small write; move it off if a
// held lock is ever seen to stall a frame.
func (u *ui) rebind(path, keys string) error {
	for {
		_, rev, err := config.ReadDevice(u.devicePath)
		if err != nil {
			return fmt.Errorf("not saved: %w", err)
		}
		written, _, err := config.UpdateDeviceAt(u.devicePath, rev, func(file config.Device) (config.Device, error) {
			file.Keys.FillDefaults()
			if refused := keybind.Set(&file, path, keys); refused != nil {
				return file, fmt.Errorf("refused: %w", refused)
			}
			return file, nil
		})
		if errors.Is(err, config.ErrDeviceChanged) {
			continue // written meanwhile: checked against what it holds now
		}
		if err != nil {
			return fmt.Errorf("not saved: %w", err)
		}
		written.Keys.FillDefaults()
		u.useSettings(u.pal, written)
		return nil
	}
}

// layoutHelp draws the overlay as a card over the window.
func (u *ui) layoutHelp(gtx C) {
	h := u.helping
	if h.close.Clicked(gtx) {
		u.helping = nil
		return
	}
	if len(h.btns) != len(u.helpRows) {
		h.btns = make([]widget.Clickable, len(u.helpRows))
	}
	for i := range h.btns {
		if h.btns[i].Clicked(gtx) {
			h.at = i
			u.askKeys(i)
		}
	}
	shade := u.pal.background
	shade.A = 0x99
	paint.FillShape(gtx.Ops, shade, clip.Rect{Max: gtx.Constraints.Max}.Op())
	h.close.Layout(gtx, func(gtx C) D { return D{Size: gtx.Constraints.Max} })
	layout.Center.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = min(gtx.Dp(640), gtx.Constraints.Max.X)
		gtx.Constraints.Max.X = gtx.Constraints.Min.X
		gtx.Constraints.Max.Y = gtx.Constraints.Max.Y * 4 / 5
		m := op.Record(gtx.Ops)
		dims := layout.UniformInset(unit.Dp(12)).Layout(gtx, func(gtx C) D {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(material.H6(u.th, "Keys").Layout),
				layout.Rigid(material.Caption(u.th, "Open or click a row to change its keys").Layout),
				layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
				layout.Flexed(1, func(gtx C) D {
					return material.List(u.th, &h.list).Layout(gtx, len(u.helpRows), func(gtx C, i int) D {
						r := u.helpRows[i]
						return u.cardRow(gtx, &h.btns[i], i == h.at, func(gtx C) D {
							return layout.Flex{}.Layout(gtx,
								layout.Rigid(func(gtx C) D {
									gtx.Constraints.Min.X, gtx.Constraints.Max.X = gtx.Dp(170), gtx.Dp(170)
									k := material.Body2(u.th, r.keys)
									k.Color, k.Font.Typeface = u.pal.accent, "monospace"
									return k.Layout(gtx)
								}),
								layout.Flexed(1, material.Body2(u.th, r.what).Layout),
							)
						})
					})
				}),
			)
		})
		call := m.Stop()
		box := image.Rectangle{Max: dims.Size}
		paint.FillShape(gtx.Ops, u.pal.surface, clip.UniformRRect(box, gtx.Dp(8)).Op(gtx.Ops))
		u.outline(gtx, box)
		h.card.Layout(gtx, func(gtx C) D { return D{Size: dims.Size} })
		call.Add(gtx.Ops)
		return dims
	})
}
