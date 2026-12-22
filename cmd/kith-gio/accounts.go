//go:build gio

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"slices"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"rsc.io/qr"

	"github.com/EugeneShtoka/kith/internal/api"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// The settings page's Accounts, as the desktop's (Accounts.tsx, login.ts): logging a
// network account in, or setting one up, as the TUI's :login does, and signing one out,
// as leaving an account's own space from the TUI's rail does. kithd lists the networks
// (LoginNetworks) and each leads its own login a step at a time: fields to ask, a code or
// a QR code to show while the phone is used, a new account to write into the bridge's
// config, or the end. Nothing here knows a network. An answer goes straight to kithd and
// is not kept: what the page shows of one is its label, and a secret's as dots.
//
// The login under way is the window's, not the page's: closing the page leaves it
// running. Every step kithd answers is for the login shown, or dropped: a login canceled,
// timed out or ended meanwhile stays ended.

// loginTimeout is how long a login waits, most of it for an answer, before it gives up
// (the TUI's).
const loginTimeout = 15 * time.Minute

// hiddenAnswer is what a secret answer shows as.
const hiddenAnswer = "••••••"

// qrQuiet is the light margin drawn around a QR code, in modules (the standard's four).
const qrQuiet = 4

// accountsView is the Accounts section: the networks kithd can log in to (read false
// until it answers), what it says, the login under way, and its rows' widgets.
type accountsView struct {
	networks []api.LoginNetwork
	read     bool
	note     string
	run      *loginRun
	pick     [][]widget.Clickable // each network's: an account's Sign in, then New account
	outs     []widget.Clickable   // each signed-in account's Sign out
	asking   domain.SpaceID       // the account whose Sign out asks first
	forget   widget.Bool
	out      widget.Clickable
	keep     widget.Clickable
}

// loginRun is a login under way: its answers so far, then what its step asks or shows.
type loginRun struct {
	network api.LoginNetwork
	account string // "" sets a new one up, until kithd names it
	login   string // kithd's name for it, once it has one
	cancel  context.CancelFunc

	ask      []api.LoginField
	fields   []widget.Editor
	answered []answeredField
	answer   chan map[string]string // takes the step's answers; holds one
	code     string
	qr       *qr.Code
	instead  string // the other way the QR code offers
	note     string
	busy     bool // kithd is at work: the page waits for the next step

	send, stop, other widget.Clickable
}

// answeredField is an answer as the page shows it: a secret as dots. key is its field's,
// so a field asked again replaces it.
type answeredField struct{ key, label, shown string }

// loginTitle is what the login is called, as the TUI's pane title says it.
func loginTitle(r *loginRun) string {
	if r.account == "" {
		return r.network.Label + " — a new account"
	}
	return r.network.Label + " " + r.account
}

// readNetworks reads the networks kithd can log in to, afresh.
func (u *ui) readNetworks(ctx context.Context) {
	networks, err := u.backend.LoginNetworks(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	defer u.w.Invalidate()
	if err != nil {
		u.accounts.note = "Could not list the networks: " + err.Error()
		return
	}
	u.accounts.networks, u.accounts.read = networks, true
}

// beginLogin has kithd log account in on network ("" sets a new one up); none while
// another runs.
func (u *ui) beginLogin(ctx context.Context, network api.LoginNetwork, account string) {
	a := &u.accounts
	if a.run != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	r := &loginRun{network: network, account: account, cancel: cancel, note: "Signing in…", busy: true, answer: make(chan map[string]string, 1)}
	a.run, a.note = r, ""
	go u.driveLogin(ctx, r)
}

// driveLogin leads r from its first step to its end, off the frame loop.
func (u *ui) driveLogin(ctx context.Context, r *loginRun) {
	defer r.cancel()
	step, err := u.backend.BeginLogin(ctx, r.network.Network, r.account)
	for err == nil {
		values, over, serr := u.loginStep(ctx, r, step)
		if over {
			return
		}
		if err = serr; err == nil {
			step, err = u.backend.AnswerLogin(ctx, step.Login, values)
		}
	}
	u.mu.Lock()
	login := r.login
	shown := u.accounts.run == r
	u.mu.Unlock()
	if login != "" && ctx.Err() != nil {
		// Canceled or timed out here: kithd ends it too (ended already, or gone: it ends
		// on its own).
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = u.backend.CancelLogin(stop, login)
		cancel()
	}
	if !shown {
		return
	}
	note := fmt.Sprintf("Could not sign in to %s: %v", r.network.Label, err)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		note = fmt.Sprintf("It waited %d minutes and gave up; start it again.", int(loginTimeout/time.Minute))
	}
	u.endLogin(r, note)
}

