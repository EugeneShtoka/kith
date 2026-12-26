//go:build gio

package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/api"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/filedialog"
)

// Space and tag icons, as the TUI's place page sets them: each rail row's icon is a few
// letters or an emoji typed, or a picture chosen, which kithd keeps (SavePicture); it is
// written in the bridge's config (a tag's own, a space's in [[display.name]]), so every
// device draws it.

// placeIcons is the section: each row's field and buttons by its rail key, what the last
// change said, and whether one is being written.
type placeIcons struct {
	rows map[string]*placeIconRow
	note string
	busy bool
}

type placeIconRow struct {
	field          widget.Editor
	picture, clear widget.Clickable
}

// row is key's, made the first time with its text icon in the field.
func (s *placeIcons) row(r *domain.RailRow) *placeIconRow {
	if s.rows == nil {
		s.rows = map[string]*placeIconRow{}
	}
	row := s.rows[r.Key]
	if row == nil {
		row = &placeIconRow{}
		text := r.Icon
		if domain.IsPictureIcon(text) {
			text = ""
		}
		singleLine(&row.field, text)
		s.rows[r.Key] = row
	}
	return row
}

// iconPlaces are the rail's rows an icon can be set on: every tag and space.
func (u *ui) iconPlaces() []domain.RailRow {
	return slices.DeleteFunc(slices.Clone(u.rail.rows), func(r domain.RailRow) bool { return r.Key == domain.RailFallbackKey })
}

// placeIconRows are the section: a heading, and each place's icon, label, field, Picture
// and Clear.
func (u *ui) placeIconRows(p *settingsPage) []layout.Widget {
	s := &p.icons
	rows := []layout.Widget{
		func(gtx C) D {
			return layout.Inset{Top: unit.Dp(10)}.Layout(gtx, material.H6(u.th, "Space and tag icons").Layout)
		},
		u.detail("Shown on the rail and the phone's place bar on every device: a few letters or an emoji (Enter sets it), or a picture."),
	}
	if s.note != "" {
		rows = append(rows, u.detail(s.note))
	}
	places := u.iconPlaces()
	for i := range places {
		place := &places[i]
		r := s.row(place)
		name := func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Right: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
						if place.Icon == "" {
							return u.layoutGlyph(gtx, place.Key, initials(place.Label), 24)
						}
						return u.layoutIcon(gtx, place, 24)
					})
				}),
				layout.Flexed(1, material.Body1(u.th, place.Label).Layout),
			)
		}
		controls := []cell{
			rigid(func(gtx C) D {
				gtx.Constraints.Min.X, gtx.Constraints.Max.X = gtx.Dp(90), gtx.Dp(90)
				return u.field(gtx, u.editor(&r.field, "emoji").Layout)
			}),
			rigid(func(gtx C) D {
				return layout.Inset{Left: unit.Dp(8)}.Layout(gtx, func(gtx C) D { return u.button(gtx, &r.picture, "Picture", !s.busy, false) })
			}),
		}
		if place.Icon != "" {
			controls = append(controls, rigid(func(gtx C) D {
				return layout.Inset{Left: unit.Dp(8)}.Layout(gtx, func(gtx C) D { return u.button(gtx, &r.clear, "Clear", !s.busy, false) })
			}))
		}
		rows = append(rows, func(gtx C) D {
			if u.narrow { // the name on a line, what sets its icon under it
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(name),
					layout.Rigid(func(gtx C) D {
						return layout.Inset{Top: unit.Dp(4), Left: unit.Dp(32)}.Layout(gtx, func(gtx C) D { return u.row(gtx, controls...) })
					}),
				)
			}
			return u.row(gtx, append([]cell{grow(1, name)}, controls...)...)
		})
	}
	return rows
}

// iconClicks acts on the section's rows before the page is drawn.
func (u *ui) iconClicks(ctx context.Context, gtx C, p *settingsPage) {
	s := &p.icons
	places := u.iconPlaces()
	for i := range places {
		key, label := places[i].Key, places[i].Label
		r := s.row(&places[i])
		if submit, _ := submitted(gtx, &r.field); submit {
			u.setPlaceIcon(ctx, s, key, label, func() (string, error) { return strings.TrimSpace(r.field.Text()), nil })
		}
		if r.clear.Clicked(gtx) {
			r.field.SetText("")
			u.setPlaceIcon(ctx, s, key, label, func() (string, error) { return "", nil })
		}
		if r.picture.Clicked(gtx) {
			u.setPlaceIcon(ctx, s, key, label, func() (string, error) {
				path, err := chooseFile(ctx, "A picture for "+label)
				if err != nil {
					return "", err
				}
				return u.backend.SavePicture(ctx, path)
			})
		}
	}
}

// setPlaceIcon writes the icon icon gives as the place key's (label, as the rail calls
// it), unless one is being written; the choice of a file canceled writes nothing.
func (u *ui) setPlaceIcon(ctx context.Context, s *placeIcons, key, label string, icon func() (string, error)) {
	if s.busy {
		return
	}
	s.busy, s.note = true, ""
	go func() {
		value, err := icon()
		if err == nil {
			err = u.writePlaceIcon(ctx, key, value)
		}
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		s.busy = false
		switch {
		case errors.Is(err, filedialog.ErrCanceled):
		case err != nil:
			s.note = label + "'s icon was not set: " + err.Error()
		case value == "":
			s.note = label + " has no icon now."
		default:
			s.note = label + "'s icon is set."
		}
	}()
}

// writePlaceIcon writes icon as place's in the bridge's config through kithd: read, set,
// written at the revision read; another writer between them has it read again and set
// on theirs, at most changeTries times, so neither change is lost.
func (u *ui) writePlaceIcon(ctx context.Context, place, icon string) error {
	for tries := 1; ; tries++ {
		snap, err := u.backend.GetConfig(ctx)
		if err != nil {
			return fmt.Errorf("reading the bridge's config: %w", err)
		}
		if serr := setPlaceIcon(&snap.Config, place, icon); serr != nil {
			return serr
		}
		_, err = u.backend.UpdateConfig(ctx, snap.Revision, snap.Config)
		if err == nil {
			return nil
		}
		if !errors.Is(err, api.ErrConfigMoved) || tries >= changeTries {
			return fmt.Errorf("writing the bridge's config: %w", err)
		}
	}
}

// setPlaceIcon sets the icon of the rail row place ("tag:<name>", else a space's name)
// where the TUI's place page sets it: the tag's own, else the space's [[display.name]];
// "" takes it away.
func setPlaceIcon(c *config.Config, place, icon string) error {
	tag, isTag := domain.TagOf(place)
	if !isTag {
		c.Display.Names = config.SetIcon(c.Display.Names, config.GroupTarget(place), icon)
		return nil
	}
	i := slices.IndexFunc(c.Tags, func(t config.Tag) bool { return domain.SameTag(t.Name, tag) })
	if i < 0 {
		return fmt.Errorf("no tag is called %q", tag)
	}
	c.Tags[i].Icon = icon
	return nil
}
