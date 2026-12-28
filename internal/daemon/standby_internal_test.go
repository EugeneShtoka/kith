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

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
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
		}, nil,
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
	again := NewStandby(slog.New(slog.DiscardHandler), state, func() string { return "b" }, path, nil, func(context.Context, string, config.Config) {}, nil,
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

// sessionWorld is two bridges, a above b, with one Google Messages account and Google's
// one web session, which whoever connects takes. Each bridge is a real Standby over a
// real State; they hear each other's beats as the wire carries them.
type sessionWorld struct {
	t       *testing.T
	now     time.Time
	dir     string
	b       [2]*sessionBridge
	session string // who has it: a bridge's ID, "browser"
	linked  bool
	refuse  int // the takebacks that fail from now on
	log     []string
}

type sessionBridge struct {
	id        string
	s         *Standby
	state     *State
	connected bool
	slow      bool // connected, it does not catch up
}

const sessionAccount = "phone"

var sessionOwner = string(domain.AccountRooms(domain.ProtocolGMessages, sessionAccount))

func newSessionWorld(t *testing.T) *sessionWorld {
	t.Helper()
	w := &sessionWorld{t: t, now: time.Now(), dir: t.TempDir(), linked: true}
	w.b[0], w.b[1] = &sessionBridge{id: "a"}, &sessionBridge{id: "b"}
	w.start(0)
	w.start(1)
	w.pass(10 * time.Minute)
	return w
}

// start is bridge i's kithd starting, its standby file kept from before.
func (w *sessionWorld) start(i int) {
	ctx, b := context.Background(), w.b[i]
	cfg := config.Config{Failover: config.BridgeFailover{Priority: 10 - 5*i}}
	cfg.GMessages.Accounts = []config.GMessagesAccount{{Name: sessionAccount}}
	b.state, b.connected = NewState(), false
	b.s = NewStandby(slog.New(slog.DiscardHandler), b.state, func() string { return b.id }, filepath.Join(w.dir, b.id), nil,
		func(_ context.Context, network string, c config.Config) {
			connect := len(c.GMessages.Accounts) > 0
			if network != string(domain.ProtocolGMessages) || connect == b.connected {
				return
			}
			b.connected = connect // let go, the adapter reports nothing
			if connect {
				w.take(b.id)
			}
		},
		func(network, account string) {
			if network != string(domain.ProtocolGMessages) || account != sessionAccount {
				w.t.Fatalf("took back %s/%s", network, account)
			}
			w.log = append(w.log, b.id+" asks")
			if o := w.b[1-i]; o.connected && w.session == o.id && w.linked && w.standby(1-i) {
				w.t.Fatalf("%v: %s took the session back in the middle of a visit", w.log, b.id)
			}
			if w.refuse > 0 {
				w.refuse--
				return
			}
			if b.connected && w.session != b.id { // Adapter.TakeBack leaves an active one
				w.take(b.id)
			}
		},
		func(context.Context) ([]domain.Account, error) {
			return []domain.Account{{Network: domain.ProtocolGMessages, Name: sessionAccount, On: domain.RoomOwner(sessionOwner)}}, nil
		})
	b.s.UseConfig(ctx, cfg)
	b.s.rule.start = w.now // the model's clock, not the machine's
}

func (w *sessionWorld) standby(i int) bool {
	_, on := w.b[i].state.standby[NetworkStatus{Network: string(domain.ProtocolGMessages), Account: sessionAccount}.key()]
	return on
}

// take gives who the session, and has every connected bridge report what it sees.
func (w *sessionWorld) take(who string) {
	w.session = who
	w.log = append(w.log, who+" has it")
	for _, b := range w.b {
		if !b.connected {
			continue
		}
		phase := PhaseConnecting // BROWSER_INACTIVE
		if who == b.id {
			phase = PhaseOnline
		}
		b.state.Report(NetworkStatus{Network: string(domain.ProtocolGMessages), Account: sessionAccount, Phase: phase}, w.now)
	}
}

// tick is 30 seconds: the bridge with the session hears its long poll, the beats cross,
// each bridge decides.
func (w *sessionWorld) tick() {
	ctx := context.Background()
	w.now = w.now.Add(30 * time.Second)
	for _, b := range w.b {
		if b.connected && w.session == b.id {
			b.state.Heard(domain.Heard{Network: domain.ProtocolGMessages, Account: sessionAccount, Kind: domain.HeardAnswering, At: w.now})
			if !b.slow {
				b.state.Heard(domain.Heard{Network: domain.ProtocolGMessages, Account: sessionAccount, Kind: domain.HeardCaughtUp, At: w.now})
			}
		}
	}
	for i, b := range w.b {
		o := w.b[1-i]
		if !w.linked {
			b.s.forget(o.id)
			continue
		}
		beat := &v1.StatusResponse{Priority: o.state.Priority()}
		rows := o.state.Networks(ctx, w.now)
		for k := range rows {
			n := &rows[k]
			beat.Networks = append(beat.Networks, &v1.NetworkStatus{
				Network: n.Network, Account: n.Account, Phase: phaseToProto(n.Phase), CaughtUp: n.CaughtUp,
				Standby: n.Standby, HeldBy: n.HeldBy, OnlineAt: timestamppb.New(n.At), AliveAt: timestamppb.New(n.AliveAt),
			})
		}
		// Paired with no name, which still holds.
		b.s.heard(ctx, o.id, "", nil, map[accountName]string{{string(domain.ProtocolGMessages), sessionAccount}: sessionOwner}, beat, w.now)
	}
	for _, b := range w.b {
		b.s.Step(ctx, w.now)
	}
}

func (w *sessionWorld) pass(d time.Duration) {
	for end := w.now.Add(d); w.now.Before(end); {
		w.tick()
	}
}

// TestTheHighestBridgeEndsWithTheOneSession walks every sequence of what moves Google
// Messages' one web session (visits that are quick or never catch up, a takeback that
// fails, the holder restarting, the link cut and healed, time passing), and checks that
// once the bridges settle linked, the higher one has it and the lower one is on standby,
// connected to nothing; and that no visit is cut short (design-failover.md, step 6).
func TestTheHighestBridgeEndsWithTheOneSession(t *testing.T) {
	due := func(w *sessionWorld, slow bool) {
		w.b[1].slow = slow
		w.now = w.now.Add(241 * time.Hour)
	}
	events := []struct {
		name  string
		apply func(w *sessionWorld)
	}{
		{"visit", func(w *sessionWorld) { due(w, false) }},
		{"visit that never catches up", func(w *sessionWorld) { due(w, true) }},
		{"takebacks fail twice", func(w *sessionWorld) { w.refuse = 2 }},
		{"takebacks fail for long", func(w *sessionWorld) { w.refuse = 30 }},
		{"a restarts", func(w *sessionWorld) { w.start(0) }},
		{"b restarts", func(w *sessionWorld) { w.start(1) }},
		{"link cut", func(w *sessionWorld) { w.linked = false }},
		{"link healed", func(w *sessionWorld) { w.linked = true }},
		{"7m", func(w *sessionWorld) { w.pass(7 * time.Minute) }},
	}
	const depth = 3
	runs := 1
	for range depth {
		runs *= len(events)
	}
	for run := range runs {
		w := newSessionWorld(t)
		var names []string
		for k, n := 0, run; k < depth; k, n = k+1, n/len(events) {
			e := events[n%len(events)]
			names = append(names, e.name)
			e.apply(w)
			w.pass(time.Minute)
		}
		w.linked, w.b[1].slow = true, false
		w.pass(2 * time.Hour) // past a retried visit (standbyVisitRetry) and the takebacks refused after it
		if w.session != "a" || !w.b[0].connected || w.standby(0) || w.b[1].connected || !w.standby(1) {
			t.Fatalf("%q: %s has the session; a connected %v standby %v, b connected %v standby %v\n%v", names,
				w.session, w.b[0].connected, w.standby(0), w.b[1].connected, w.standby(1), w.log)
		}
	}
}

// TestASessionTheBrowserTookIsLeft: with no bridge below connecting, a session your
// browser took is not asked back, before a visit or after one it came back from.
func TestASessionTheBrowserTookIsLeft(t *testing.T) {
	w := newSessionWorld(t)
	for _, when := range []string{"before a visit", "after one"} {
		w.log = nil
		w.take("browser")
		w.pass(4 * time.Minute) // within take_over_after: b has not connected
		if w.session != "browser" {
			t.Fatalf("%s: %v, want the browser left with it", when, w.log)
		}
		w.take("a")
		w.pass(time.Minute)
		w.now = w.now.Add(241 * time.Hour)
		w.pass(5 * time.Minute)
	}
}