// endLogin ends r, if it is the login shown, saying note.
func (u *ui) endLogin(r *loginRun, note string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	defer u.w.Invalidate()
	if u.accounts.run != r {
		return
	}
	u.accounts.run, u.accounts.note = nil, note
	r.cancel()
}

// loginStep does what kithd's step says (ask, show, write, or end) and returns what to
// answer it with: the fields' values, or none while kithd waits for the phone or the
// written account. over when the login ended here.
func (u *ui) loginStep(ctx context.Context, r *loginRun, step api.LoginStep) (values map[string]string, over bool, err error) {
	u.mu.Lock()
	if u.accounts.run != r {
		u.mu.Unlock()
		return nil, false, context.Canceled // ended meanwhile: kithd's login is canceled
	}
	r.login, r.account = step.Login, cmp.Or(step.Account, r.account)
	r.ask, r.fields, r.code, r.qr, r.instead = nil, nil, "", nil, ""
	u.mu.Unlock()
	u.w.Invalidate()
	switch {
	case step.Restart:
		u.endLogin(r, fmt.Sprintf("Could not sign in to %s: %s: restart kithd, then sign in again.", r.network.Label, cmp.Or(step.Done, "kithd must restart")))
		return nil, true, nil
	case step.Done != "":
		u.endLogin(r, step.Done)
		go u.loadRail(context.WithoutCancel(ctx)) // the rooms follow kithd's own news of them
		return nil, true, nil
	case step.Code != "" || step.QR != "":
		u.showCode(r, step)
		return nil, false, nil
	case step.Configure != nil:
		u.mu.Lock()
		r.note = "Setting the account up…"
		u.mu.Unlock()
		return nil, false, u.writeAccount(ctx, *step.Configure)
	case len(step.Ask) == 0:
		return nil, false, errors.New("kithd answered a step with nothing to do")
	}
	u.askFields(r, step)
	select {
	case values = <-r.answer:
		return values, false, nil
	case <-ctx.Done():
		return nil, false, fmt.Errorf("waiting for an answer: %w", ctx.Err())
	}
}

