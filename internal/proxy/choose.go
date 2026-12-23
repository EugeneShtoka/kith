package proxy

import (
	"cmp"
	"slices"
	"time"

	"github.com/EugeneShtoka/kith/internal/setup"
)

// firstWait is how long, from the proxy's start, an account's first bridge waits for a
// bridge ranked above it that has not been heard yet: started together, the lower one's
// beat arriving first would otherwise take the account for move_back_after.
const firstWait = 10 * time.Second

// seen is what the proxy last heard of one bridge's beat.
type seen struct {
	// open is its Beat stream open now; at is when its last beat arrived (zero: never).
	open bool
	at   time.Time
	// failed is its stream refused or ended since the proxy started.
	failed   bool
	priority int32
	// owners is each account the bridge serves, by its rooms' owner
	// (domain.AccountRooms), and whether its last beat said it holds it.
	owners map[string]bool
}

// fresh is the beat still current at now: its stream open and a beat within stale.
func (s seen) fresh(now time.Time, stale time.Duration) bool {
	return s.open && !s.at.IsZero() && now.Sub(s.at) < stale
}

// ranked is the bridges' indices in the order an account is taken from them: higher
// priority first, then the device's [[bridge]] order (design-failover.md, call 3).
func ranked(seen []seen) []int {
	order := make([]int, len(seen))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(seen[b].priority, seen[a].priority) })
	return order
}

// heldKey is an account at one bridge.
type heldKey struct {
	owner  string
	bridge int
}

// move is an account taken from one bridge to another (from -1: its first), and when
// its last bridge was last heard holding it: what the new one resumes after.
type move struct {
	owner    string
	from, to int
	heard    time.Time
}

// chooser keeps each account on one bridge (design-failover.md, call 2): the highest
// that holds it, but leaving a bridge only once it no longer does (its connection
// dropped, its beat stale, or the account stuck there) or a higher one has held it for
// MoveBackAfter.
type chooser struct {
	times  setup.FailoverTimes
	start  time.Time
	active map[string]int
	// since is when each bridge's beats began to say, without a break, that it holds
	// the account; heard is the arrival of the last beat that said so.
	since map[heldKey]time.Time
	heard map[heldKey]time.Time
}

func newChooser(times setup.FailoverTimes, start time.Time) *chooser {
	return &chooser{times: times, start: start, active: map[string]int{}, since: map[heldKey]time.Time{}, heard: map[heldKey]time.Time{}}
}

// choose moves the accounts as the bridges stand at now, returning the moves.
func (c *chooser) choose(now time.Time, bridges []seen) []move {
	owners := c.record(now, bridges)
	order := ranked(bridges)
	var moves []move
	for _, owner := range owners {
		cur, chosen := c.active[owner]
		to := c.target(now, bridges, order, owner, cur, chosen)
		if to < 0 || chosen && to == cur {
			continue
		}
		from := -1
		if chosen {
			from = cur
		}
		c.active[owner] = to
		moves = append(moves, move{owner: owner, from: from, to: to, heard: c.heard[heldKey{owner, from}]})
	}
	return moves
}

// holds is bridge b fresh at now and holding owner, as its last beat said.
func (c *chooser) holds(now time.Time, bridges []seen, b int, owner string) bool {
	return bridges[b].fresh(now, c.times.StaleAfter) && bridges[b].owners[owner]
}

// record keeps since and heard as the beats stand at now, and returns every account a
// bridge names, in order.
func (c *chooser) record(now time.Time, bridges []seen) []string {
	var owners []string
	for b, s := range bridges {
		for owner, held := range s.owners {
			k := heldKey{owner, b}
			if held && !s.at.IsZero() {
				c.heard[k] = s.at
			}
			switch {
			case !c.holds(now, bridges, b, owner):
				delete(c.since, k)
			case c.since[k].IsZero():
				c.since[k] = now
			}
			if !slices.Contains(owners, owner) {
				owners = append(owners, owner)
			}
		}
	}
	slices.Sort(owners)
	return owners
}

// target is the bridge owner is to be served from, cur while chosen; -1 for none yet.
func (c *chooser) target(now time.Time, bridges []seen, order []int, owner string, cur int, chosen bool) int {
	first := func(ok func(b int) bool) int {
		for _, b := range order {
			if ok(b) {
				return b
			}
		}
		return -1
	}
	holder := first(func(b int) bool { return c.holds(now, bridges, b, owner) })
	listed := func(b int) bool {
		_, ok := bridges[b].owners[owner]
		return ok && bridges[b].fresh(now, c.times.StaleAfter)
	}
	switch {
	case !chosen:
		to := holder
		if to < 0 {
			to = first(listed)
		}
		if to >= 0 && c.waiting(now, bridges, order, to) {
			return -1
		}
		return to
	case c.holds(now, bridges, cur, owner):
		for _, b := range order {
			if b == cur {
				break
			}
			if c.holds(now, bridges, b, owner) && now.Sub(c.since[heldKey{owner, b}]) >= c.times.MoveBackAfter {
				return b
			}
		}
		return cur
	case holder >= 0:
		return holder
	case !bridges[cur].fresh(now, c.times.StaleAfter):
		return first(listed)
	}
	return cur
}

// waiting is a bridge ranked above to not heard yet, within firstWait of the start.
func (c *chooser) waiting(now time.Time, bridges []seen, order []int, to int) bool {
	if now.Sub(c.start) >= firstWait {
		return false
	}
	for _, b := range order {
		if b == to {
			return false
		}
		if bridges[b].at.IsZero() && !bridges[b].failed {
			return true
		}
	}
	return false
}
