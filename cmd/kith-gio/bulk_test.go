//go:build gio

package main

import (
	"context"
	"image"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"gioui.org/io/input"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// bulkKithd is configKithd that also leaves rooms, and can have another writer change
// the config just before the next write lands.
type bulkKithd struct {
	configKithd
	lmu    sync.Mutex
	left   []string
	before func(*config.Config) // another writer's change, made once ahead of the next write
}

func (k *bulkKithd) UpdateConfig(ctx context.Context, r *connect.Request[v1.UpdateConfigRequest]) (*connect.Response[v1.UpdateConfigResponse], error) {
	k.mu.Lock()
	if k.before != nil {
		k.before(&k.cfg)
		k.before, k.rev = nil, k.rev+1
	}
	k.mu.Unlock()
	return k.configKithd.UpdateConfig(ctx, r)
}

func (k *bulkKithd) LeaveRoom(_ context.Context, r *connect.Request[v1.LeaveRoomRequest]) (*connect.Response[v1.LeaveRoomResponse], error) {
	k.lmu.Lock()
	defer k.lmu.Unlock()
	k.left = append(k.left, r.Msg.GetRoomId())
	return connect.NewResponse(&v1.LeaveRoomResponse{}), nil
}

func (k *bulkKithd) leftRooms() []string {
	k.lmu.Lock()
	defer k.lmu.Unlock()
	return slices.Clone(k.left)
}

func (k *bulkKithd) config() config.Config {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.cfg
}

func (k *bulkKithd) change(do func(*config.Config)) {
	k.mu.Lock()
	defer k.mu.Unlock()
	do(&k.cfg)
	k.rev++
}

// bulkUI is a window on k with rooms !a and !b and the rail places Work (a tag) and Fam
// (a space), and a frame that draws the selection's bars at now.
func bulkUI(t *testing.T, k *bulkKithd) (*ui, func(now time.Time)) {
	u := kithdUI(t, k)
	u.pal, u.narrow = themeOf(config.Config{}, config.Device{}), true
	u.rooms = []domain.Room{{ID: "!a", Name: "A"}, {ID: "!b", Name: "B"}}
	u.rail.rows = []domain.RailRow{{Key: "tag:Work", Label: "Work"}, {Key: "Fam", Label: "Fam", Space: "!fam"}}
	u.rail.holds = []map[domain.RoomID]bool{{"!a": true}, {"!b": true}}
	var r input.Router
	return u, func(now time.Time) {
		t.Helper()
		u.mu.Lock()
		defer u.mu.Unlock()
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Now: now,
			Constraints: layout.Exact(image.Pt(360, 700)), Source: r.Source()}
		u.layoutBulk(t.Context(), gtx)
		r.Frame(gtx.Ops)
	}
}

// choose taps ⋮ on the selection's bar, then label in its menu.
func choose(t *testing.T, u *ui, frame func(time.Time), label string) {
	t.Helper()
	frame(time.Now())
	u.mu.Lock()
	u.bulk.more.Click()
	u.mu.Unlock()
	frame(time.Now())
	u.mu.Lock()
	b := u.bulk
	i := slices.IndexFunc(u.bulkActions(b), func(a bulkAction) bool { return a.label == label })
	if !b.menu || i < 0 {
		u.mu.Unlock()
		t.Fatalf("⋮ open %v, offering %q", b.menu, label)
	}
	b.btns[i].Click()
	u.mu.Unlock()
	frame(time.Now())
}

// tapUndo taps the undo bar's Undo.
func tapUndo(u *ui, frame func(time.Time)) {
	u.mu.Lock()
	u.undo.btn.Click()
	u.mu.Unlock()
	frame(time.Now())
}

func showing(u *ui) string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.undo == nil {
		return ""
	}
	return u.undo.text
}

func rule(c config.Config, match string) (config.Rule, bool) {
	i := ownRule(c.Notifications.Rules, match)
	if i < 0 {
		return config.Rule{}, false
	}
	return c.Notifications.Rules[i], true
}

