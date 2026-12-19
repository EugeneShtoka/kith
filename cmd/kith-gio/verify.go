//go:build gio

package main

import (
	"context"
	"fmt"
	"strings"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// Verifying this session when another of your sessions asks, as the desktop's verify.ts
// and Verification.tsx: a request to accept, then the emoji to compare on both,
// confirmed or rejected here. Every client of kithd is shown each request; kithd takes
// one answer to each step and tells every client it was given (ACCEPTED, CONFIRMED).

// verifyStage is the step of a verification shown.
type verifyStage int

const (
	stageRequested verifyStage = iota
	stageSAS
)

// answerTo is the step kithd says was answered, for each stage.
var answerTo = map[verifyStage]domain.VerificationKind{
	stageRequested: domain.VerificationAccepted,
	stageSAS:       domain.VerificationConfirmed,
}

// verifyFlow is the verification shown.
type verifyFlow struct {
	txn          string
	stage        verifyStage
	from, device string // who asks, from which session
	emojis       []domain.SASEmoji
	decimals     []int // what to compare where there are no emoji
	// sending: this window's answer to the step shown is on its way. answered: the step
	// was answered, by this window (mine) or another. failed: why this window's last
	// answer did not reach kithd.
	sending, answered, mine bool
	failed                  string
}

// verifying is the window's verification: the one shown, and what the last ones came
// to, until another begins or it is put away.
type verifying struct {
	flow *verifyFlow
	said []string

	shade, card, answer, cancel, close widget.Clickable
}

// stepped takes a step kithd streamed; one of a verification not shown changes nothing.
func (v *verifying) stepped(s domain.Verification) {
	f := v.flow
	if f != nil && f.txn != s.TxnID {
		f = nil
	}
	switch s.Kind {
	case domain.VerificationRequested:
		v.flow, v.said = &verifyFlow{txn: s.TxnID, from: s.From, device: s.Device}, nil
	case domain.VerificationSAS:
		if f != nil {
			*f = verifyFlow{txn: f.txn, stage: stageSAS, from: f.from, device: f.device, emojis: s.Emojis, decimals: s.Decimals}
		}
	case domain.VerificationAccepted, domain.VerificationConfirmed:
		// An answer to an earlier step (the acceptance arriving after the emoji) leaves
		// the step shown.
		if f != nil && answerTo[f.stage] == s.Kind {
			f.answered = true
		}
	case domain.VerificationDone:
		if f != nil {
			v.flow, v.said = nil, []string{"This session is verified."}
		}
	case domain.VerificationCanceled:
		if f != nil {
			v.flow, v.said = nil, []string{"Verification canceled: " + s.Reason}
		}
	case domain.VerificationRestored:
		v.said = append(v.said, s.Reason)
	}
}

// answerable is whether the step shown may be answered from here now.
func (v *verifying) answerable() bool {
	return v.flow != nil && !v.flow.sending && !v.flow.answered
}

// answering marks this window's answer to the step shown as on its way.
func (v *verifying) answering() {
	if v.flow != nil {
		v.flow.sending, v.flow.mine, v.flow.failed = true, true, ""
	}
}

// heard takes this window's answer to stage of txn coming back: given (err "") or not.
// One that comes back after its verification ended or moved on changes nothing; one
// refused because another window answered first leaves that answer standing.
func (v *verifying) heard(txn string, stage verifyStage, err string) {
	f := v.flow
	if f == nil || f.txn != txn || f.stage != stage {
		return
	}
	f.sending = false
	if err == "" {
		f.answered, f.mine = true, true
		return
	}
	f.mine = false
	if !f.answered {
		f.failed = err
	}
}

// canceled is this window calling the one shown off, said at once as the TUI does.
func (v *verifying) canceled() {
	if v.flow != nil {
		v.flow, v.said = nil, []string{"Verification canceled."}
	}
}

// lost is the window losing kithd: a step sent meanwhile is not sent again, and a kithd
// that restarted forgot the verification, so the one shown ends.
func (v *verifying) lost() {
	if v.flow != nil {
		v.flow, v.said = nil, []string{"The link to kithd was lost mid-verification: start it again if it did not finish."}
	}
}

// shown is whether the dialog is up.
func (v *verifying) shown() bool { return v.flow != nil || len(v.said) > 0 }

// answerVerify sends the answer to the step shown: accept the request, or confirm the
// emoji match.
func (u *ui) answerVerify(ctx context.Context) {
	if !u.verify.answerable() {
		return
	}
	txn, stage := u.verify.flow.txn, u.verify.flow.stage
	u.verify.answering()
	go func() {
		var err error
		if stage == stageRequested {
			err = u.backend.AcceptVerification(ctx, txn)
		} else {
			err = u.backend.ConfirmSAS(ctx, txn)
		}
		said := ""
		if err != nil {
			said = err.Error()
		}
		u.mu.Lock()
		u.verify.heard(txn, stage, said)
		u.mu.Unlock()
		u.w.Invalidate()
	}()
}

// cancelVerify declines the request, or says the emoji do not match.
func (u *ui) cancelVerify(ctx context.Context) {
	if u.verify.flow == nil {
		return
	}
	txn := u.verify.flow.txn
	u.verify.canceled()
	go func() { _ = u.backend.CancelVerification(ctx, txn) }() // said ended here already
}

// layoutVerify is a verification under way, or what it came to, over whatever the window
// shows, since a request may arrive at any time. Only Close puts it away.
func (u *ui) layoutVerify(ctx context.Context, gtx C) {
	v := &u.verify
	if v.answer.Clicked(gtx) {
		u.answerVerify(ctx)
	}
	if v.cancel.Clicked(gtx) {
		u.cancelVerify(ctx)
	}
	if v.close.Clicked(gtx) && v.flow == nil {
		v.said = nil
	}
	if !v.shown() {
		return
	}
	u.layoutCard(gtx, &v.shade, &v.card, func(gtx C) D {
		rows := []layout.FlexChild{layout.Rigid(material.H6(u.th, "Verify this session").Layout), gap(8)}
		if f := v.flow; f != nil {
			rows = append(rows, u.verifyStep(f)...)
		} else {
			for _, line := range v.said {
				rows = append(rows, layout.Rigid(material.Body1(u.th, line).Layout))
			}
			rows = append(rows, gap(8), layout.Rigid(func(gtx C) D { return u.button(gtx, &v.close, "Close", true, false) }))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
	})
}

// verifyStep is the step shown: who asks, or the emoji to compare; why it cannot be
// answered now; and its buttons.
func (u *ui) verifyStep(f *verifyFlow) []layout.FlexChild {
	v := &u.verify
	open := v.answerable()
	var rows []layout.FlexChild
	answer, cancel := "Accept", "Decline"
	if f.stage == stageRequested {
		who := f.from
		if f.device != "" {
			who += " (session " + f.device + ")"
		}
		rows = append(rows, layout.Rigid(material.Body1(u.th, who+" wants to verify this session.").Layout))
	} else {
		answer, cancel = "They match", "They don't match"
		rows = append(rows, layout.Rigid(material.Body1(u.th, "Compare these with what the other session shows. Do they match, in the same order?").Layout))
		if len(f.emojis) > 0 {
			rows = append(rows, gap(8), layout.Rigid(func(gtx C) D { return u.layoutSAS(gtx, f.emojis) }))
		}
		if len(f.decimals) > 0 {
			rows = append(rows, gap(4), layout.Rigid(func(gtx C) D {
				l := material.Body1(u.th, decimals(f.decimals))
				if len(f.emojis) > 0 {
					l.Color = u.pal.muted
				}
				return l.Layout(gtx)
			}))
		}
	}
	if why, failed := waitingFor(f); why != "" {
		rows = append(rows, gap(4), layout.Rigid(func(gtx C) D {
			l := material.Body2(u.th, why)
			l.Color = u.pal.muted
			if failed {
				l.Color = u.pal.lost
			}
			return l.Layout(gtx)
		}))
	}
	return append(rows, gap(10), layout.Rigid(func(gtx C) D {
		return layout.Flex{}.Layout(gtx,
			layout.Rigid(func(gtx C) D { return u.button(gtx, &v.answer, answer, open, true) }),
			layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
			layout.Rigid(func(gtx C) D { return u.button(gtx, &v.cancel, cancel, true, false) }),
		)
	}))
}

// layoutSAS is the emoji to compare, each over its name, in order.
func (u *ui) layoutSAS(gtx C, emojis []domain.SASEmoji) D {
	cells := make([]layout.FlexChild, 0, len(emojis))
	for _, e := range emojis {
		cells = append(cells, layout.Flexed(1, func(gtx C) D {
			return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(material.H4(u.th, e.Glyph).Layout),
				layout.Rigid(func(gtx C) D {
					l := material.Caption(u.th, e.Name)
					l.Font.Weight = font.Medium
					return l.Layout(gtx)
				}),
			)
		}))
	}
	return layout.Flex{}.Layout(gtx, cells...)
}

// decimals is the numbers to compare, spaced.
func decimals(ns []int) string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = fmt.Sprint(n)
	}
	return strings.Join(s, " ")
}

// waitingFor says why the step cannot be answered from here now, or why an answer
// failed (failed true); "" when it can be.
func waitingFor(f *verifyFlow) (why string, failed bool) {
	next := "the emoji"
	if f.stage == stageSAS {
		next = "the other session"
	}
	switch {
	case f.sending:
		return "Sending…", false
	case f.answered && f.mine:
		return "Answered: waiting for " + next + ".", false
	case f.answered:
		return "Answered in another kith window: waiting for " + next + ".", false
	case f.failed != "":
		return "That did not reach kithd: " + f.failed, true
	default:
		return "", false
	}
}

// gap is a vertical space of dp.
func gap(dp unit.Dp) layout.FlexChild { return layout.Rigid(layout.Spacer{Height: dp}.Layout) }
