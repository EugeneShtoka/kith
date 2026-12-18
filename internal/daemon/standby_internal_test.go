package daemon

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/setup"
)

const modelTick = 30 * time.Second // a beat each way per tick

var modelTimes = setup.Standby{
	StaleAfter: 90 * time.Second, StandDownAfter: 2 * time.Minute, TakeOverAfter: 5 * time.Minute,
	StandbyConnectEvery: 24 * time.Hour, StandbyConnectGMessagesEvery: 240 * time.Hour,
}

const modelKey = "WhatsApp\x00IL"

type linkState int

const (
	linkOpen    linkState = iota
	linkDropped           // the stream ends: the other side learns at once
	linkSilent            // the stream stays open and carries nothing
)

// modelBridge is one bridge of the model: its own rule, what it has heard of the
// others, and whether the account would hold there if connected (stuck: it would not).
type modelBridge struct {
	id       string
	priority int32
	skew     time.Duration
	up       bool
	stuck    bool
	rule     *standbyRule
	v        standbyVerdict
	seen     map[int]*standbyPeer
	online   bool
	onlineAt time.Time
	// shown is, per tick since its start, whether a bridge above it was shown fresh and
	// holding the account: the model's own record, against which the hold times are checked.
	shown []bool
}

type modelWorld struct {
	t0    time.Time
	ticks int
	b     []*modelBridge
	link  map[[2]int]linkState
	fail  []string
}

func newModelWorld(priorities []int32, skews []time.Duration) *modelWorld {
	w := &modelWorld{t0: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC), link: map[[2]int]linkState{}}
	for i, p := range priorities {
		w.b = append(w.b, &modelBridge{id: string(rune('a' + i)), priority: p, skew: skews[i], up: true})
		w.restart(i)
	}
	return w
}

func (w *modelWorld) now() time.Time { return w.t0.Add(time.Duration(w.ticks) * modelTick) }

func (w *modelWorld) clock(i int) time.Time { return w.now().Add(w.b[i].skew) }

func pair(i, j int) [2]int { return [2]int{min(i, j), max(i, j)} }

// restart is bridge i's kithd starting afresh, its account's owner already known.
func (w *modelWorld) restart(i int) {
	b := w.b[i]
	times := modelTimes
	times.Priority = b.priority
	b.rule = newStandbyRule(times, b.id, w.clock(i))
	b.seen, b.v, b.online, b.shown = map[int]*standbyPeer{}, standbyVerdict{}, false, nil
}

// above is whether bridge j ranks above bridge i (call 3).
func (w *modelWorld) above(j, i int) bool {
	a, b := w.b[j], w.b[i]
	return a.priority > b.priority || a.priority == b.priority && a.id < b.id
}

