//go:build gio

package main

import (
	"context"
	"image"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// A row says when its room last spoke as a phone's list does: the time today, then
// Yesterday, the weekday, the date, and the year once it is another year's.
func TestShortTime(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 20, 8, 0, 0, time.UTC)
	for _, tc := range []struct {
		at   time.Time
		want string
	}{
		{time.Date(2026, 12, 18, 0, 1, 0, 0, time.UTC), "00:01"},
		{time.Date(2026, 12, 17, 23, 59, 0, 0, time.UTC), "Yesterday"},
		{time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC), "Wed"},
		{time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC), "Sat"},
		{time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC), "Dec 11"},
		{time.Date(2025, 12, 31, 9, 0, 0, 0, time.UTC), "Dec 31, 2025"},
		{time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC), "21:00"}, // a clock ahead: still today
	} {
		if got := shortTime(tc.at, now); got != tc.want {
			t.Errorf("shortTime(%v) = %q, want %q", tc.at, got, tc.want)
		}
	}
}

// A room's preview is its newest message of its own timeline: an older one arriving
// late does not replace it, a thread's reply is not one, and an edit of it is.
func TestTheNewestMessageIsThePreview(t *testing.T) {
	t.Parallel()
	u := &ui{}
	room := domain.RoomID("matrix:0123456789abcdef/!r:x")
	at := time.Unix(1_700_000_000, 0)
	newest := domain.Message{ID: "$2", Body: "see you then", Timestamp: at.Add(time.Minute)}
	u.keepLatest(room, newest)
	u.keepLatest(room, domain.Message{ID: "$1", Body: "lunch?", Timestamp: at})
	u.keepLatest(room, domain.Message{ID: "$3", Body: "in a thread", ThreadRoot: "$2", Timestamp: at.Add(time.Hour)})
	if got := u.phone.latest[room]; got.ID != "$2" {
		t.Fatalf("preview %q, want the newest of the room's own timeline", got.Body)
	}
	edited := newest
	edited.Body, edited.Timestamp = "see you at 8", at // an edit may carry the original's time
	u.keepLatest(room, edited)
	if got := u.phone.latest[room]; got.Body != "see you at 8" {
		t.Errorf("preview %q after its edit", got.Body)
	}
	u.keepLatest(room, domain.Message{ID: "$2", ThreadRoot: "$2", Body: "a thread's root", Timestamp: at.Add(2 * time.Minute)})
	if got := u.phone.latest[room]; got.Body != "a thread's root" {
		t.Errorf("a thread's root is the room's own message, preview %q", got.Body)
	}
}

// A place tapped on the bottom bar is the one the top bar names in that same frame,
// not one frame later: Gio draws nothing more until the next event.
func TestAPlaceTappedIsNamedAtOnce(t *testing.T) {
	u := &ui{th: material.NewTheme(), pal: themeOf(config.Config{}, config.Device{}), narrow: true}
	u.rail.rows = []domain.RailRow{{Key: "work", Label: "Work"}, {Key: "friends", Label: "Friends"}}
	u.rail.holds = make([]map[domain.RoomID]bool, 2)
	u.rail.btns = make([]widget.Clickable, 2)
	u.rail.btns[1].Click()
	var r input.Router
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(400, 800)), Source: r.Source()}
	u.layoutPhone(context.Background(), gtx)
	r.Frame(gtx.Ops)
	var labels []string
	for _, n := range r.AppendSemantics(nil) {
		labels = append(labels, n.Desc.Label)
	}
	if !slices.Contains(labels, "Friends") || slices.Contains(labels, "Work") {
		t.Errorf("after tapping Friends the frame names %q", labels)
	}
}

// phoneUI is a phone's window on a kithd that answers nothing, and frame draws it
// once, returning what it names for a screen reader.
func phoneUI(t *testing.T) (*ui, *input.Router, func() []string) {
	t.Helper()
	u := kithdUI(t, backendv1connect.UnimplementedBackendServiceHandler{})
	u.devicePath = filepath.Join(t.TempDir(), "device.toml")
	u.pal, u.narrow, u.rooms = themeOf(config.Config{}, config.Device{}), true, []domain.Room{}
	r := new(input.Router)
	return u, r, func() []string {
		t.Helper()
		u.mu.Lock()
		defer u.mu.Unlock()
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(360, 800)), Source: r.Source()}
		u.layoutPhone(t.Context(), gtx)
		r.Frame(gtx.Ops)
		var labels []string
		nodes := r.AppendSemantics(nil)
		for i := range nodes {
			labels = append(labels, nodes[i].Desc.Label+nodes[i].Desc.Description)
		}
		return labels
	}
}

// tap clicks btn under the window's lock, then draws the frame that takes it and the
// one after.
func tap(u *ui, frame func() []string, btn *widget.Clickable) []string {
	u.mu.Lock()
	btn.Click()
	u.mu.Unlock()
	frame()
	return frame()
}

// back is Android's back key, and the frame that takes it.
func back(r *input.Router, frame func() []string) {
	r.Queue(key.Event{Name: key.NameBack, State: key.Press})
	frame()
}

