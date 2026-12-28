//go:build gio

package main

import (
	"context"
	"fmt"
	"image"
	"log"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/exp/shiny/materialdesign/icons"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// The phone's bars draw icons where the desktop's buttons have words.
var (
	searchIcon = mustIcon(icons.ActionSearch)
	backIcon   = mustIcon(icons.NavigationArrowBack)
	moreIcon   = mustIcon(icons.NavigationMoreVert)
	// The desktop toolbar's pages.
	settingsIcon = mustIcon(icons.ActionSettings)
	peopleIcon   = mustIcon(icons.SocialPeople)
	// A setting's What it does.
	helpIcon = mustIcon(icons.ActionHelpOutline)
)

func mustIcon(data []byte) *widget.Icon {
	ic, err := widget.NewIcon(data)
	if err != nil {
		panic(err) // the icons are constants: a bad one fails every start, never one user's
	}
	return ic
}

// iconButton is a bar's icon, named for a screen reader.
func (u *ui) iconButton(gtx C, btn *widget.Clickable, ic *widget.Icon, name string) D {
	b := material.IconButton(u.th, btn, ic, name)
	b.Background, b.Color, b.Size, b.Inset = u.pal.bar, u.pal.text, unit.Dp(24), layout.UniformInset(unit.Dp(10))
	return b.Layout(gtx)
}

// toolbarIcon is a toolbar button as an icon, the height of the worded ones; an on one is
// in the selection color.
func (u *ui) toolbarIcon(gtx C, btn *widget.Clickable, ic *widget.Icon, name string, on bool) D {
	b := material.IconButton(u.th, btn, ic, name)
	b.Background, b.Color, b.Size, b.Inset = u.pal.raised, u.pal.text, unit.Dp(18), layout.UniformInset(unit.Dp(5))
	if on {
		b.Background = u.pal.selection
	}
	return b.Layout(gtx)
}

// A window narrower than narrowWidth is laid out for a phone, one pane at a time: the
// room list under a bar naming the place, with the places along the bottom; or the open
// room alone, which back (the ← or Android's back) leaves for the list.
const narrowWidth = 600 // dp

// phone is the narrow layout's own state.
type phone struct {
	roomShown bool // the open room fills the window, not the list
	filtering bool // the Go to field is shown over the list
	find      widget.Clickable
	// The list bar's ⋮ opens a menu of what the desktop's toolbar offers: message search
	// (its field shown over the list, seeking), People, the profile and Settings.
	more, shut, card                   widget.Clickable
	menu, seeking                      bool
	toSearch, toPeople, toProfile, set widget.Clickable
	scope                              widget.Clickable // the search field's Everywhere or This place
	sheet                              *sheet           // a message's or a room's actions, held open
	heldPress                          time.Time        // the press that opened it, whose click is no tap
	leave                              widget.Clickable // the room header's ←
	places                             layout.List
	// latest is each room's newest message, the rows' previews; asked once, then kept
	// by the messages stream.
	latest map[domain.RoomID]domain.Message
	asked  bool
}

// layoutPhone is the window when narrow: the open room, or the list with its bars.
func (u *ui) layoutPhone(ctx context.Context, gtx C) D {
	u.phoneBack(gtx)
	u.phoneMenu(ctx, gtx)
	u.sheetClicks(ctx, gtx)
	u.phonePlaces(gtx)
	if !u.phone.asked && u.rooms != nil {
		u.phone.asked = true
		go u.loadLatest(ctx, u.rooms)
	}
	if u.settings != nil {
		return u.layoutSettings(ctx, gtx)
	}
	if u.phone.roomShown && u.current != "" {
		u.topHeight = 0
		dims := layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				banner := u.layoutBanner(gtx)
				u.topHeight = banner.Size.Y
				return banner
			}),
			layout.Flexed(1, func(gtx C) D { return u.layoutRoom(ctx, gtx) }))
		if u.phone.sheet != nil {
			u.layoutSheet(gtx)
		}
		return dims
	}
	dims := layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D { // on top, as over an open room
			banner := u.layoutBanner(gtx)
			u.topHeight = banner.Size.Y
			return banner
		}),
		layout.Rigid(func(gtx C) D {
			dims := u.layoutPhoneBar(gtx)
			u.topHeight += dims.Size.Y
			return dims
		}),
		layout.Rigid(func(gtx C) D {
			if !u.phone.seeking {
				return D{}
			}
			dims := u.layoutPhoneSearch(ctx, gtx)
			u.topHeight += dims.Size.Y
			return dims
		}),
		layout.Flexed(1, func(gtx C) D {
			fill(gtx, u.pal.surface)
			return u.layoutRooms(ctx, gtx)
		}),
		layout.Rigid(u.layoutPlaceBar),
	)
	switch {
	case u.phone.menu:
		u.layoutPhoneMenu(gtx)
	case u.phone.sheet != nil:
		u.layoutSheet(gtx)
	}
	return dims
}