// tick sends every beat across the links and has every bridge decide.
func (w *modelWorld) tick() {
	w.ticks++
	rows := make([]NetworkStatus, len(w.b))
	for i, b := range w.b {
		if !b.up {
			continue
		}
		online := b.v.Connect && !b.stuck
		if online && !b.online {
			b.onlineAt = w.clock(i)
		}
		b.online = online
		rows[i] = NetworkStatus{Network: "WhatsApp", Account: "IL", Phase: PhaseConnecting, Standby: b.v.Standby, HeldBy: b.v.HeldBy}
		if online {
			rows[i].Phase, rows[i].CaughtUp, rows[i].AliveAt, rows[i].At = PhaseOnline, true, w.clock(i), b.onlineAt
		}
	}
	for j, r := range w.b {
		if !r.up {
			continue
		}
		for i, s := range w.b {
			if i == j {
				continue
			}
			p := r.seen[i]
			if p == nil {
				p = &standbyPeer{ID: s.id, Name: s.id}
				r.seen[i] = p
			}
			switch {
			case !s.up || w.link[pair(i, j)] == linkDropped:
				p.Open, p.Failed = false, true
			case w.link[pair(i, j)] == linkSilent:
			default:
				held, _ := rows[i].Held(w.clock(j)) // judged on the receiver's clock
				*p = standbyPeer{ID: s.id, Name: s.id, Open: true, At: w.clock(j), Priority: s.priority, Held: map[string]bool{"wa": held}}
			}
		}
	}
	for j, r := range w.b {
		if !r.up {
			continue
		}
		now := w.clock(j)
		var peers []standbyPeer
		shown := false
		for i := range w.b {
			if p := r.seen[i]; p != nil {
				peers = append(peers, *p)
				shown = shown || w.above(i, j) && p.Open && !p.At.IsZero() && now.Sub(p.At) < modelTimes.StaleAfter && p.Held["wa"]
			}
		}
		r.shown = append(r.shown, shown)
		decided := r.rule.marks[modelKey] != nil && r.rule.marks[modelKey].decided
		v := r.rule.step(now, []standbyAccount{{Network: "WhatsApp", Name: "IL", On: "wa", CaughtUp: r.online, OnlineAt: r.onlineAt}}, peers)[modelKey]
		switch {
		case decided && !r.v.Standby && v.Standby && !r.lastShown(modelTimes.StandDownAfter, true):
			w.fail = append(w.fail, fmt.Sprintf("tick %d: %s stood down before a higher bridge held it for %s", w.ticks, r.id, modelTimes.StandDownAfter))
		case decided && r.v.Standby && !v.Standby && !r.lastShown(modelTimes.TakeOverAfter, false):
			w.fail = append(w.fail, fmt.Sprintf("tick %d: %s took over before %s with no higher bridge holding", w.ticks, r.id, modelTimes.TakeOverAfter))
		}
		switch {
		case r.rule.marks[modelKey].decided && !v.Standby && r.lastShown(modelTimes.StandDownAfter, true):
			w.fail = append(w.fail, fmt.Sprintf("tick %d: %s still connected after a higher bridge held it for %s", w.ticks, r.id, modelTimes.StandDownAfter))
		case r.rule.marks[modelKey].decided && v.Standby && r.lastShown(modelTimes.TakeOverAfter, false):
			w.fail = append(w.fail, fmt.Sprintf("tick %d: %s still on standby after %s with no higher bridge holding", w.ticks, r.id, modelTimes.TakeOverAfter))
		}
		r.v = v
	}
}

// lastShown is every tick within the last d (inclusive) showing want, and d covered.
func (b *modelBridge) lastShown(d time.Duration, want bool) bool {
	n := int(d/modelTick) + 1
	if len(b.shown) < n {
		return false
	}
	for _, s := range b.shown[len(b.shown)-n:] {
		if s != want {
			return false
		}
	}
	return true
}

// components is the bridges up, grouped by the open links between them.
func (w *modelWorld) components() [][]int {
	seen := map[int]bool{}
	var out [][]int
	for i, b := range w.b {
		if !b.up || seen[i] {
			continue
		}
		comp, queue := []int{}, []int{i}
		seen[i] = true
		for len(queue) > 0 {
			k := queue[0]
			queue = queue[1:]
			comp = append(comp, k)
			for j, o := range w.b {
				if o.up && !seen[j] && j != k && w.link[pair(j, k)] == linkOpen {
					seen[j] = true
					queue = append(queue, j)
				}
			}
		}
		out = append(out, comp)
	}
	return out
}

// settled checks the account once nothing has happened for long. Beats are not
// relayed, so a bridge goes by the ones it hears itself: going down the ranks, a
// bridge not stuck holds it exactly when no bridge above it that it hears holds it
// (two hold it across a partition); bridges that hear one another and are all stuck
// still have it connected on one.
func (w *modelWorld) settled() []string {
	order := make([]int, 0, len(w.b))
	for i, b := range w.b {
		if b.up {
			order = append(order, i)
		}
	}
	slices.SortFunc(order, func(i, j int) int {
		return cmp.Or(cmp.Compare(w.b[j].priority, w.b[i].priority), cmp.Compare(w.b[i].id, w.b[j].id))
	})
	want := map[int]bool{}
	var fail []string
	for k, i := range order {
		b := w.b[i]
		want[i] = !b.stuck && !slices.ContainsFunc(order[:k], func(j int) bool { return want[j] && w.link[pair(i, j)] == linkOpen })
		if holds := !b.stuck && b.v.Connect && !b.v.Standby; holds != want[i] {
			fail = append(fail, fmt.Sprintf("%s holds it: %v, want %v", b.id, holds, want[i]))
		}
	}
	for _, comp := range w.components() {
		if !slices.ContainsFunc(comp, func(i int) bool { return !w.b[i].stuck }) &&
			!slices.ContainsFunc(comp, func(i int) bool { return w.b[i].v.Connect && !w.b[i].v.Standby }) {
			fail = append(fail, fmt.Sprintf("side %v: every bridge stuck and the account connected on none", w.ids(comp)))
		}
	}
	return fail
}

