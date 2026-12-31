package keystore

import (
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

// limited is a keyring that holds partLen bytes in an entry, as Windows' does. before,
// when set, is asked before each call and says how it goes.
type limited struct {
	held   map[string]string
	calls  int
	before func(call int) fault
}

type fault int

const (
	works fault = iota
	fails       // the call does nothing and fails
	lost        // the call lands, and its answer is a failure
)

var errKeyring = errors.New("the keyring failed")

func (l *limited) entries() entries {
	return entries{set: l.set, get: l.get, delete: l.delete, list: l.list}
}

func (l *limited) do(op func() error) error {
	l.calls++
	how := works
	if l.before != nil {
		how = l.before(l.calls)
	}
	if how == fails {
		return errKeyring
	}
	if err := op(); err != nil {
		return err
	}
	if how == lost {
		return errKeyring
	}
	return nil
}

func (l *limited) set(_, acct, value string) error {
	return l.do(func() error {
		if len(value) > partLen {
			return keyring.ErrSetDataTooBig
		}
		l.held[acct] = value
		return nil
	})
}

func (l *limited) get(_, acct string) (value string, err error) {
	err = l.do(func() error {
		var ok bool
		if value, ok = l.held[acct]; !ok {
			return keyring.ErrNotFound
		}
		return nil
	})
	return value, err
}

func (l *limited) delete(_, acct string) error {
	return l.do(func() error {
		if _, ok := l.held[acct]; !ok {
			return keyring.ErrNotFound
		}
		delete(l.held, acct)
		return nil
	})
}

func (l *limited) list(string) (accts []string, err error) {
	err = l.do(func() error {
		for acct := range l.held {
			accts = append(accts, acct)
		}
		return nil
	})
	return accts, err
}

// value is what acct reads as with the keyring working: "" when there is none.
func (l *limited) value(t *testing.T, acct string) string {
	t.Helper()
	got, err := read((&limited{held: l.held}).entries(), "kith", acct)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("%s does not read: %v", acct, err)
	}
	return got
}

// states are the values an entry goes between, "" being none: either side of the limit,
// of the same number of parts and of another, and characters longer than a byte.
var states = map[string]string{
	"none":        "",
	"small":       "a small login",
	"at the edge": strings.Repeat("e", partLen),
	"over it":     strings.Repeat("o", partLen+1),
	"large":       strings.Repeat("l", 3*partLen),
	"as large":    strings.Repeat("L", 3*partLen),
	"not ASCII":   "x" + strings.Repeat("שלום\x00", 2*partLen),
}

// holding is a keyring whose entry "a" holds value, beside another login in parts.
func holding(t *testing.T, value string) *limited {
	t.Helper()
	l := &limited{held: map[string]string{}}
	for acct, v := range map[string]string{"a": value, "a2": states["large"]} {
		if v == "" {
			continue
		}
		if err := keep(l.entries(), "kith", acct, v); err != nil {
			t.Fatal(err)
		}
	}
	l.calls = 0
	return l
}

// everyFault runs try against each way one of its calls can go wrong: the process gone
// before it or after it (every later call fails too), or that call alone failing, having
// landed or not. It ends once try makes no call to fail.
func everyFault(t *testing.T, old string, try func(t *testing.T, l *limited)) {
	t.Helper()
	for name, how := range map[string]struct{ at, after fault }{
		"stopped before": {fails, fails},
		"stopped after":  {lost, fails},
		"failed":         {fails, works},
		"answer lost":    {lost, works},
	} {
		for at := 1; ; at++ {
			l := holding(t, old)
			l.before = func(call int) fault {
				switch {
				case call < at:
					return works
				case call == at:
					return how.at
				}
				return how.after
			}
			t.Run(fmt.Sprintf("%s call %d", name, at), func(t *testing.T) { try(t, l) })
			if l.calls < at {
				break
			}
		}
	}
}

// Whatever call a save is stopped at, the entry reads as the old value or the new one,
// whole; one that said it saved, saved; and the next save leaves no part of any other.
func TestAStoppedSaveLeavesTheOldValueOrTheNew(t *testing.T) {
	t.Parallel()
	for from, old := range states {
		for to, next := range states {
			if next == "" {
				continue
			}
			t.Run(from+" to "+to, func(t *testing.T) {
				t.Parallel()
				everyFault(t, old, func(t *testing.T, l *limited) {
					err := keep(l.entries(), "kith", "a", next)
					got := l.value(t, "a")
					if got != next && (err == nil || got != old) {
						t.Fatalf("save = %v, and the entry reads as %d bytes, neither value whole", err, len(got))
					}
					l.before = nil
					for _, again := range []string{states["as large"], states["small"]} {
						left := &limited{held: maps.Clone(l.held)}
						if err := keep(left.entries(), "kith", "a", again); err != nil {
							t.Fatal(err)
						}
						if got := left.value(t, "a"); got != again {
							t.Fatalf("the next save reads as %d bytes, want %d", len(got), len(again))
						}
						if want := holding(t, again); len(left.held) != len(want.held) {
							t.Fatalf("the next save left %d entries, want %d", len(left.held), len(want.held))
						}
					}
					if l.value(t, "a2") != states["large"] {
						t.Fatal("another login's parts changed")
					}
				})
			})
		}
	}
}