// phoneBack takes back, the room header's ← or Android's: it closes the ⋮ menu or a
// held sheet, else the selection's menu, else the selection, else a person's card,
// else People, else the Settings page, else the open thread, else the room, else the
// search's hits, else its field, else the Go to field. With none of them, back is left
// to Android.
func (u *ui) phoneBack(gtx C) {
	back := u.phone.leave.Clicked(gtx)
	p := &u.phone
	if p.menu || p.sheet != nil || u.bulk != nil || u.person != nil || u.people != nil || u.settings != nil || p.roomShown || u.searching != nil || p.seeking || p.filtering {
		for {
			ev, ok := gtx.Event(key.Filter{Name: key.NameBack})
			if !ok {
				break
			}
			if e, ok := ev.(key.Event); ok && e.State == key.Press {
				back = true
			}
		}
	}
	if !back {
		return
	}
	switch {
	case p.menu:
		p.menu = false
	case p.sheet != nil:
		p.sheet = nil
	case u.bulk != nil && u.bulk.menu:
		u.bulk.menu = false
	case u.bulk != nil:
		u.bulk = nil
	case u.person != nil:
		u.closePerson()
	case u.people != nil:
		u.people = nil
	case u.settings != nil:
		u.settings = nil
	case u.phone.roomShown && u.timeline.thread != "":
		u.leaveThread()
	case u.phone.roomShown:
		u.phone.roomShown = false
		u.stopLocked() // what plays is the room's left, its picture with it
	case u.searching != nil:
		u.searching = nil
	case p.seeking:
		p.seeking = false
		u.search.SetText("")
	default:
		u.phone.filtering = false
		u.filter.SetText("")
	}
}

// loadLatest reads rooms' newest messages, the rows' previews.
func (u *ui) loadLatest(ctx context.Context, rooms []domain.Room) {
	ids := make([]domain.RoomID, len(rooms))
	for i := range rooms {
		ids[i] = rooms[i].ID
	}
	latest, err := u.backend.LatestMessages(ctx, ids)
	if err != nil {
		log.Printf("latest messages: %v", err)
		return
	}
	u.mu.Lock()
	for id := range latest {
		u.keepLatest(id, latest[id])
	}
	u.mu.Unlock()
	u.w.Invalidate()
}

// keepLatest makes m room's preview unless a newer message is already kept; the same
// message again (an edit) replaces it.
func (u *ui) keepLatest(room domain.RoomID, m domain.Message) {
	if m.ThreadRoot != "" && m.ThreadRoot != m.ID {
		return // a thread's reply: the list previews the room's own timeline
	}
	if u.phone.latest == nil {
		u.phone.latest = map[domain.RoomID]domain.Message{}
	}
	if kept, ok := u.phone.latest[room]; ok && kept.ID != m.ID && kept.Timestamp.After(m.Timestamp) {
		return
	}
	u.phone.latest[room] = m
}