func (w *modelWorld) ids(comp []int) []string {
	out := make([]string, 0, len(comp))
	for _, i := range comp {
		out = append(out, w.b[i].id)
	}
	return out
}

// modelEvent is one thing that happens to the bridges, or false when it would change
// nothing in w.
type modelEvent struct {
	name  string
	apply func(w *modelWorld) bool
}

func modelEvents(n int) []modelEvent {
	var out []modelEvent
	for i := range n {
		for j := i + 1; j < n; j++ {
			for _, st := range []struct {
				name  string
				state linkState
			}{{"dropped", linkDropped}, {"silent", linkSilent}, {"healed", linkOpen}} {
				out = append(out, modelEvent{fmt.Sprintf("%c-%c %s", 'a'+i, 'a'+j, st.name), func(w *modelWorld) bool {
					if w.link[pair(i, j)] == st.state {
						return false
					}
					w.link[pair(i, j)] = st.state
					return true
				}})
			}
		}
		out = append(out,
			modelEvent{fmt.Sprintf("%c down", 'a'+i), func(w *modelWorld) bool {
				ok := w.b[i].up
				w.b[i].up = false
				return ok
			}},
			modelEvent{fmt.Sprintf("%c up", 'a'+i), func(w *modelWorld) bool {
				if w.b[i].up {
					return false
				}
				w.b[i].up = true
				w.restart(i)
				return true
			}},
			modelEvent{fmt.Sprintf("%c stuck", 'a'+i), func(w *modelWorld) bool {
				ok := !w.b[i].stuck
				w.b[i].stuck = true
				return ok
			}},
			modelEvent{fmt.Sprintf("%c unstuck", 'a'+i), func(w *modelWorld) bool {
				ok := w.b[i].stuck
				w.b[i].stuck = false
				return ok
			}})
	}
	return append(out,
		modelEvent{"30s", func(*modelWorld) bool { return true }},
		modelEvent{"3m", func(w *modelWorld) bool {
			for range 5 {
				w.tick()
			}
			return true
		}})
}

// TestEachAccountSettlesOnTheHighestBridgeHoldingIt walks every sequence of events
// (links dropped, silent and healed, bridges down and back, the account stuck and not
// at each, time passing) from named starts, then lets the bridges settle, and checks
// each side of a partition holds the account on exactly its highest bridge not stuck,
// and that no bridge moved inside its hold times on the way (design-failover.md,
// step 6's failure review).
func TestEachAccountSettlesOnTheHighestBridgeHoldingIt(t *testing.T) {
	starts := []struct {
		name       string
		priorities []int32
		skews      []time.Duration
		cold       bool // started together, not settled first
		depth      int
	}{
		{"two bridges, settled", []int32{10, 5}, []time.Duration{0, 0}, false, 4},
		{"two bridges, started together", []int32{10, 5}, []time.Duration{0, 0}, true, 3},
		{"two bridges, clocks 60s apart", []int32{10, 5}, []time.Duration{30 * time.Second, -30 * time.Second}, false, 3},
		{"three bridges, two of equal priority, settled", []int32{10, 5, 5}, []time.Duration{0, 0, 0}, false, 3},
		{"three bridges, the lowest first in the list, settled", []int32{1, 10, 5}, []time.Duration{0, 0, 0}, false, 3},
		{"three bridges, started together", []int32{10, 5, 5}, []time.Duration{0, 0, 0}, true, 2},
	}
	for _, s := range starts {
		t.Run(s.name, func(t *testing.T) {
			events := modelEvents(len(s.priorities))
			start := func() *modelWorld {
				w := newModelWorld(s.priorities, s.skews)
				if !s.cold {
					for range 40 {
						w.tick()
					}
				}
				return w
			}
			if f := start().settledAfter(); !s.cold && len(f) > 0 {
				t.Fatalf("the start does not settle: %v", f)
			}
			failed := 0
			var walk func(seq []int)
			walk = func(seq []int) {
				if failed > 5 {
					return
				}
				w := start()
				var names []string
				for _, e := range seq {
					if !events[e].apply(w) {
						return // a no-op: the shorter sequence covers it
					}
					names = append(names, events[e].name)
					w.tick()
				}
				if f := w.settledAfter(); len(f) > 0 { // w.fail included
					failed++
					t.Errorf("after [%s]: %s", strings.Join(names, ", "), strings.Join(f, "; "))
					return
				}
				if len(seq) < s.depth {
					for e := range events {
						walk(append(slices.Clone(seq), e))
					}
				}
			}
			walk(nil)
		})
	}
}

