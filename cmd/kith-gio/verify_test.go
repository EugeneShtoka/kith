//go:build gio

package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/EugeneShtoka/kith/internal/domain"
)

func step(kind domain.VerificationKind, txn string) domain.Verification {
	s := domain.Verification{Kind: kind, TxnID: txn}
	switch kind {
	case domain.VerificationRequested:
		s.From, s.Device = "@me:example.org", "PHONE"
	case domain.VerificationSAS:
		s.Emojis = []domain.SASEmoji{{Glyph: "🐶", Name: "Dog"}, {Glyph: "🎸", Name: "Guitar"}}
	case domain.VerificationCanceled:
		s.Reason = "the other device said they do not match"
	case domain.VerificationRestored:
		s.Reason = "restored 4 room keys from backup"
	default:
	}
	return s
}

func steps(v *verifying, ss ...domain.Verification) {
	for i := range ss {
		v.stepped(ss[i])
	}
}

// Asked from another session: accepted, its emoji compared and confirmed, and it ends
// verified; keys restored after are said too.
func TestVerificationAskedFromElsewhere(t *testing.T) {
	t.Parallel()
	var v verifying
	steps(&v, step(domain.VerificationRequested, "t1"))
	if f := v.flow; f == nil || f.txn != "t1" || f.stage != stageRequested || f.from != "@me:example.org" || f.device != "PHONE" {
		t.Fatalf("the request shows %+v", v.flow)
	}
	if !v.answerable() {
		t.Fatal("the request cannot be accepted")
	}
	v.answering()
	if v.answerable() {
		t.Fatal("accepting twice")
	}
	v.heard("t1", stageRequested, "")
	steps(&v, step(domain.VerificationAccepted, "t1"), step(domain.VerificationSAS, "t1"))
	if v.flow.stage != stageSAS || len(v.flow.emojis) != 2 || !v.answerable() {
		t.Fatalf("the emoji show %+v", v.flow)
	}
	v.answering()
	v.heard("t1", stageSAS, "")
	steps(&v, step(domain.VerificationConfirmed, "t1"), step(domain.VerificationDone, "t1"))
	if v.flow != nil || !slices.Equal(v.said, []string{"This session is verified."}) {
		t.Fatalf("done: %+v, said %q", v.flow, v.said)
	}
	steps(&v, step(domain.VerificationRestored, ""))
	if len(v.said) != 2 || v.said[1] != "restored 4 room keys from backup" {
		t.Errorf("restored keys: said %q", v.said)
	}
}

// Answered in another window, it waits here and says so; answered here a moment after
// the other, the other's answer stands.
func TestVerificationAnsweredElsewhere(t *testing.T) {
	t.Parallel()
	var v verifying
	steps(&v, step(domain.VerificationRequested, "t1"), step(domain.VerificationAccepted, "t1"))
	if v.answerable() || !v.flow.answered || v.flow.mine {
		t.Fatalf("accepted elsewhere: %+v", v.flow)
	}
	if why, _ := waitingFor(v.flow); why != "Answered in another kith window: waiting for the emoji." {
		t.Errorf("says %q", why)
	}

	v = verifying{}
	steps(&v, step(domain.VerificationRequested, "t1"))
	v.answering()
	steps(&v, step(domain.VerificationAccepted, "t1"))
	v.heard("t1", stageRequested, "daemon: that verification step was answered already")
	if f := v.flow; !f.answered || f.mine || f.sending || f.failed != "" || v.answerable() {
		t.Errorf("refused after another window answered: %+v", f)
	}
}

// The acceptance arriving after the emoji leaves the emoji to answer, and this window's
// acceptance coming back then changes nothing.
func TestVerificationAcceptanceAfterTheEmoji(t *testing.T) {
	t.Parallel()
	var v verifying
	steps(&v, step(domain.VerificationRequested, "t1"), step(domain.VerificationSAS, "t1"), step(domain.VerificationAccepted, "t1"))
	if !v.answerable() {
		t.Error("the emoji cannot be confirmed")
	}
	v = verifying{}
	steps(&v, step(domain.VerificationRequested, "t1"))
	v.answering()
	steps(&v, step(domain.VerificationSAS, "t1"))
	before := *v.flow
	v.heard("t1", stageRequested, "")
	if fmt.Sprint(*v.flow) != fmt.Sprint(before) {
		t.Errorf("a late acceptance changed the emoji step: %+v", v.flow)
	}
}