// showCode shows a code to type elsewhere, or a QR code for a phone to scan, while
// kithd waits.
func (u *ui) showCode(r *loginRun, step api.LoginStep) {
	var code *qr.Code
	note := step.Note
	if step.QR != "" {
		var err error
		if code, err = qr.Encode(step.QR, qr.L); err != nil {
			note = "The QR code could not be drawn: " + err.Error()
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	defer u.w.Invalidate()
	r.code, r.qr, r.note, r.busy = step.Code, code, note, true
	if code != nil {
		r.instead = step.Instead
	}
}

// askFields shows the step's fields, each with its suggestion. A field asked again was
// refused: its earlier answer goes, and the note says why.
func (u *ui) askFields(r *loginRun, step api.LoginStep) {
	u.mu.Lock()
	defer u.mu.Unlock()
	defer u.w.Invalidate()
	r.ask, r.fields, r.note, r.busy = step.Ask, make([]widget.Editor, len(step.Ask)), step.Note, false
	for i, f := range step.Ask {
		singleLine(&r.fields[i], f.Value)
		if f.Secret {
			r.fields[i].Mask = '•'
		}
	}
	r.answered = slices.DeleteFunc(slices.Clone(r.answered), func(a answeredField) bool {
		return slices.ContainsFunc(step.Ask, func(f api.LoginField) bool { return f.Key == a.key })
	})
}

// submitLogin answers the fields the step asks with what is typed: a required one left
// empty is asked again, and nothing is sent. The fields are emptied: the window keeps no
// answer.
func (u *ui) submitLogin(r *loginRun) {
	if r.busy || len(r.ask) == 0 {
		return
	}
	values := make(map[string]string, len(r.ask))
	answered := slices.Clone(r.answered)
	for i, f := range r.ask {
		value := strings.TrimSpace(r.fields[i].Text())
		if value == "" && !f.Optional {
			r.note = f.Label + " is needed"
			return
		}
		values[f.Key] = value
		shown := value
		if f.Secret {
			shown = hiddenAnswer
		}
		answered = append(answered, answeredField{key: f.Key, label: f.Label, shown: shown})
	}
	for i := range r.fields {
		r.fields[i].SetText("")
	}
	r.ask, r.fields, r.answered, r.note, r.busy = nil, nil, answered, "Signing in…", true
	r.answer <- values
}

// takeInstead takes the other way the QR code on screen offers.
func (u *ui) takeInstead(ctx context.Context, r *loginRun) {
	if r.qr == nil || r.instead == "" {
		return
	}
	r.instead, r.note = "", "Taking the other way…"
	login := r.login
	go func() {
		if err := u.backend.InsteadLogin(ctx, login); err != nil {
			u.mu.Lock()
			defer u.mu.Unlock()
			defer u.w.Invalidate()
			if u.accounts.run == r {
				r.note = "Could not sign in another way: " + err.Error()
			}
		}
	}()
}

// cancelLogin abandons the login under way: kithd ends it, and whatever it answers after
// is dropped.
func (u *ui) cancelLogin() {
	r := u.accounts.run
	if r == nil {
		return
	}
	u.accounts.run, u.accounts.note = nil, "Sign-in canceled."
	r.cancel() // driveLogin has kithd end it
}

// writeAccount writes a configure step's new account into the bridge's config through
// kithd, as the relay's WriteAccount does: read, the record added (config.Config.Write,
// as the TUI's login writes it), written at the revision read. Another writer between
// the read and the write has it read again and add the record to that, at most
// changeTries times, so neither change is lost.
func (u *ui) writeAccount(ctx context.Context, rec api.LoginRecord) error {
	for tries := 1; ; tries++ {
		snap, err := u.backend.GetConfig(ctx)
		if err != nil {
			return fmt.Errorf("reading the bridge's config: %w", err)
		}
		if werr := snap.Config.Write(rec.Table, rec.Values); werr != nil {
			return fmt.Errorf("set the account up: %w", werr)
		}
		_, err = u.backend.UpdateConfig(ctx, snap.Revision, snap.Config)
		if err == nil {
			return nil
		}
		if !errors.Is(err, api.ErrConfigMoved) || tries >= changeTries {
			return fmt.Errorf("writing the bridge's config: %w", err)
		}
	}
}

// signedIn are the rail's account spaces: each an account one may sign out of.
func (u *ui) signedIn() []domain.RailRow {
	var out []domain.RailRow
	for i := range u.rail.rows {
		if r := &u.rail.rows[i]; r.Owner != "" && r.Space != "" {
			out = append(out, *r)
		}
	}
	return out
}

// signOut signs out of the account whose own space row is, as the TUI's rail does:
// forget drops its rooms and their history here too.
func (u *ui) signOut(ctx context.Context, row domain.RailRow, forget bool) {
	u.accounts.note = "Signing out of " + row.Label + "…"
	go func() {
		err := u.backend.SignOut(ctx, row.Space, forget)
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		if err != nil {
			u.accounts.note = "Could not sign out of " + row.Label + ": " + err.Error()
			return
		}
		u.accounts.note = "Signed out of " + row.Label + "."
		go u.loadRail(ctx)
	}()
}

// accountsClicks acts on the section's clicks before the page is drawn.
func (u *ui) accountsClicks(ctx context.Context, gtx C) {
	if r := u.accounts.run; r != nil {
		u.loginClicks(ctx, gtx, r)
	}
	u.networkClicks(ctx, gtx)
	u.signOutClicks(ctx, gtx)
}

// loginClicks acts on the login under way: its fields sent, the other way taken, or
// Cancel.
func (u *ui) loginClicks(ctx context.Context, gtx C, r *loginRun) {
	send := r.send.Clicked(gtx)
	for i := range r.fields {
		if s, _ := submitted(gtx, &r.fields[i]); s {
			send = true
		}
	}
	if send {
		u.submitLogin(r)
	}
	if r.other.Clicked(gtx) {
		u.takeInstead(ctx, r)
	}
	if r.stop.Clicked(gtx) {
		u.cancelLogin()
	}
}

// networkClicks begins the login a network's row asks for: an account's, or a new one.
func (u *ui) networkClicks(ctx context.Context, gtx C) {
	a := &u.accounts
	for i, n := range a.networks {
		if i >= len(a.pick) {
			break
		}
		for j := range a.pick[i] {
			if !a.pick[i][j].Clicked(gtx) {
				continue
			}
			account := ""
			if j < len(n.Accounts) {
				account = n.Accounts[j].Name
			}
			u.beginLogin(ctx, n, account)
		}
	}
}

// signOutClicks acts on Sign out: it asks first, then signs out or keeps the account.
func (u *ui) signOutClicks(ctx context.Context, gtx C) {
	a := &u.accounts
	rows := u.signedIn()
	for i := range min(len(rows), len(a.outs)) {
		if a.outs[i].Clicked(gtx) {
			a.asking, a.forget.Value = rows[i].Space, false
		}
	}
	if a.keep.Clicked(gtx) {
		a.asking = ""
	}
	if a.out.Clicked(gtx) {
		if i := slices.IndexFunc(rows, func(r domain.RailRow) bool { return r.Space == a.asking }); i >= 0 {
			u.signOut(ctx, rows[i], a.forget.Value)
		}
		a.asking = ""
	}
}

// accountsRows are the section's rows: the login under way or the networks to log in
// to, then the accounts signed in.
func (u *ui) accountsRows() []layout.Widget {
	a := &u.accounts
	rows := []layout.Widget{
		func(gtx C) D {
			return layout.Inset{Top: unit.Dp(10)}.Layout(gtx, material.H6(u.th, "Accounts").Layout)
		},
		u.detail("Sign a network account in again, or set a new one up: the network leads the way, a step at a time."),
	}
	if a.note != "" {
		rows = append(rows, u.detail(a.note))
	}
	if a.run != nil {
		rows = append(rows, u.runRows(a.run)...)
	} else {
		rows = append(rows, u.networkRows()...)
	}
	return append(rows, u.signOutRows()...)
}

// networkRows are the networks kithd can log in to, each account's Sign in and New
// account.
func (u *ui) networkRows() []layout.Widget {
	a := &u.accounts
	if !a.read {
		if a.note == "" {
			return []layout.Widget{u.detail("Reading the networks")}
		}
		return nil
	}
	if len(a.networks) == 0 {
		return []layout.Widget{u.detail("kithd can log in to no network.")}
	}
	if len(a.pick) != len(a.networks) {
		a.pick = make([][]widget.Clickable, len(a.networks))
	}
	var rows []layout.Widget
	for i, n := range a.networks {
		a.pick[i] = sized(a.pick[i], len(n.Accounts)+1)
		btns := a.pick[i]
		rows = append(rows, func(gtx C) D {
			return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, material.Subtitle1(u.th, n.Label).Layout)
		})
		if n.Detail != "" {
			rows = append(rows, u.detail(n.Detail))
		}
		for j, acc := range n.Accounts {
			rows = append(rows, func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(material.Body1(u.th, acc.Name+"  ").Layout),
					layout.Flexed(1, u.detail(acc.Detail)),
					layout.Rigid(func(gtx C) D { return u.button(gtx, &btns[j], "Sign in", true, false) }),
				)
			})
		}
		rows = append(rows, func(gtx C) D {
			return layout.Flex{}.Layout(gtx, layout.Rigid(func(gtx C) D { return u.button(gtx, &btns[len(btns)-1], "New account", true, false) }))
		})
	}
	return rows
}