// settledAfter lets the bridges run 30 minutes with nothing happening, checks nothing
// moved in the last 10, and checks where the account settled.
func (w *modelWorld) settledAfter() []string {
	for range 40 {
		w.tick()
	}
	before := make([]standbyVerdict, len(w.b))
	for i, b := range w.b {
		before[i] = b.v
	}
	for range 20 {
		w.tick()
	}
	fail := slices.Clone(w.fail)
	for i, b := range w.b {
		if b.up && b.v != before[i] {
			fail = append(fail, fmt.Sprintf("%s still moving: %+v then %+v", b.id, before[i], b.v))
		}
	}
	return append(fail, w.settled()...)
}

// TestABridgeWithNoPriorityIsNeverOnStandby: a bridge with no priority connects its
// accounts whoever holds them, as before standby bridges.
func TestABridgeWithNoPriorityIsNeverOnStandby(t *testing.T) {
	w := newModelWorld([]int32{10, 0}, []time.Duration{0, 0})
	for range 40 {
		w.tick()
	}
	if v := w.b[1].v; v.Standby || !v.Connect {
		t.Fatalf("the bridge with no priority: %+v, want connected and not on standby", v)
	}
	if v := w.b[0].v; v.Standby || !v.Connect {
		t.Fatalf("the bridge with a priority, above one with none: %+v, want connected", v)
	}
}

// TestAStandbyAccountConnectsToStayLinked: an account on standby connects once its
// network's interval has passed since it was last caught up here (Google Messages'
// own, longer), until it is caught up again; one that does not catch up is let go
// after standbyVisitFor and tried again after standbyVisitRetry.
func TestAStandbyAccountConnectsToStayLinked(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	times := modelTimes
	times.Priority = 5
	higher := func(at time.Time) []standbyPeer {
		return []standbyPeer{{ID: "a", Name: "homelab", Open: true, At: at, Priority: 10, Held: map[string]bool{"wa": true, "gm": true}}}
	}
	for _, c := range []struct {
		network, on string
		every       time.Duration
	}{
		{"WhatsApp", "wa", times.StandbyConnectEvery},
		{string(domain.ProtocolGMessages), "gm", times.StandbyConnectGMessagesEvery},
	} {
		t.Run(c.network, func(t *testing.T) {
			r := newStandbyRule(times, "b", t0)
			key := c.network + "\x00IL"
			acc := standbyAccount{Network: c.network, Name: "IL", On: c.on}
			at := t0.Add(time.Minute)
			if v := r.step(at, []standbyAccount{acc}, higher(at))[key]; v.Connect || !v.Standby || v.HeldBy != "homelab" {
				t.Fatalf("held above at the start: %+v, want on standby, held by homelab", v)
			}
			at = t0.Add(c.every - time.Minute)
			if v := r.step(at, []standbyAccount{acc}, higher(at))[key]; v.Connect {
				t.Fatalf("before its interval: %+v, want not connected", v)
			}
			at = t0.Add(c.every + 2*time.Minute)
			if v := r.step(at, []standbyAccount{acc}, higher(at))[key]; !v.Connect || !v.Standby {
				t.Fatalf("its interval passed: %+v, want connected and still on standby", v)
			}
			stale := acc
			stale.CaughtUp, stale.OnlineAt = true, t0 // a row left from before: not this connect's
			at = at.Add(time.Minute)
			if v := r.step(at, []standbyAccount{stale}, higher(at))[key]; !v.Connect {
				t.Fatalf("an old row caught up: %+v, want still connected", v)
			}
			at = at.Add(standbyVisitFor)
			if v := r.step(at, []standbyAccount{acc}, higher(at))[key]; v.Connect {
				t.Fatalf("not caught up within %s: %+v, want let go", standbyVisitFor, v)
			}
			at = at.Add(time.Minute)
			if v := r.step(at, []standbyAccount{acc}, higher(at))[key]; v.Connect {
				t.Fatalf("a minute after a failed connect: %+v, want left until %s passed", v, standbyVisitRetry)
			}
			at = at.Add(standbyVisitRetry)
			if v := r.step(at, []standbyAccount{acc}, higher(at))[key]; !v.Connect {
				t.Fatalf("an hour after a failed connect: %+v, want tried again", v)
			}
			caught := acc
			caught.CaughtUp, caught.OnlineAt = true, at
			at = at.Add(time.Minute)
			r.step(at, []standbyAccount{caught}, higher(at))
			at = at.Add(time.Minute)
			if v := r.step(at, []standbyAccount{acc}, higher(at))[key]; v.Connect {
				t.Fatalf("caught up: %+v, want let go", v)
			}
			at = at.Add(c.every - time.Hour)
			if v := r.step(at, []standbyAccount{acc}, higher(at))[key]; v.Connect {
				t.Fatalf("within its interval of the catch-up: %+v, want not connected", v)
			}
		})
	}
}

