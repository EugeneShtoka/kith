//go:build gio

package main

import (
	"image"
	"testing"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// desktopUI is a desktop-wide window on a kithd that answers nothing, with the default
// keys, and frame draws it once under the window's lock.
func desktopUI(t *testing.T) (*ui, *input.Router, func()) {
	t.Helper()
	u := kithdUI(t, backendv1connect.UnimplementedBackendServiceHandler{})
	dev := config.Device{}
	dev.Keys.FillDefaults()
	u.useSettings(themeOf(config.Config{}, dev), dev)
	u.rooms = []domain.Room{}
	r, frame := windowOf(t, u)
	return u, r, frame
}

// windowOf draws u desktop-wide, each frame once under the window's lock.
func windowOf(t *testing.T, u *ui) (*input.Router, func()) {
	t.Helper()
	r := new(input.Router)
	return r, func() {
		t.Helper()
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(1280, 800)), Source: r.Source()}
		if d := u.layout(t.Context(), gtx); d.Size != gtx.Constraints.Max {
			t.Fatalf("the window drew %v of %v", d.Size, gtx.Constraints.Max)
		}
		r.Frame(gtx.Ops)
	}
}

// Go to and ctrl+k open its card over Settings and People, closing them, with the keys
// in its field.
func TestGoToClosesSettingsAndPeopleForItsCard(t *testing.T) {
	ctrlK := func(u *ui, r *input.Router) { r.Queue(key.Event{Name: "K", Modifiers: key.ModCtrl, State: key.Press}) }
	goTo := func(u *ui, _ *input.Router) {
		u.mu.Lock()
		u.nav.goTo.Click()
		u.mu.Unlock()
	}
	openSettings := func(u *ui) { u.openSettings() }
	openPeople := func(u *ui) { u.openPeople(t.Context()) }
	for _, c := range []struct {
		name string
		open func(*ui)
		ask  func(*ui, *input.Router)
	}{
		{"ctrl+k over Settings", openSettings, ctrlK},
		{"Go to over Settings", openSettings, goTo},
		{"ctrl+k over People", openPeople, ctrlK},
		{"Go to over People", openPeople, goTo},
	} {
		t.Run(c.name, func(t *testing.T) {
			u, r, frame := desktopUI(t)
			u.mu.Lock()
			c.open(u)
			u.mu.Unlock()
			frame()
			c.ask(u, r)
			frame()
			frame()
			u.mu.Lock()
			defer u.mu.Unlock()
			if u.settings != nil || u.people != nil || u.going == nil || !r.Source().Focused(&u.going.query) {
				t.Fatalf("settings open %v, people open %v, Go to open %v or without the focus", u.settings != nil, u.people != nil, u.going != nil)
			}
		})
	}
}

// The toolbar's Settings and People icons open their page and, pressed again, close it.
func TestTheToolbarIconsOpenAndCloseTheirPage(t *testing.T) {
	u, _, frame := desktopUI(t)
	frame()
	open := func() (bool, bool) {
		u.mu.Lock()
		defer u.mu.Unlock()
		return u.settings != nil, u.people != nil
	}
	press := func(btn *widget.Clickable) {
		u.mu.Lock()
		btn.Click()
		u.mu.Unlock()
		frame()
	}
	press(&u.nav.settings)
	if s, _ := open(); !s {
		t.Fatal("Settings did not open the page")
	}
	press(&u.nav.settings)
	if s, _ := open(); s {
		t.Fatal("Settings again did not close the page")
	}
	press(&u.nav.people)
	if _, p := open(); !p {
		t.Fatal("People did not open the list")
	}
	press(&u.nav.people)
	if _, p := open(); p {
		t.Fatal("People again did not close the list")
	}
}

// The toolbar's ▥ opens the panels' menu, whose boxes hide and show the columns and draw
// the spaces as icons; a hidden room list comes back while the keys are in it, and esc
// closes the menu.
func TestThePanelsMenuPicksTheColumns(t *testing.T) {
	u, r, frame := desktopUI(t)
	u.scale = &scaleStore{now: defaultScale}
	u.pane = paneTimeline
	press := func(btn *widget.Clickable) {
		t.Helper()
		u.mu.Lock()
		btn.Click()
		u.mu.Unlock()
		frame()
		frame()
	}
	left := func(what string, want int) {
		t.Helper()
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.leftWidth != want {
			t.Fatalf("%s: the room pane starts at %d, want %d", what, u.leftWidth, want)
		}
	}
	const spaces, icons, rooms = 170 + 1, 60 + 1, 300 + 1
	frame()
	left("both shown", spaces+rooms)
	press(&u.nav.rail)
	press(&u.panels.spacesIcons)
	left("icons only", icons+rooms)
	press(&u.panels.spaces)
	left("no spaces", rooms)
	press(&u.panels.rooms)
	left("neither", 0)
	press(&u.panels.spaces)
	left("no room list", icons)
	if !u.panels.open {
		t.Fatal("a box ticked closed the menu")
	}
	r.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	frame()
	frame()
	if u.panels.open {
		t.Fatal("esc left the menu open")
	}
	u.mu.Lock()
	u.toPane(paneRooms)
	u.mu.Unlock()
	frame()
	left("the keys in the list", icons+rooms)
}
