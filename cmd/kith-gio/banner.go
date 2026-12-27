//go:build gio

package main

import (
	"context"
	"image"
	"slices"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget/material"
)

// kithdLink is the window's link to kithd, as the desktop's Banner draws it: connecting,
// lost, waiting, answered from kith-proxy's store, or served by other bridges.
type kithdLink struct {
	bridge string // the bridge this device joined; "" for this machine's kithd
	// read: a status read has answered since the window started; until then it is
	// connecting.
	read bool
	// detached is set while the streams are down (Remote.Attached), lost why the last
	// read failed: either says kithd is not reachable.
	detached bool
	lost     string
	ended    bool      // the streams are closed for good (Remote.Start returned)
	waiting  string    // why kithd cannot serve yet (Status.waiting)
	held     time.Time // since when kith-proxy answers from its store (Status.held_since)
	via      []string  // the bridges the accounts are served from, each once
	reads    int       // status reads begun; only the newest is taken
	start    time.Time // when the window began following kithd; zero: no grace
}

// linkGrace is how long after start the window says it is connecting rather than
// offline or lost: at start kith-proxy answers from its store and the streams attach
// only once it has reached kithd, which takes a moment on any link.
const linkGrace = 5 * time.Second

// inGrace is whether now is within linkGrace of start.
func (l kithdLink) inGrace(now time.Time) bool {
	return !l.start.IsZero() && now.Sub(l.start) < linkGrace
}

// bannerKind is how a banner line is marked, as the desktop's classes.
type bannerKind int

const (
	bannerNote bannerKind = iota
	bannerLost
	bannerWaiting
)

// line is what the banner says, and how it is marked; "" draws none.
func (l kithdLink) line(now time.Time) (string, bannerKind) {
	if l.waiting != "" {
		return "kithd is waiting: " + l.waiting, bannerWaiting
	}
	kithd := "kithd"
	if l.bridge != "" {
		kithd = "kithd on bridge " + l.bridge
	}
	switch {
	case l.ended:
		return "Stopped following " + kithd + ": restart the window.", bannerLost
	case l.inGrace(now) && (l.detached || l.lost != "" || !l.read || !l.held.IsZero()):
		return "Connecting to " + kithd + "…", bannerNote
	case l.detached || l.lost != "":
		why := ""
		if l.lost != "" {
			why = " (" + l.lost + ")"
		}
		return kithd + " is not reachable" + why + ". Trying again.", bannerLost
	case !l.read:
		return "Connecting to " + kithd + "…", bannerNote
	case !l.held.IsZero():
		return "Offline: showing what this device held at " + heldAt(l.held, now) + ".", bannerWaiting
	case len(l.via) > 1 || len(l.via) == 1 && l.via[0] != l.bridge:
		return "Accounts served via bridge " + strings.Join(l.via, ", ") + ".", bannerNote
	default:
		return "", bannerNote
	}
}

// heldAt is when the store's answers are from: the time today, with the date before.
func heldAt(at, now time.Time) string {
	if y, m, d := at.Date(); y == now.Year() && m == now.Month() && d == now.Day() {
		return at.Format("15:04")
	}
	if at.Year() == now.Year() {
		return at.Format("Jan 2, 15:04")
	}
	return at.Format("Jan 2 2006, 15:04")
}

// readLink reads what the banner says from kithd's status: whether it waits, answers
// from the store, and which bridges serve the accounts. A failed read is why kithd is
// not reachable. Reads overlap (a loss and the return come close), so one that a later
// read overtook is dropped: an old failure must not say kithd is lost once it is back.
func (u *ui) readLink(ctx context.Context) {
	u.mu.Lock()
	u.kithd.reads++
	read := u.kithd.reads
	u.mu.Unlock()
	waiting, err := u.backend.Waiting(ctx)
	var held time.Time
	var via []string
	if err == nil {
		held, err = u.backend.HeldSince(ctx)
	}
	if err == nil {
		states, serr := u.backend.AccountStates(ctx)
		err = serr
		for _, s := range states {
			if s.Bridge != "" && !slices.Contains(via, s.Bridge) {
				via = append(via, s.Bridge)
			}
		}
	}
	u.mu.Lock()
	switch {
	case read != u.kithd.reads: // overtaken: the newer read says
	case err != nil:
		u.kithd.lost = err.Error()
	default:
		u.kithd.read, u.kithd.lost = true, ""
		u.kithd.waiting, u.kithd.held, u.kithd.via = waiting, held, via
	}
	u.mu.Unlock()
	u.w.Invalidate()
}

// streamsEnded says the streams are closed for good: nothing reattaches them.
func (u *ui) streamsEnded() {
	u.mu.Lock()
	u.kithd.ended = true
	u.mu.Unlock()
	u.w.Invalidate()
}

// layoutBanner is the link's line across the window, nothing when there is none to say.
func (u *ui) layoutBanner(gtx C) D {
	now := time.Now()
	if u.kithd.inGrace(now) {
		gtx.Execute(op.InvalidateCmd{At: u.kithd.start.Add(linkGrace)}) // to say what holds once it ends
	}
	line, kind := u.kithd.line(now)
	if line == "" {
		return D{}
	}
	edge, fg := u.pal.accent, u.pal.text
	switch kind {
	case bannerLost:
		edge, fg = u.pal.lost, u.pal.lost
	case bannerWaiting:
		edge = u.pal.waiting
	case bannerNote:
	}
	m := op.Record(gtx.Ops)
	l := material.Body2(u.th, line)
	l.Color = fg
	dims := layout.Inset{Left: unit.Dp(15), Right: unit.Dp(12), Top: unit.Dp(6), Bottom: unit.Dp(6)}.Layout(gtx, l.Layout)
	call := m.Stop()
	dims.Size.X = gtx.Constraints.Max.X
	paint.FillShape(gtx.Ops, u.pal.raised, clip.Rect{Max: dims.Size}.Op())
	paint.FillShape(gtx.Ops, edge, clip.Rect{Max: image.Pt(gtx.Dp(3), dims.Size.Y)}.Op())
	call.Add(gtx.Ops)
	return dims
}