// Whatever call a removal is stopped at, the value is whole or gone; one that said it
// removed left nothing, and removing again leaves nothing.
func TestAStoppedRemovalLeavesTheValueOrNothing(t *testing.T) {
	t.Parallel()
	bare := len(holding(t, "").held)
	for from, old := range states {
		t.Run(from, func(t *testing.T) {
			t.Parallel()
			everyFault(t, old, func(t *testing.T, l *limited) {
				err := remove(l.entries(), "kith", "a")
				if got := l.value(t, "a"); got != "" && (err == nil || got != old) {
					t.Fatalf("removal = %v, and the entry reads as %d bytes", err, len(got))
				}
				if err == nil && len(l.held) != bare {
					t.Fatalf("a removal that succeeded left %d entries, want %d", len(l.held), bare)
				}
				l.before = nil
				if err := remove(l.entries(), "kith", "a"); err != nil && !errors.Is(err, keyring.ErrNotFound) {
					t.Fatal(err)
				}
				if len(l.held) != bare || l.value(t, "a2") != states["large"] {
					t.Fatalf("removing again left %d entries, want the other login's %d", len(l.held), bare)
				}
			})
		})
	}
}

// A read sees one value whole, with saves or a removal landing between any two of its
// calls, and at every point of a save.
func TestAReadDuringASaveSeesOneValueWhole(t *testing.T) {
	t.Parallel()
	for from, old := range states {
		for to, next := range states {
			// The writes land before the read's call number at, then before its next ones.
			for at := 1; ; at++ {
				l := holding(t, old)
				writer := &limited{held: l.held}
				writes := []string{next, old, next}
				l.before = func(call int) fault {
					if call < at || len(writes) == 0 {
						return works
					}
					write := writes[0]
					writes = writes[1:]
					var err error
					if write == "" {
						err = remove(writer.entries(), "kith", "a")
					} else {
						err = keep(writer.entries(), "kith", "a", write)
					}
					if err != nil && !errors.Is(err, keyring.ErrNotFound) {
						t.Error(err)
					}
					return works
				}
				got, err := read(l.entries(), "kith", "a")
				if errors.Is(err, keyring.ErrNotFound) && (old == "" || next == "") {
					err = nil
				}
				if err != nil || got != old && got != next {
					t.Fatalf("%s to %s, written from call %d: read %d bytes, %v", from, to, at, len(got), err)
				}
				if l.calls < at {
					break
				}
			}
			if next == "" {
				continue
			}
			l := holding(t, old)
			l.before = func(int) fault {
				if got := l.value(t, "a"); got != old && got != next {
					t.Errorf("%s to %s: read %d bytes during the save", from, to, len(got))
				}
				return works
			}
			if err := keep(l.entries(), "kith", "a", next); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A save holds its entry's lock while it writes parts, which another save would sweep.
func TestSavesOfOneEntryTakeTurns(t *testing.T) {
	t.Parallel()
	l := holding(t, "")
	l.before = func(call int) fault {
		if call == 2 { // the first save has written no part yet
			if mu, ok := writing.Load("kith\x00a"); !ok || mu.(interface{ TryLock() bool }).TryLock() {
				t.Error("a second save could start while one is writing its parts")
			}
		}
		return works
	}
	if err := keep(l.entries(), "kith", "a", states["large"]); err != nil {
		t.Fatal(err)
	}
}

// A small value is one entry holding just it; a login with a part gone is said to be
// damaged, never taken for no login.
func TestWhatASplitValueIsKeptAs(t *testing.T) {
	t.Parallel()
	l := &limited{held: map[string]string{}}
	if err := keep(l.entries(), "kith", "a", states["at the edge"]); err != nil {
		t.Fatal(err)
	}
	if len(l.held) != 1 || l.held["a"] != states["at the edge"] {
		t.Fatalf("a value that fits is kept as %d entries", len(l.held))
	}
	if err := keep(l.entries(), "kith", "a", states["large"]); err != nil {
		t.Fatal(err)
	}
	for acct := range l.held {
		if acct == "a" {
			continue
		}
		damaged := &limited{held: maps.Clone(l.held)}
		delete(damaged.held, acct)
		if _, err := read(damaged.entries(), "kith", "a"); !errors.Is(err, errParts) || errors.Is(err, keyring.ErrNotFound) {
			t.Errorf("without %s: %v, want errParts", acct, err)
		}
	}
}