// The list bar's ⋮ opens a menu of message search, People and Settings, never
// the profile, which Settings has; Settings fills the list's place, laid out for the
// phone, and Android's back closes the menu, then the page.
func TestThePhoneMenuReachesSettingsAndBackLeavesThem(t *testing.T) {
	u, r, frame := phoneUI(t)
	u.profiles = profileMenu{names: []string{"Home", "Work"}, current: "Home"}
	if labels := frame(); !slices.Contains(labels, "More") {
		t.Fatalf("the list bar offers no menu: %q", labels)
	}
	labels := tap(u, frame, &u.phone.more)
	if !slices.Contains(labels, "Search messages") || !slices.Contains(labels, "People") || !slices.Contains(labels, "Settings") ||
		slices.ContainsFunc(labels, func(l string) bool { return strings.HasPrefix(l, "Profile") }) {
		t.Fatalf("the menu shows %q", labels)
	}
	back(r, frame)
	if u.phone.menu {
		t.Fatal("back left the menu open")
	}
	tap(u, frame, &u.phone.more)
	if labels := tap(u, frame, &u.phone.set); u.settings == nil || u.phone.menu || !slices.Contains(labels, "Done") {
		t.Fatalf("Settings did not show the page: %q", labels)
	}
	back(r, frame)
	if u.settings != nil {
		t.Error("back left the page open")
	}
}

// Search messages shows the field over the list, everywhere or in the place shown;
// its hits take the list's place. Back puts away the hits, then the field.
func TestThePhoneSearchesMessagesAndBackPutsItAway(t *testing.T) {
	u, r, frame := phoneUI(t)
	u.searchScope = scopeRoom // as search.room left it: a phone's list has no room beside it
	frame()
	tap(u, frame, &u.phone.more)
	if labels := tap(u, frame, &u.phone.toSearch); !u.phone.seeking || !slices.Contains(labels, "Everywhere") {
		t.Fatalf("no search field: %q", labels)
	}
	if tap(u, frame, &u.nav.scope); u.searchScope != scopeRow {
		t.Fatalf("scope %v after one tap, want This place", u.searchScope)
	}
	if tap(u, frame, &u.nav.scope); u.searchScope != scopeAll {
		t.Fatalf("scope %v after two taps, want Everywhere", u.searchScope)
	}
	u.mu.Lock()
	u.search.SetText("hello")
	u.runSearch(t.Context())
	u.mu.Unlock()
	settled(t, u, "the search answered", func() bool { return u.searching != nil && !u.searching.busy })
	if labels := frame(); !slices.ContainsFunc(labels, func(l string) bool { return strings.HasPrefix(l, "Search failed") }) {
		t.Fatalf("the hits are not listed: %q", labels)
	}
	back(r, frame)
	if u.searching != nil || !u.phone.seeking {
		t.Fatalf("first back: hits %v, field %v", u.searching != nil, u.phone.seeking)
	}
	back(r, frame)
	if u.phone.seeking || u.search.Text() != "" {
		t.Error("second back left the field")
	}
}

// The list bar's magnifier opens Go to, and back closes it.
func TestThePhoneOpensGoToAndBackClosesIt(t *testing.T) {
	u, r, frame := phoneUI(t)
	frame()
	if tap(u, frame, &u.phone.find); u.going == nil {
		t.Fatal("Go to did not open")
	}
	back(r, frame)
	if u.going != nil {
		t.Error("back left Go to open")
	}
}

// People opens from the menu, and back closes it.
func TestThePhoneOpensPeopleAndBackClosesThem(t *testing.T) {
	u, r, frame := phoneUI(t)
	u.profiles = profileMenu{names: []string{"home", "work"}, current: "home"}
	frame()
	if labels := tap(u, frame, &u.phone.more); !slices.Contains(labels, "Profile: home") {
		t.Fatalf("two profiles, no profile row: %q", labels)
	}
	tap(u, frame, &u.phone.toPeople)
	if u.people == nil {
		t.Fatal("People did not open")
	}
	back(r, frame)
	if u.people != nil {
		t.Error("back left People open")
	}
}

// On a phone a row's parts wrap onto the lines they fit, 4 dp apart, and one that
// shares the room left takes a line of its own; a wide window keeps them on one line.
func TestARowWrapsOnAPhone(t *testing.T) {
	box := func(w, h int) layout.Widget {
		return func(gtx C) D { return D{Size: gtx.Constraints.Constrain(image.Pt(w, h))} }
	}
	cells := []cell{rigid(box(40, 10)), rigid(box(40, 20)), rigid(box(40, 10)), grow(1, box(10, 5)), rigid(box(30, 10))}
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1}, Constraints: layout.Constraints{Max: image.Pt(100, 1000)}}
	u := &ui{narrow: true}
	if got, want := u.row(gtx, cells...).Size, image.Pt(100, 20+4+10+4+5+4+10); got != want {
		t.Errorf("wrapped to %v, want %v", got, want)
	}
	u.narrow = false
	if got, want := u.row(gtx, cells...).Size, image.Pt(100, 20); got != want {
		t.Errorf("wide row is %v, want %v", got, want)
	}
}

// Back leaves the open room current, its row still marked; a tap on that row shows the
// room again, as on any other.
func TestATapOnTheRoomBackLeftShowsItAgain(t *testing.T) {
	u, _, frame := phoneUI(t)
	u.takeRooms(u.beginRoomRead(), []domain.Room{{ID: "!a", Name: "Alpha"}})
	u.current = "!a" // as back leaves it: the list shown, the room still current
	frame()
	u.mu.Lock()
	u.roomBtns[0].Click()
	u.mu.Unlock()
	frame() // takes the tap; the room would be drawn from the next
	if !u.phone.roomShown {
		t.Error("a tap on the room back left did not show it again")
	}
}