// Canceled by the other session mid-compare it ends, and the confirm coming back after
// changes nothing; a failed answer is named and offered again; losing kithd ends it.
func TestVerificationEnds(t *testing.T) {
	t.Parallel()
	var v verifying
	steps(&v, step(domain.VerificationRequested, "t1"), step(domain.VerificationSAS, "t1"))
	v.answering()
	steps(&v, step(domain.VerificationCanceled, "t1"))
	v.heard("t1", stageSAS, "")
	if v.flow != nil || !slices.Equal(v.said, []string{"Verification canceled: the other device said they do not match"}) {
		t.Errorf("canceled: %+v, said %q", v.flow, v.said)
	}

	v = verifying{}
	steps(&v, step(domain.VerificationRequested, "t1"))
	v.answering()
	v.heard("t1", stageRequested, "kithd is not reachable")
	if why, failed := waitingFor(v.flow); !failed || why != "That did not reach kithd: kithd is not reachable" || !v.answerable() {
		t.Errorf("failed: says %q, answerable %v", why, v.answerable())
	}

	v.lost()
	if v.flow != nil || !strings.Contains(v.said[0], "lost mid-verification") {
		t.Errorf("lost: %+v, said %q", v.flow, v.said)
	}
	v = verifying{}
	v.lost()
	if v.shown() {
		t.Error("losing kithd with no verification shows the dialog")
	}
}

// verifyEvent is what happens to the window: kithd's steps, and the window's own moves.
type verifyEvent struct {
	kind   string // "step", "answer", "back", "cancel", "lost"
	step   domain.VerificationKind
	txn    string
	failed bool // back: the answer was refused
}

func (e verifyEvent) String() string {
	if e.kind == "step" {
		return fmt.Sprintf("%s:%s", e.step, e.txn)
	}
	if e.kind == "back" && e.failed {
		return "back-refused"
	}
	return e.kind
}

// Whatever arrives in whatever order, up to five events from two verifications: a
// verification shows only until it ends (or is requested again), a step or an answer
// for one not shown changes nothing, and an answer kithd said was given is never
// offered. Every sequence is tried, from nothing shown.
func TestVerificationInAnyOrder(t *testing.T) {
	t.Parallel()
	var alphabet []verifyEvent
	for _, k := range []domain.VerificationKind{
		domain.VerificationRequested, domain.VerificationSAS, domain.VerificationAccepted,
		domain.VerificationConfirmed, domain.VerificationDone, domain.VerificationCanceled,
	} {
		for _, txn := range []string{"t1", "t2"} {
			alphabet = append(alphabet, verifyEvent{kind: "step", step: k, txn: txn})
		}
	}
	alphabet = append(alphabet, verifyEvent{kind: "answer"}, verifyEvent{kind: "back"},
		verifyEvent{kind: "back", failed: true}, verifyEvent{kind: "cancel"}, verifyEvent{kind: "lost"})

	type answer struct {
		txn   string
		stage verifyStage
	}
	walk := func(events []verifyEvent) {
		var v verifying
		var out []answer           // answers sent, not back yet, oldest first
		ended := map[string]bool{} // ended here, until requested again
		given := false             // kithd said the step shown was answered
		for i, e := range events {
			fail := func(format string, args ...any) {
				t.Helper()
				t.Fatalf("after %v: "+format, append([]any{events[:i+1]}, args...)...)
			}
			shown := v.flow
			var was verifyFlow
			if shown != nil {
				was = *shown
			}
			mine := shown != nil && shown.txn == e.txn
			switch e.kind {
			case "step":
				v.stepped(step(e.step, e.txn))
				switch {
				case e.step == domain.VerificationRequested:
					delete(ended, e.txn)
					given = false
				case !mine:
					if v.flow != shown || shown != nil && fmt.Sprint(*v.flow) != fmt.Sprint(was) {
						fail("another verification's step changed the one shown")
					}
				case e.step == domain.VerificationDone || e.step == domain.VerificationCanceled:
					ended[e.txn] = true
				case e.step == domain.VerificationSAS:
					given = false
				case answerTo[was.stage] == e.step:
					given = true
				}
			case "answer":
				if v.answerable() {
					out = append(out, answer{v.flow.txn, v.flow.stage})
					v.answering()
				}
			case "back":
				if len(out) == 0 {
					break
				}
				a := out[0]
				out = out[1:]
				err := ""
				if e.failed {
					err = "refused"
				}
				v.heard(a.txn, a.stage, err)
				if shown == nil || shown.txn != a.txn || shown.stage != a.stage {
					if v.flow != shown || shown != nil && fmt.Sprint(*v.flow) != fmt.Sprint(was) {
						fail("an answer to what is no longer shown changed it")
					}
				} else if !e.failed {
					given = true
				}
			case "cancel", "lost":
				if shown != nil {
					ended[shown.txn] = true
				}
				if e.kind == "cancel" {
					v.canceled()
				} else {
					v.lost()
				}
			}
			if v.flow != nil {
				if ended[v.flow.txn] {
					fail("%s shows after it ended", v.flow.txn)
				}
				if given && v.answerable() {
					fail("an answer kithd said was given is offered")
				}
			}
		}
	}
	var seq func(prefix []verifyEvent, depth int)
	n := 0
	seq = func(prefix []verifyEvent, depth int) {
		walk(prefix)
		n++
		if depth == 0 {
			return
		}
		for _, e := range alphabet {
			seq(append(prefix, e), depth-1)
		}
	}
	seq(make([]verifyEvent, 0, 5), 5)
	if n < 1_000_000 {
		t.Fatalf("tried %d sequences", n)
	}
}