// TestStandbyHandsEachNetworkOneAccountAtATime: the networks are handed one account's
// change per call, never one account gone and another come at once (which Signal reads
// as a rename, moving the link), and the standby file keeps whose each account is.
func TestStandbyHandsEachNetworkOneAccountAtATime(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{Failover: config.BridgeFailover{Priority: 5}}
	cfg.Signal.Accounts = []config.SignalAccount{{Name: "IL"}, {Name: "US"}}
	state := NewState()
	type handed struct{ names []string }
	var calls []handed
	path := filepath.Join(t.TempDir(), "standby.toml")
	online := map[string]bool{} // before the networks start, none is listed
	s := NewStandby(slog.New(slog.DiscardHandler), state, func() string { return "b" }, path, nil,
		func(_ context.Context, network string, c config.Config) {
			if network == "Signal" {
				calls = append(calls, handed{c.Signal.AccountNames()})
			}
		},
		func(context.Context) ([]domain.Account, error) {
			var out []domain.Account
			for _, name := range []string{"IL", "US"} {
				if online[name] {
					out = append(out, domain.Account{Network: domain.ProtocolSignal, Name: name, On: domain.AccountRooms(domain.ProtocolSignal, strings.ToLower(name))})
				}
			}
			return out, nil
		})
	s.UseConfig(ctx, cfg) // owners not known yet: both connect, to learn them
	if got := calls[len(calls)-1].names; !slices.Equal(got, []string{"IL", "US"}) {
		t.Fatalf("handed at the start %v, want both", got)
	}
	online["IL"], online["US"] = true, true
	t0 := time.Now()
	s.Step(ctx, t0)
	// A higher bridge holds IL; US is free.
	s.mu.Lock()
	s.peers["a"] = &standbyPeer{ID: "a", Name: "homelab", Open: true, Priority: 10,
		Held: map[string]bool{string(domain.AccountRooms(domain.ProtocolSignal, "il")): true, string(domain.AccountRooms(domain.ProtocolSignal, "us")): true}}
	s.mu.Unlock()
	for at := t0; at.Before(t0.Add(3 * time.Minute)); at = at.Add(10 * time.Second) {
		s.mu.Lock()
		s.peers["a"].At = at
		s.mu.Unlock()
		s.Step(ctx, at)
	}
	var prev []string
	for i, c := range calls {
		if i > 0 {
			gone := slices.DeleteFunc(slices.Clone(prev), func(n string) bool { return slices.Contains(c.names, n) })
			came := slices.DeleteFunc(slices.Clone(c.names), func(n string) bool { return slices.Contains(prev, n) })
			if len(gone)+len(came) > 1 {
				t.Fatalf("call %d handed %v after %v: more than one account changed at once", i, c.names, prev)
			}
		}
		prev = c.names
	}
	if len(prev) != 0 {
		t.Fatalf("handed last %v, want both accounts let go to the higher bridge", prev)
	}
	again := NewStandby(slog.New(slog.DiscardHandler), state, func() string { return "b" }, path, nil, func(context.Context, string, config.Config) {},
		func(context.Context) ([]domain.Account, error) { return nil, nil })
	if on := again.saved["Signal\x00IL"].On; on != string(domain.AccountRooms(domain.ProtocolSignal, "il")) {
		t.Fatalf("after a restart IL's owner is %q, want the one learned", on)
	}
}

// TestAStandbyAccountIsNeverHeld: an account on standby, connected and caught up only
// to stay linked, is not held, so no client or bridge takes it from there.
func TestAStandbyAccountIsNeverHeld(t *testing.T) {
	now := time.Now()
	n := NetworkStatus{Network: "WhatsApp", Account: "IL", Phase: PhaseOnline, CaughtUp: true, At: now.Add(-time.Minute), AliveAt: now, Standby: true, HeldBy: "homelab"}
	if held, why := n.Held(now); held || !strings.Contains(why, "homelab") {
		t.Fatalf("a standby account connected to stay linked: held %v (%s), want not held, saying who holds it", held, why)
	}
}
