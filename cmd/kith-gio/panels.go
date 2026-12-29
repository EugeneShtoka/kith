//go:build gio

package main

import (
	"gioui.org/layout"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

// panelsMenu is the toolbar's ▥ menu: which columns stand beside the open room, and
// whether the spaces are their icons only, kept with the window's scale (scale.json).
type panelsMenu struct {
	open                       bool
	shut, card                 widget.Clickable
	spaces, rooms, spacesIcons widget.Clickable
}

// roomsShown is whether the room list is drawn. Hidden, it still shows while the keys
// are in it: a place picked, a search's hits, focus_rooms.
func (u *ui) roomsShown() bool {
	return !u.scale.get().RoomsHidden || u.pane == paneRooms
}

// panelsKey is a [keys] action while the menu is open: back closes it.
func (u *ui) panelsKey(path string) bool {
	if path == "nav.back" || path == "picker.close" {
		u.panels.open = false
		return true
	}
	return false
}

// layoutPanels is the menu, a card over the window; it stays up while boxes are ticked.
func (u *ui) layoutPanels(gtx C) {
	p := &u.panels
	if p.shut.Clicked(gtx) {
		p.open = false
		return
	}
	if p.spaces.Clicked(gtx) {
		u.scale.set(func(s *windowScale) { s.SpacesHidden = !s.SpacesHidden })
	}
	if p.rooms.Clicked(gtx) {
		u.scale.set(func(s *windowScale) { s.RoomsHidden = !s.RoomsHidden })
		if u.pane == paneRooms {
			u.toPane(paneTimeline) // else the keys would hold the list open
		}
	}
	if p.spacesIcons.Clicked(gtx) {
		u.scale.set(func(s *windowScale) { s.SpaceIcons = !s.SpaceIcons })
	}
	scale := u.scale.get()
	u.layoutCard(gtx, &p.shut, &p.card, func(gtx C) D {
		row := func(btn *widget.Clickable, on bool, label string) layout.FlexChild {
			return layout.Rigid(func(gtx C) D { return u.checkRow(gtx, btn, on, label) })
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(material.H6(u.th, "Panels").Layout),
			row(&p.spaces, !scale.SpacesHidden, "Spaces"),
			row(&p.rooms, !scale.RoomsHidden, "Room list"),
			row(&p.spacesIcons, scale.SpaceIcons, "Spaces as icons only"),
		)
	})
}