// phoneMenu acts on the ⋮ and its menu's rows before the list is drawn.
func (u *ui) phoneMenu(ctx context.Context, gtx C) {
	p := &u.phone
	if p.more.Clicked(gtx) {
		p.menu = true
	}
	if !p.menu {
		return
	}
	switch {
	case p.shut.Clicked(gtx):
		p.menu = false
	case p.toSearch.Clicked(gtx):
		p.menu, p.seeking, p.filtering = false, true, false
		u.filter.SetText("")
		u.searchScope, u.focus = scopeAll, &u.search
	case p.toPeople.Clicked(gtx):
		p.menu = false
		u.openPeople(ctx)
	case p.toProfile.Clicked(gtx):
		p.menu, u.profiles.picking = false, true
	case p.set.Clicked(gtx):
		p.menu = false
		u.showSettings(ctx)
	}
}

// layoutPhoneMenu is the ⋮ menu, a card over the list; the profile's row only when the
// config has more than one.
func (u *ui) layoutPhoneMenu(gtx C) {
	p := &u.phone
	row := u.menuRow
	u.layoutCard(gtx, &p.shut, &p.card, func(gtx C) D {
		rows := []layout.FlexChild{row(&p.toSearch, "Search messages"), row(&p.toPeople, "People")}
		if len(u.profiles.names) > 1 {
			rows = append(rows, row(&p.toProfile, "Profile: "+u.profiles.current))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, append(rows, row(&p.set, "Settings"))...)
	})
}

// menuRow is a row of the ⋮ menu or a sheet, a finger's height.
func (u *ui) menuRow(btn *widget.Clickable, label string) layout.FlexChild {
	return layout.Rigid(func(gtx C) D {
		return u.cardRow(gtx, btn, false, func(gtx C) D {
			return layout.Inset{Top: unit.Dp(8), Bottom: unit.Dp(8)}.Layout(gtx, material.Body1(u.th, label).Layout)
		})
	})
}

// layoutPhoneSearch is message search's field under the list's bar, with its scope:
// everywhere or the place the list shows (no room is open beside the list to search).
func (u *ui) layoutPhoneSearch(ctx context.Context, gtx C) D {
	clicked := u.phone.scope.Clicked(gtx)
	switch {
	case clicked && u.searchScope == scopeAll:
		u.searchScope = scopeRow
	case clicked, u.searchScope == scopeRoom:
		u.searchScope = scopeAll
	}

	for {
		ev, ok := u.search.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			u.runSearch(ctx)
		}
	}
	fill(gtx, u.pal.bar)
	return layout.Inset{Left: unit.Dp(8), Right: unit.Dp(8), Bottom: unit.Dp(8)}.Layout(gtx, func(gtx C) D {

		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, func(gtx C) D {
				return u.field(gtx, u.editor(&u.search, "Search messages").Layout)

			}),
			layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
			layout.Rigid(func(gtx C) D { return u.button(gtx, &u.phone.scope, scopeNames[u.searchScope], true, false) }),
		)
	})
}

// layoutPhoneBar is the list's top bar: the place's name, the Go to field's toggle and
// the ⋮ menu.
func (u *ui) layoutPhoneBar(gtx C) D {
	if u.phone.find.Clicked(gtx) {
		u.phone.filtering = !u.phone.filtering
		if u.phone.filtering {
			u.focus = &u.filter
		} else {
			u.filter.SetText("")
		}
	}
	title := "Rooms"
	if r := &u.rail; r.sel < len(r.rows) {
		title = r.rows[r.sel].Label
	}
	fill(gtx, u.pal.bar)
	return layout.Inset{Left: unit.Dp(16), Right: unit.Dp(8), Top: unit.Dp(10), Bottom: unit.Dp(10)}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, func(gtx C) D {
				l := material.H6(u.th, title)
				l.Font.Weight, l.MaxLines, l.Color = font.Bold, 1, u.pal.text
				return l.Layout(gtx)
			}),
			layout.Rigid(func(gtx C) D { return u.iconButton(gtx, &u.phone.find, searchIcon, "Find a room") }),
			layout.Rigid(func(gtx C) D { return u.iconButton(gtx, &u.phone.more, moreIcon, "More") }),
		)
	})
}

