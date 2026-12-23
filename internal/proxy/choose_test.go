package proxy

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/setup"
)

// beatStep is one thing a bridge's beat does, or the clock passing.
type beatStep struct {
	name   string
	bridge int // -1: the clock
	do     func(b *modelBridge)
}

// modelBridge is a bridge as the test drives it: its stream open, beating (each tick
// sends a beat while open), and whether it holds the account.
type modelBridge struct {
	open, beating, holds bool
	priority             int32
}

// tick is how far the clock moves at once: a beat's interval.
const tick = 30 * time.Second

func beatSteps(bridges int) []beatStep {
	steps := []beatStep{{name: "30 s pass", bridge: -1}}
	for b := range bridges {
		steps = append(steps,
			beatStep{fmt.Sprintf("%d holds", b), b, func(m *modelBridge) { m.open, m.beating, m.holds = true, true, true }},
			beatStep{fmt.Sprintf("%d stuck", b), b, func(m *modelBridge) { m.open, m.beating, m.holds = true, true, false }},
			beatStep{fmt.Sprintf("%d silent", b), b, func(m *modelBridge) { m.beating = false }},
			beatStep{fmt.Sprintf("%d drops", b), b, func(m *modelBridge) { m.open, m.beating = false, false }},
		)
	}
	return steps
}

// Concurrent, against the hold times: every sequence of beat steps (hold, stuck,
// silent, dropped, at each bridge, and the clock passing) from named starts, two
// bridges to five steps and three to four, the second run with the third ranked first.
// After each step the account is where a model that keeps its own record of how long
// each bridge has held it says: on its bridge while that holds it, unless a higher one
// has held it for MoveBackAfter; at the highest holder at once when its own does not;
// on the first fresh bridge that lists it when its own is not fresh and none holds it.
func TestAnAccountMovesOnlyAsTheHoldTimesSay(t *testing.T) {
	t.Parallel()
	times := setup.FailoverTimes{StaleAfter: 90 * time.Second, MoveBackAfter: 2 * time.Minute}
	starts := map[string][]modelBridge{
		"all hold":         {{open: true, beating: true, holds: true}, {open: true, beating: true, holds: true}},
		"the second holds": {{open: true, beating: true}, {open: true, beating: true, holds: true}},
		"the first down":   {{}, {open: true, beating: true, holds: true}},
		"three, ranked":    {{open: true, beating: true, holds: true}, {open: true, beating: true, holds: true}, {open: true, beating: true, holds: true, priority: 1}},
	}
	for name, start := range starts {
		depth := 5
		if len(start) == 3 {
			depth = 4
		}
		steps := beatSteps(len(start))
		var walk func(seq []beatStep)
		walk = func(seq []beatStep) {
			if err := runBeats(times, start, seq); err != nil {
				t.Fatalf("%s, then %s: %v", name, names(seq), err)
			}
			if len(seq) == depth {
				return
			}
			for _, s := range steps {
				walk(append(slices.Clip(seq), s))
			}
		}
		walk(nil)
	}
}

func names(seq []beatStep) string {
	out := make([]string, len(seq))
	for i, s := range seq {
		out[i] = s.name
	}
	return strings.Join(out, ", ")
}

// runBeats plays seq from start against a chooser, checking it after every step.
func runBeats(times setup.FailoverTimes, start []modelBridge, seq []beatStep) error {
	now := time.Unix(1_700_000_000, 0)
	bridges := append([]modelBridge(nil), start...)
	seenAt := make([]seen, len(bridges))
	since := make([]time.Time, len(bridges)) // the model's: held without a break since
	c := newChooser(times, now.Add(-time.Hour))
	cur := -1
	beat := func(b int) {
		m := bridges[b]
		seenAt[b].open, seenAt[b].priority = m.open, m.priority
		if m.open && m.beating {
			seenAt[b].at = now
			seenAt[b].owners = map[string]bool{"wa:x/": m.holds}
		}
		if !m.open {
			seenAt[b].failed = true
		}
	}
	for b := range bridges {
		beat(b)
	}
	check := func(step string) error {
		// The model's own: the stream open, and a beat within StaleAfter.
		fresh := func(b int) bool {
			return bridges[b].open && !seenAt[b].at.IsZero() && now.Sub(seenAt[b].at) < times.StaleAfter
		}
		holds := func(b int) bool { return fresh(b) && seenAt[b].owners["wa:x/"] }
		for b := range bridges {
			switch {
			case !holds(b):
				since[b] = time.Time{}
			case since[b].IsZero():
				since[b] = now
			}
		}
		order := ranked(seenAt)
		want := cur
		switch {
		case cur < 0 || !holds(cur) && !fresh(cur):
			want = -1
			for _, b := range order {
				if holds(b) {
					want = b
					break
				}
			}
			if want < 0 {
				for _, b := range order {
					if fresh(b) && seenAt[b].owners != nil {
						want = b
						break
					}
				}
			}
			if want < 0 {
				want = cur
			}
		case holds(cur):
			for _, b := range order {
				if b == cur {
					break
				}
				if holds(b) && now.Sub(since[b]) >= times.MoveBackAfter {
					want = b
					break
				}
			}
		default:
			for _, b := range order {
				if holds(b) {
					want = b
					break
				}
			}
		}
		c.choose(now, seenAt)
		got, ok := c.active["wa:x/"]
		if !ok {
			got = -1
		}
		if got != want {
			return fmt.Errorf("after %q the account is at %d, want %d (was %d)", step, got, want, cur)
		}
		cur = got
		return nil
	}
	if err := check("the start"); err != nil {
		return err
	}
	for _, s := range seq {
		if s.bridge < 0 {
			now = now.Add(tick)
			for b := range bridges {
				beat(b)
			}
		} else {
			s.do(&bridges[s.bridge])
			beat(s.bridge)
		}
		if err := check(s.name); err != nil {
			return err
		}
	}
	return nil
}

// At the start an account waits for a higher bridge not heard yet, up to firstWait,
// rather than going to the lower one whose beat came first.
func TestTheFirstBridgeWaitsForAHigherOneUnheard(t *testing.T) {
	t.Parallel()
	times := setup.FailoverTimes{StaleAfter: 90 * time.Second, MoveBackAfter: 2 * time.Minute}
	start := time.Unix(1_700_000_000, 0)
	c := newChooser(times, start)
	bridges := []seen{{}, {open: true, at: start, owners: map[string]bool{"wa:x/": true}}}
	c.choose(start.Add(time.Second), bridges)
	if _, ok := c.active["wa:x/"]; ok {
		t.Fatal("placed on the lower bridge while the higher one was not heard yet")
	}
	bridges[0] = seen{open: true, at: start.Add(2 * time.Second), owners: map[string]bool{"wa:x/": true}}
	c.choose(start.Add(2*time.Second), bridges)
	if b := c.active["wa:x/"]; b != 0 {
		t.Errorf("placed on %d once the higher one was heard, want 0", b)
	}
	c = newChooser(times, start)
	bridges[0] = seen{}
	bridges[1].at = start.Add(firstWait)
	c.choose(start.Add(firstWait), bridges)
	if b, ok := c.active["wa:x/"]; !ok || b != 1 {
		t.Errorf("after firstWait with the higher one silent, placed on %d, %v; want 1", b, ok)
	}
}
