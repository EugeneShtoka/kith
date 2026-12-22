//go:build gio

package main

import (
	"context"
	"image"
	"path/filepath"
	"slices"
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

// The list bar's gear opens Settings in the list's place, laid out for the phone, and
// Android's back closes it again.
func TestThePhoneReachesSettingsAndBackLeavesThem(t *testing.T) {
	u := kithdUI(t, backendv1connect.UnimplementedBackendServiceHandler{})
	u.devicePath = filepath.Join(t.TempDir(), "device.toml")
	u.pal, u.narrow = themeOf(config.Config{}, config.Device{}), true
	var r input.Router
	frame := func() []string {
		t.Helper()
		u.mu.Lock()
		defer u.mu.Unlock()
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(360, 800)), Source: r.Source()}
		u.layoutPhone(t.Context(), gtx)
		r.Frame(gtx.Ops)
		var labels []string
		for _, n := range r.AppendSemantics(nil) {
			labels = append(labels, n.Desc.Label+n.Desc.Description)
		}
		return labels
	}
	if labels := frame(); !slices.Contains(labels, "Settings") {
		t.Fatalf("the list bar offers no Settings: %q", labels)
	}
	u.mu.Lock()
	u.phone.settings.Click()
	u.mu.Unlock()
	frame()
	if labels := frame(); u.settings == nil || !slices.Contains(labels, "Done") {
		t.Fatalf("the gear did not show the page: %q", labels)
	}
	r.Queue(key.Event{Name: key.NameBack, State: key.Press})
	frame()
	if u.settings != nil {
		t.Error("back left the page open")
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