// A room's sheet selects it, a tap adds another, and Mute gives each its own rule, a
// rule it had keeping its name; another writer's rule written as the mute lands, and its
// change to a rule untouched before Undo, both stay. Undo puts back what the mute found:
// the named rule as it was, no rule where there was none.
func TestSelectedRoomsAreMutedAndUndone(t *testing.T) {
	k := &bulkKithd{}
	k.cfg.Notifications.Rules = []config.Rule{{Name: "work", Match: "!a", Show: "mention"}, {Match: "!other", Show: "all"}}
	u, frame := bulkUI(t, k)

	u.mu.Lock()
	u.roomSheet(u.rooms[0])
	s := u.phone.sheet
	s.btns[slices.IndexFunc(s.actions, func(a sheetAction) bool { return a.label == "Select" })].Click()
	u.mu.Unlock()
	frame(time.Now())
	u.mu.Lock()
	u.sheetClicks(t.Context(), layout.Context{Ops: new(op.Ops), Now: time.Now()})
	if !u.roomPicked("!a") || !u.pickRoom("!b") {
		u.mu.Unlock()
		t.Fatalf("Select on !a's sheet left the selection %v", u.bulk)
	}
	u.mu.Unlock()

	k.before = func(c *config.Config) {
		c.Notifications.Rules = append(c.Notifications.Rules, config.Rule{Match: "!c", Show: "none"})
	}
	choose(t, u, frame, "Mute")
	settled(t, u, "the undo bar", func() bool { return u.undo != nil })
	c := k.config()
	if a, _ := rule(c, "!a"); a != (config.Rule{Name: "work", Match: "!a", Show: "none"}) {
		t.Errorf("!a's rule muted to %+v", a)
	}
	if b, ok := rule(c, "!b"); !ok || b.Show != "none" {
		t.Errorf("!b has %+v, %v; want a mute of its own", b, ok)
	}
	if _, ok := rule(c, "!c"); !ok {
		t.Error("the other writer's rule for !c was lost to the mute")
	}
	if got := showing(u); got != "Muted 2 rooms" {
		t.Errorf("the bar says %q", got)
	}

	k.change(func(c *config.Config) { c.Notifications.Rules[ownRule(c.Notifications.Rules, "!other")].Show = "dm" })
	tapUndo(u, frame)
	settled(t, u, "the mute undone", func() bool { r, _ := rule(k.config(), "!a"); return r.Show == "mention" })
	c = k.config()
	if a, _ := rule(c, "!a"); a != (config.Rule{Name: "work", Match: "!a", Show: "mention"}) {
		t.Errorf("Undo left !a's rule %+v", a)
	}
	if _, ok := rule(c, "!b"); ok {
		t.Error("Undo kept the rule the mute gave !b")
	}
	if o, _ := rule(c, "!other"); o.Show != "dm" {
		t.Errorf("Undo took back another writer's change to !other: %+v", o)
	}
	if _, ok := rule(c, "!c"); !ok {
		t.Error("Undo took away another writer's rule")
	}
}

// Leave leaves nothing while its undo bar shows, [gui.notices] undo seconds long: Undo
// there leaves nothing at all; the bar gone by itself, every selected room is left.
func TestLeavingWaitsOutItsUndoBar(t *testing.T) {
	k := &bulkKithd{}
	u, frame := bulkUI(t, k)
	five := 5
	u.device.GUI.Notices.Undo = &five
	pick := func() {
		u.mu.Lock()
		u.selectRoom("!a")
		u.pickRoom("!b")
		u.mu.Unlock()
	}

	pick()
	choose(t, u, frame, "Leave")
	settled(t, u, "the undo bar", func() bool { return u.undo != nil })
	u.mu.Lock()
	left := time.Until(u.undo.until)
	u.mu.Unlock()
	if left < 4*time.Second || left > 5*time.Second {
		t.Errorf("the bar stays %v, want the device's 5s", left)
	}
	frame(time.Now().Add(4 * time.Second))
	tapUndo(u, frame)
	time.Sleep(50 * time.Millisecond) // a leave would have gone by now
	if got := k.leftRooms(); len(got) != 0 || showing(u) != "" {
		t.Fatalf("Undo while the bar showed left %v, bar %q", got, showing(u))
	}

	pick()
	choose(t, u, frame, "Leave")
	settled(t, u, "the undo bar", func() bool { return u.undo != nil })
	frame(time.Now().Add(6 * time.Second))
	settled(t, u, "both rooms left", func() bool { return len(k.leftRooms()) == 2 })
	if got := k.leftRooms(); !slices.Equal(got, []string{"!a", "!b"}) {
		t.Errorf("left %v", got)
	}
}

