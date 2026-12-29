//go:build gio

package main

import (
	"context"
	"log"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/config"
)

// profileMenu is which [[profile]] the window runs in, and the picker that changes it:
// at start when the config has several and the device remembers none, and from Settings
// after. A choice moves the whole window (run): the drafts are
// written in the profile they were typed in, then the window starts over in the new one,
// remembered as the device's profile_in_use for the next start.
type profileMenu struct {
	names     []string // the config's, as it spells them
	current   string   // "" until one is chosen
	picking   bool     // the picker fills the window
	switching string   // the profile being moved to, "" when none
	move      func(name string)
	open      widget.Clickable // Settings' button
	cancel    widget.Clickable
	btns      []widget.Clickable
}

// layoutProfiles is the picker, or the move under way, filling the window.
func (u *ui) layoutProfiles(gtx C) D {
	p := &u.profiles
	if len(p.btns) != len(p.names) {
		p.btns = make([]widget.Clickable, len(p.names))
	}
	for i := range p.btns {
		if p.btns[i].Clicked(gtx) && p.switching == "" {
			u.choose(p.names[i])
		}
	}
	if p.cancel.Clicked(gtx) {
		p.picking = false
	}
	return layout.UniformInset(unit.Dp(24)).Layout(gtx, func(gtx C) D {
		if p.switching != "" {
			return material.Body1(u.th, "Switching to "+p.switching+"…").Layout(gtx)
		}
		rows := []layout.FlexChild{
			layout.Rigid(material.H6(u.th, "Which profile should this window run in?").Layout),
			layout.Rigid(func(gtx C) D {
				l := material.Body2(u.th, "It is remembered for the next start; Settings changes it.")
				l.Color = u.pal.muted
				return layout.Inset{Top: unit.Dp(4), Bottom: unit.Dp(12)}.Layout(gtx, l.Layout)
			}),
		}
		for i, name := range p.names {
			rows = append(rows, layout.Rigid(func(gtx C) D {
				return layout.Inset{Bottom: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
					return u.button(gtx, &p.btns[i], name, true, name == p.current)
				})
			}))
		}
		if p.current != "" {
			rows = append(rows, layout.Rigid(func(gtx C) D {
				return layout.Inset{Top: unit.Dp(12)}.Layout(gtx, func(gtx C) D {
					return u.button(gtx, &p.cancel, "Cancel", true, false)
				})
			}))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
	})
}

// profileRows are Settings' Profile section, whose button opens the picker; none while
// the config has one profile.
func (u *ui) profileRows() []layout.Widget {
	p := &u.profiles
	if len(p.names) < 2 {
		return nil
	}
	return []layout.Widget{
		func(gtx C) D {
			return layout.Inset{Top: unit.Dp(10)}.Layout(gtx, material.H6(u.th, "Profile").Layout)
		},
		func(gtx C) D {
			return u.row(gtx,
				rigid(material.Body1(u.th, "This window runs in  ").Layout),
				rigid(func(gtx C) D { return u.button(gtx, &p.open, p.current, true, false) }),
			)
		},
	}
}

// choose moves the window to the profile named; the one it runs in only closes the picker.
func (u *ui) choose(name string) {
	p := &u.profiles
	if name == p.current {
		p.picking = false
		return
	}
	p.switching = name
	go p.move(name)
}

// moveTo moves u's window to the profile named. The drafts are written first, in the
// profile they were typed in (kithd refuses a room the new one does not hold); then the
// stream reader ends (leave, and followed closes once it has), so nothing of the new
// profile reaches u; kithd's streams resubscribe there; and the device remembers it. It
// returns the device's settings then, or false when a draft could not be written: the
// window stays where it is, saying so.
func (u *ui) moveTo(ctx context.Context, name string, leave func(), followed <-chan struct{}) (config.Device, bool) {
	if !u.flushDrafts(ctx) {
		u.mu.Lock()
		was := u.profiles.current
		u.profiles.switching, u.profiles.picking = "", false
		u.mu.Unlock()
		u.say("Still in " + was + ": a draft could not be written")
		return config.Device{}, false
	}
	leave()
	<-followed
	if err := u.backend.SwitchProfile(name); err != nil {
		log.Printf("switching to profile %s: %v", name, err)
	}
	u.mu.Lock()
	was := u.device
	u.mu.Unlock()
	now := was.Clone()
	now.ProfileInUse = name
	written, err := config.UpdateDevice(u.devicePath, was, now)
	if err != nil {
		log.Printf("remembering profile %s: %v", name, err)
		written = now
	}
	written.Keys.FillDefaults()
	return written, true
}