// phonePlaces takes a tap on the bottom bar's places before the top bar and the list are
// drawn, which drawn before it would name and show the place left until the next frame.
func (u *ui) phonePlaces(gtx C) {
	r := &u.rail
	if len(r.btns) != len(r.rows) {
		r.btns = make([]widget.Clickable, len(r.rows))
	}
	for i := range r.btns {
		u.railTap(gtx, i)
	}
}

// layoutPlaceBar is the rail along the bottom: each place's face (its icon, if it has one) with its unread count
// on its corner, the one shown underlined; the top bar names it.
func (u *ui) layoutPlaceBar(gtx C) D {
	r := &u.rail
	if len(r.rows) < 2 {
		return D{}
	}
	u.phone.places.Axis = layout.Horizontal
	fill(gtx, u.pal.bar)
	return u.phone.places.Layout(gtx, len(r.rows), func(gtx C, i int) D {
		count, mentions := u.rowUnread(i)
		return r.btns[i].Layout(gtx, func(gtx C) D {
			return layout.Inset{Left: unit.Dp(10), Right: unit.Dp(10), Top: unit.Dp(6), Bottom: unit.Dp(10)}.Layout(gtx, func(gtx C) D {
				dims := layout.Stack{Alignment: layout.NE}.Layout(gtx,
					layout.Stacked(func(gtx C) D {
						return layout.Inset{Top: unit.Dp(8), Right: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
							if row := &r.rows[i]; row.Icon != "" {
								return u.layoutIcon(gtx, row, 40)
							}
							return u.layoutFace(context.Background(), gtx, face{}, "", r.rows[i].Key, r.rows[i].Label, 40)
						})
					}),
					layout.Stacked(func(gtx C) D {
						if count == 0 {
							return D{}
						}
						return u.badge(gtx, fmt.Sprint(count), mentions > 0)
					}),
				)
				if i == r.sel {
					line := image.Rect(0, dims.Size.Y+gtx.Dp(4), dims.Size.X, dims.Size.Y+gtx.Dp(7))
					paint.FillShape(gtx.Ops, u.pal.text, clip.Rect(line).Op())
				}
				if u.bulk != nil && u.bulk.places { // the checkbox on the face's other corner
					at := op.Offset(image.Pt(-gtx.Dp(8), 0)).Push(gtx.Ops)
					u.layoutCheck(gtx, u.placePicked(i))
					at.Pop()
				}
				return dims
			})
		})
	})
}

// layoutNetwork is the badge on a row's face naming the network behind the room: its
// first letter on its own color, which tells apart the ones sharing a letter.
func (u *ui) layoutNetwork(gtx C, p domain.Protocol) D {
	if !p.IsBridged() {
		return D{}
	}
	size, ring := gtx.Dp(16), gtx.Dp(2)
	box := image.Pt(size+2*ring, size+2*ring)
	paint.FillShape(gtx.Ops, u.pal.surface, clip.Ellipse{Max: box}.Op(gtx.Ops))
	dot := image.Rectangle{Min: image.Pt(ring, ring), Max: image.Pt(ring+size, ring+size)}
	paint.FillShape(gtx.Ops, u.pal.hues[hueOf(string(p), len(u.pal.hues))], clip.Ellipse(dot).Op(gtx.Ops))
	l := material.Label(u.th, unit.Sp(9), strings.ToUpper(string([]rune(string(p))[:1])))
	l.Font.Weight, l.Color = font.Bold, faceInk
	gtx.Constraints = layout.Exact(box)
	layout.Center.Layout(gtx, l.Layout)
	return D{Size: box}
}