// Hiding places adds them to [display.rail] hidden, and Undo takes away only those it
// added: a place hidden already stays hidden.
func TestHidingPlacesUndoesOnlyItsOwn(t *testing.T) {
	k := &bulkKithd{}
	k.cfg.Display.Rail.Hidden = []string{"space:Fam"}
	u, frame := bulkUI(t, k)
	u.mu.Lock()
	u.placeSheet(0)
	u.placeAction(t.Context(), "tag:Work", "rail.select")
	u.pickPlace(1)
	u.mu.Unlock()

	choose(t, u, frame, "Hide")
	settled(t, u, "the undo bar", func() bool { return u.undo != nil })
	if got := k.config().Display.Rail.Hidden; !slices.Equal(got, []string{"space:Fam", "tag:Work"}) {
		t.Fatalf("hidden %v", got)
	}
	tapUndo(u, frame)
	settled(t, u, "the hide undone", func() bool { return len(k.config().Display.Rail.Hidden) == 1 })
	if got := k.config().Display.Rail.Hidden; !slices.Equal(got, []string{"space:Fam"}) {
		t.Errorf("Undo left hidden %v", got)
	}
}

// setMuted and restoreRules, over every start a match's own rule can have: none, one
// muted, one at another level, one whose ring alone is none, and a named one; another
// sender's rule on the same match is never touched.
func TestMutingRulesRoundTrips(t *testing.T) {
	starts := map[string][]config.Rule{
		"none":   nil,
		"muted":  {{Match: "!r", Show: "none"}},
		"level":  {{Match: "!r", Show: "mention"}},
		"ring":   {{Match: "!r", Ring: "none"}},
		"named":  {{Name: "n", Match: "!r", Show: "none", Ring: "none"}},
		"sender": {{Match: "!r", Sender: "@x", Show: "none"}},
	}
	for name, start := range starts {
		for _, mute := range []bool{true, false} {
			t.Run(name+"/"+strconv.FormatBool(mute), func(t *testing.T) {
				c := config.Config{}
				c.Notifications.Rules = slices.Clone(start)
				was := setMuted(&c, []string{"!r"}, mute)
				own, ok := rule(c, "!r")
				switch {
				case mute && (!ok || own.Show != "none"):
					t.Errorf("muted to %+v, %v", own, ok)
				case !mute && ok && own.Show == "none":
					t.Errorf("unmuted, still %+v", own)
				case !mute && ok && own == (config.Rule{Match: "!r"}):
					t.Error("unmuting left a rule setting nothing")
				}
				if name == "sender" && !slices.Contains(c.Notifications.Rules, start[0]) {
					t.Error("another sender's rule was touched")
				}
				restoreRules(&c, was)
				if !slices.Equal(c.Notifications.Rules, start) && (len(start) != 0 || len(c.Notifications.Rules) != 0) {
					t.Errorf("restored %+v, want %+v", c.Notifications.Rules, start)
				}
			})
		}
	}
}

// A ticked box and a plain one are the same box: the same size, neither drawn by a font,
// and a screen reader hears which is ticked.
func TestACheckboxTickedIsTheSameBox(t *testing.T) {
	u := &ui{th: material.NewTheme(), pal: themeOf(config.Config{}, config.Device{})}
	var sizes [2]image.Point
	for i, on := range []bool{false, true} {
		var r input.Router
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(400, 100)}, Source: r.Source()}
		sizes[i] = u.checkButton(gtx, new(widget.Clickable), on, true, "Unread line").Size
		r.Frame(gtx.Ops)
		if !slices.ContainsFunc(r.AppendSemantics(nil), func(n input.SemanticNode) bool {
			return n.Desc.Class == semantic.CheckBox && n.Desc.Selected == on
		}) {
			t.Errorf("no checkbox ticked %v", on)
		}
	}
	if sizes[0] != sizes[1] {
		t.Errorf("unticked %v, ticked %v", sizes[0], sizes[1])
	}
}