// runRows are the login under way: its answers so far, then the step's fields with
// Continue, or its code, note and QR code with the other way it offers; Cancel either
// way.
func (u *ui) runRows(r *loginRun) []layout.Widget {
	rows := []layout.Widget{func(gtx C) D {
		return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, material.Subtitle1(u.th, "Sign in: "+loginTitle(r)).Layout)
	}}
	for _, a := range r.answered {
		rows = append(rows, func(gtx C) D {
			return layout.Flex{}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					gtx.Constraints.Min.X = gtx.Dp(140)
					return u.detail(a.label)(gtx)
				}),
				layout.Rigid(material.Body1(u.th, a.shown).Layout),
			)
		})
	}
	actions := []layout.FlexChild{}
	action := func(btn *widget.Clickable, label string, enabled bool) {
		actions = append(actions, layout.Rigid(func(gtx C) D {
			return layout.Inset{Right: unit.Dp(6)}.Layout(gtx, func(gtx C) D { return u.button(gtx, btn, label, enabled, false) })
		}))
	}
	if len(r.ask) > 0 {
		rows = append(rows, u.askRows(r)...)
		action(&r.send, "Continue", true)
	} else {
		if r.code != "" {
			rows = append(rows, material.H4(u.th, r.code).Layout)
		}
		rows = append(rows, u.paragraphs(r.note)...)
		if r.qr != nil {
			code := r.qr
			rows = append(rows, func(gtx C) D { return drawQR(gtx, code) })
		}
		if r.instead != "" {
			action(&r.other, r.instead, true)
		}
	}
	action(&r.stop, "Cancel", true)
	return append(rows, func(gtx C) D { return layout.Flex{Alignment: layout.Middle}.Layout(gtx, actions...) })
}