// layoutRowFace is a row's face with its network's badge on the corner.
func (u *ui) layoutRowFace(ctx context.Context, gtx C, room domain.Room) D {
	return layout.Stack{Alignment: layout.SE}.Layout(gtx,
		layout.Stacked(func(gtx C) D {
			return layout.Inset{Right: unit.Dp(4), Bottom: unit.Dp(2)}.Layout(gtx, func(gtx C) D {
				return u.layoutFace(ctx, gtx, face{room: room.ID}, room.Picture, string(room.ID), u.roomName(room), 48)
			})
		}),
		layout.Stacked(func(gtx C) D { return u.layoutNetwork(gtx, room.Network) }),
	)
}

// layoutPhoneRoomRow is a room's row on a phone: its face, its name and when it last
// spoke, and its newest message under them with the unread count.
func (u *ui) layoutPhoneRoomRow(ctx context.Context, gtx C, btn *widget.Clickable, room domain.Room) D {
	n := u.unread[room.ID]
	unread := n.HasUnread(u.local)
	latest, hasLatest := u.phone.latest[room.ID]
	return btn.Layout(gtx, func(gtx C) D {
		return layout.Inset{Left: unit.Dp(12), Right: unit.Dp(12), Top: unit.Dp(10), Bottom: unit.Dp(10)}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return layout.Flex{}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return u.layoutRowFace(ctx, gtx, room) }),
				layout.Rigid(layout.Spacer{Width: unit.Dp(12)}.Layout),
				layout.Flexed(1, func(gtx C) D {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(func(gtx C) D {
							return layout.Flex{Alignment: layout.Baseline}.Layout(gtx,
								layout.Flexed(1, func(gtx C) D {
									l := material.Body1(u.th, u.roomName(room))
									l.MaxLines, l.Font.Weight = 1, font.Bold
									return l.Layout(gtx)
								}),
								layout.Rigid(func(gtx C) D {
									if !u.last[room.ID].IsZero() {
										l := material.Caption(u.th, "  "+shortTime(u.last[room.ID], time.Now()))
										l.Color = u.pal.muted
										return l.Layout(gtx)
									}
									return D{}
								}),
							)
						}),
						layout.Rigid(func(gtx C) D {
							return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
								layout.Flexed(1, func(gtx C) D {
									if !hasLatest {
										return D{}
									}
									l := material.Body2(u.th, u.preview(room, latest))
									l.MaxLines, l.Color = 2, u.pal.muted
									if unread {
										l.Color = u.pal.text
									}
									return l.Layout(gtx)
								}),
								layout.Rigid(func(gtx C) D {
									return layout.Inset{Left: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
										if count, mentions := n.Count(u.local); count > 0 {
											return u.badge(gtx, fmt.Sprint(count), mentions > 0) // a pill, as a phone's list has it
										}
										return u.layoutRoomUnread(gtx, n)
									})
								}),
							)
						}),
					)
				}),
			)
		})
	})
}

// preview is m as a room's row shows it: on one line, after "You: " when it is yours,
// or its sender's name in a group.
func (u *ui) preview(room domain.Room, m domain.Message) string {
	if m.Redacted {
		return "Message deleted"
	}
	body := strings.Join(strings.Fields(m.NotifyBody()), " ")
	switch {
	case u.selves[m.Sender]:
		return "You: " + body
	case !room.IsDirect && m.SenderName != "":
		return m.SenderName + ": " + body
	}
	return body
}

// shortTime is when a room last spoke, as a phone's list says it: the time today,
// "Yesterday", the weekday within a week, else the date (with the year when not this
// one's).
func shortTime(t, now time.Time) string {
	t = t.In(now.Location())
	day := func(x time.Time) time.Time { return time.Date(x.Year(), x.Month(), x.Day(), 0, 0, 0, 0, x.Location()) }
	switch days := int(day(now).Sub(day(t)).Hours() / 24); {
	case days <= 0:
		return t.Format("15:04")
	case days == 1:
		return "Yesterday"
	case days < 7:
		return t.Format("Mon")
	case t.Year() == now.Year():
		return t.Format("Jan 2")
	}
	return t.Format("Jan 2, 2006")
}