// askRows are the step's fields, each with its label and help, under why one was
// asked again.
func (u *ui) askRows(r *loginRun) []layout.Widget {
	var rows []layout.Widget
	if r.note != "" {
		rows = append(rows, material.Body1(u.th, r.note).Layout)
	}
	for i := range r.ask {
		f := &r.ask[i]
		label := f.Label
		if f.Optional {
			label += " (may be left empty)"
		}
		rows = append(rows, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					gtx.Constraints.Min.X = gtx.Dp(140)
					return material.Body1(u.th, label).Layout(gtx)
				}),
				layout.Flexed(1, func(gtx C) D { return u.field(gtx, u.editor(&r.fields[i], "").Layout) }),
			)
		})
		rows = append(rows, u.paragraphs(f.Help)...)
	}
	return rows
}

// paragraphs are text's paragraphs (split at blank lines), as the TUI draws a field's
// help.
func (u *ui) paragraphs(text string) []layout.Widget {
	var rows []layout.Widget
	for p := range strings.SplitSeq(text, "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			rows = append(rows, u.detail(p))
		}
	}
	return rows
}

// drawQR draws code for a phone to scan: dark on light whatever the theme, inside its
// quiet zone, each module a whole number of pixels.
func drawQR(gtx C, code *qr.Code) D {
	side := code.Size + 2*qrQuiet
	module := max(1, min(gtx.Dp(6), gtx.Constraints.Max.X/side))
	size := image.Pt(side*module, side*module)
	paint.FillShape(gtx.Ops, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}, clip.Rect{Max: size}.Op())
	for y := range code.Size {
		for x := range code.Size {
			if code.Black(x, y) {
				at := image.Pt((x+qrQuiet)*module, (y+qrQuiet)*module)
				paint.FillShape(gtx.Ops, color.NRGBA{A: 0xff}, clip.Rect{Min: at, Max: at.Add(image.Pt(module, module))}.Op())
			}
		}
	}
	return D{Size: size}
}

// signOutRows are the accounts signed in, each with Sign out, which asks first whether
// its rooms and their history go too.
func (u *ui) signOutRows() []layout.Widget {
	a := &u.accounts
	accounts := u.signedIn()
	if len(accounts) == 0 {
		return nil
	}
	a.outs = sized(a.outs, len(accounts))
	rows := []layout.Widget{func(gtx C) D {
		return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, material.Subtitle1(u.th, "Signed in").Layout)
	}}
	for i := range accounts {
		row := &accounts[i]
		if a.asking != row.Space {
			rows = append(rows, func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, material.Body1(u.th, row.Label).Layout),
					layout.Rigid(func(gtx C) D { return u.button(gtx, &a.outs[i], "Sign out", true, false) }),
				)
			})
			continue
		}
		rooms := len(slices.Compact(slices.Sorted(slices.Values(row.Rooms))))
		rows = append(rows,
			func(gtx C) D {
				return material.Body1(u.th, "Sign out of "+row.Label+"? Its session ends; signing in brings it back.").Layout(gtx)
			},
			func(gtx C) D {
				return material.CheckBox(u.th, &a.forget, fmt.Sprintf("Also forget its %d rooms and their history here", rooms)).Layout(gtx)
			},
			func(gtx C) D {
				return layout.Flex{}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						return layout.Inset{Right: unit.Dp(6)}.Layout(gtx, func(gtx C) D { return u.button(gtx, &a.out, "Sign out", true, false) })
					}),
					layout.Rigid(func(gtx C) D { return u.button(gtx, &a.keep, "Keep it", true, false) }),
				)
			})
	}
	return rows
}
