//go:build gio

package main

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"rsc.io/qr"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/devicekey"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/pairing"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// The settings page's Devices, as the desktop's (Devices.tsx, devices.ts): the devices
// paired with this kithd, pairing another by QR code as `kith pair` does, unpairing one,
// and joining a bridge from here as `kith join` does. Unpairing and joining each ask
// first, saying what they will do; a pairing is confirmed only by the device that
// answered it, showing the six digits both screens show. One pairing and one join run at
// a time, each the window's, not the page's: what kithd answers for one closed meanwhile
// is dropped.

// devicesView is the Devices section: kithd's own ID and its devices (read false until
// kithd answers), what it says, the pairing and the join under way, and its widgets.
type devicesView struct {
	self      string
	list      []domain.Device
	read      bool
	note      string
	unpairing string // the device being unpaired, "" none
	asking    string // the device whose Unpair asks first, "" none
	pairing   *pairingRun
	join      *joinRun

	unpair    []widget.Clickable
	sure      widget.Clickable
	keep      widget.Clickable
	name      widget.Editor // the new device's name, optional
	pair      widget.Clickable
	joinURI   widget.Editor
	joinName  widget.Editor
	joinStart widget.Clickable
}

// pairingRun is a pairing under way: the line and QR code the new device joins with,
// then the device that answered, to be confirmed, then how it ended.
type pairingRun struct {
	cancel   context.CancelFunc
	token    string
	uri      string
	code     *qr.Code
	expires  time.Time
	pending  *domain.PendingDevice
	sending  bool // a confirmation or refusal is on its way
	ended    string
	note     string
	uriField widget.Editor

	confirm, refuse, close widget.Clickable
}

// joinRun is a join under way: the bridge the line names, asked first, then the digits
// to compare, then how it ended.
type joinRun struct {
	invite  pairing.Invite
	name    string
	started bool
	cancel  context.CancelFunc
	digits  string
	joined  string // the bridge, as device.toml names it
	failed  string

	sure, keep, dismiss widget.Clickable
}

// pairingEnds say how a pairing ended, by its outcome.
var pairingEnds = map[domain.PairingOutcome]string{
	domain.PairingConfirmed: "Paired. It may now do everything this window may.",
	domain.PairingRefused:   "Refused: nothing was paired.",
	domain.PairingExpired:   "Ten minutes passed unconfirmed: nothing was paired. Pair again for a new code.",
	domain.PairingAbandoned: "The other device went away before it was confirmed: nothing was paired.",
}

// notListening is the end of a pairing kithd refused for listening nowhere a device can
// dial, and what to do about it.
const notListening = "This kithd listens for no other device, so there is nothing to pair with. " +
	"Set [remote] listen in its config.toml to the addresses your devices reach it at, such as " +
	`listen = ["192.168.1.5:7443"], then pair again.`

// readDevices reads kithd's own ID and its devices, afresh.
func (u *ui) readDevices(ctx context.Context) {
	self, list, err := u.backend.Devices(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	defer u.w.Invalidate()
	if err != nil {
		u.devices.note = "Could not list the devices: " + err.Error()
		return
	}
	u.devices.self, u.devices.list, u.devices.read = self, list, true
}

// unpairDevice unpairs the device with id (its connections cut), then reads the list
// again.
func (u *ui) unpairDevice(ctx context.Context, d domain.Device) {
	v := &u.devices
	if v.unpairing != "" {
		return
	}
	label := cmp.Or(d.Name, d.ID)
	v.unpairing, v.note = d.ID, ""
	go func() {
		err := u.backend.RemoveDevice(ctx, d.ID)
		u.mu.Lock()
		v.unpairing, v.note = "", "Unpaired "+label+"."
		if err != nil {
			v.note = label + " was not unpaired: " + err.Error()
		}
		u.mu.Unlock()
		u.readDevices(ctx)
	}()
}

// startPairing opens a pairing for a new device, listed as name ("": the name it gives);
// none while one is open.
func (u *ui) startPairing(ctx context.Context, name string) {
	v := &u.devices
	if v.pairing != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	p := &pairingRun{cancel: cancel}
	p.uriField.ReadOnly = true
	v.pairing = p
	go func() {
		defer cancel()
		outcome, err := u.backend.StartPairing(ctx, strings.TrimSpace(name),
			func(t domain.PairingTicket) { u.pairingTicket(p, t) },
			func(d domain.PendingDevice) { u.pairingPending(p, d) })
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		if u.devices.pairing != p || p.ended != "" {
			return // closed meanwhile: kithd paired nothing
		}
		p.sending = false
		switch {
		case err != nil && strings.Contains(err.Error(), "[remote] listen"):
			p.ended = notListening
		case err != nil:
			p.ended = "Not paired: " + err.Error()
		default:
			p.ended = cmp.Or(pairingEnds[outcome], "Not paired.")
		}
		if outcome == domain.PairingConfirmed {
			go u.readDevices(context.WithoutCancel(ctx))
		}
	}()
}

// pairingTicket shows the ticket as the kith://pair line the new device joins with, and
// as its QR code.
func (u *ui) pairingTicket(p *pairingRun, t domain.PairingTicket) {
	id, err := devicekey.ParseID(t.ID)
	var token pairing.Token
	if err == nil {
		token, err = pairing.ParseToken(t.Token)
	}
	var uri string
	var code *qr.Code
	if err == nil {
		uri = pairing.Invite{Addresses: t.Addresses, ID: id, Token: token, Expires: t.Expires}.URI()
		code, err = qr.Encode(uri, qr.L)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	defer u.w.Invalidate()
	p.token, p.uri, p.code, p.expires = t.Token, uri, code, t.Expires
	p.uriField.SetText(uri)
	if err != nil {
		p.note = "The pairing's code could not be shown: " + err.Error()
	}
}

// pairingPending shows the device that answered, to be confirmed.
func (u *ui) pairingPending(p *pairingRun, d domain.PendingDevice) {
	u.mu.Lock()
	defer u.mu.Unlock()
	defer u.w.Invalidate()
	p.pending = &d
}

// answerPairing pairs the device that answered (accept), or refuses it; kithd then ends
// the pairing, which says how.
func (u *ui) answerPairing(ctx context.Context, p *pairingRun, accept bool) {
	if p.pending == nil || p.sending || p.ended != "" {
		return
	}
	p.sending, p.note = true, ""
	token := p.token
	go func() {
		_, err := u.backend.ConfirmPairing(ctx, token, accept)
		if err == nil {
			return // the pairing's outcome says the rest
		}
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		if u.devices.pairing == p {
			p.sending, p.note = false, err.Error()
		}
	}()
}

// closePairing ends the pairing shown, if it still runs: kithd pairs nothing.
func (u *ui) closePairing() {
	if p := u.devices.pairing; p != nil {
		u.devices.pairing = nil
		p.cancel()
	}
}

// askJoin reads the pasted line, to show the bridge it names before joining it; a line
// that is none is said.
func (u *ui) askJoin(uri, name string) {
	v := &u.devices
	if v.join != nil && v.join.failed == "" {
		return
	}
	inv, err := pairing.ParseURI(strings.TrimSpace(uri))
	if err != nil {
		v.join = &joinRun{failed: err.Error()}
		return
	}
	v.join = &joinRun{invite: inv, name: strings.TrimSpace(name)}
}

// startJoin joins the bridge asked about, as `kith join` does: this machine's device key,
// the pairing answered and its digits checked, and the bridge written into device.toml.
func (u *ui) startJoin(ctx context.Context, j *joinRun) {
	if j.started {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	j.started, j.cancel = true, cancel
	configPath := u.configPath
	go func() {
		defer cancel()
		joined, err := joinFromHere(ctx, configPath, j.invite, j.name, func(digits string) {
			u.mu.Lock()
			defer u.mu.Unlock()
			defer u.w.Invalidate()
			j.digits = digits
		})
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		if u.devices.join != j {
			return
		}
		if err != nil {
			j.failed = err.Error()
			return
		}
		j.joined = joined
	}()
}

// dismissJoin drops the join shown; one under way is cut, unconfirmed.
func (u *ui) dismissJoin() {
	if j := u.devices.join; j != nil {
		u.devices.join = nil
		if j.cancel != nil {
			j.cancel()
		}
	}
}

// joinFromHere answers inv's pairing as this machine, listed as name (its host name when
// none), and writes the bridge into the device file next to configPath once the trusted
// device confirms it; it returns the bridge as device.toml names it.
func joinFromHere(ctx context.Context, configPath string, inv pairing.Invite, name string, digits func(string)) (string, error) {
	if configPath == "" {
		var err error
		if configPath, err = config.Path(); err != nil {
			return "", fmt.Errorf("finding the config: %w", err)
		}
	}
	if name == "" {
		name, _ = os.Hostname() // none leaves the name to the bridge's side, as kith join does
	}
	storage, allowFile, err := setup.ClientStorage(configPath)
	if err != nil {
		return "", fmt.Errorf("this machine's storage: %w", err)
	}
	key, err := clientKey(storage, allowFile)
	if err != nil {
		return "", fmt.Errorf("this machine's device key: %w", err)
	}
	cert, err := devicekey.Certificate(key)
	if err != nil {
		return "", fmt.Errorf("this machine's device key: %w", err)
	}
	self, err := certID(cert)
	if err != nil {
		return "", err
	}
	b := daemon.NewBridgeRemote(cert, inv.ID, inv.Addresses)
	defer b.Stop()
	if jerr := b.Join(ctx, inv, self, name, digits); jerr != nil {
		return "", fmt.Errorf("not joined: %w", jerr)
	}
	entry, err := setup.RememberBridge(config.DevicePath(configPath), inv)
	if err != nil {
		return "", fmt.Errorf("paired, but %w", err)
	}
	return entry.Name, nil
}

// certID is the device ID of the key cert carries.
func certID(cert tls.Certificate) (devicekey.ID, error) {
	if cert.Leaf == nil {
		return devicekey.ID{}, errors.New("this machine's device key: no certificate")
	}
	id, err := devicekey.IDOf(cert.Leaf.PublicKey)
	if err != nil {
		return devicekey.ID{}, fmt.Errorf("this machine's device key: %w", err)
	}
	return id, nil
}

// devicesClicks acts on the section's clicks before the page is drawn.
func (u *ui) devicesClicks(ctx context.Context, gtx C) {
	v := &u.devices
	for i := range min(len(v.list), len(v.unpair)) {
		if v.unpair[i].Clicked(gtx) {
			v.asking = v.list[i].ID
		}
	}
	if v.keep.Clicked(gtx) {
		v.asking = ""
	}
	if v.sure.Clicked(gtx) {
		for i := range v.list {
			if v.list[i].ID == v.asking {
				u.unpairDevice(ctx, v.list[i])
			}
		}
		v.asking = ""
	}
	if s, _ := submitted(gtx, &v.name); s || v.pair.Clicked(gtx) {
		u.startPairing(ctx, v.name.Text())
	}
	if p := v.pairing; p != nil {
		u.pairingClicks(ctx, gtx, p)
	}
	u.joinClicks(ctx, gtx)
}

// pairingClicks acts on the pairing under way: Confirm, Refuse, Close.
func (u *ui) pairingClicks(ctx context.Context, gtx C, p *pairingRun) {
	if p.confirm.Clicked(gtx) {
		u.answerPairing(ctx, p, true)
	}
	if p.refuse.Clicked(gtx) {
		u.answerPairing(ctx, p, false)
	}
	if p.close.Clicked(gtx) {
		u.closePairing()
	}
}

// joinClicks acts on joining a bridge: the line asked about, then joined or kept.
func (u *ui) joinClicks(ctx context.Context, gtx C) {
	v := &u.devices
	if s, _ := submitted(gtx, &v.joinURI); s || v.joinStart.Clicked(gtx) {
		u.askJoin(v.joinURI.Text(), v.joinName.Text())
	}
	j := v.join
	if j == nil {
		return
	}
	if j.sure.Clicked(gtx) {
		u.startJoin(ctx, j)
	}
	if j.keep.Clicked(gtx) || j.dismiss.Clicked(gtx) {
		u.dismissJoin()
	}
}

// devicesRows are the section's rows: kithd's own ID, its devices each with Unpair, Pair
// a device or the pairing under way, then Join a bridge.
func (u *ui) devicesRows() []layout.Widget {
	v := &u.devices
	rows := []layout.Widget{
		func(gtx C) D {
			return layout.Inset{Top: unit.Dp(10)}.Layout(gtx, material.H6(u.th, "Devices").Layout)
		},
		u.detail("A device paired with this kithd may do everything this window may: read and send on every account, change the config, pair and unpair devices. Pair only your own."),
	}
	if v.note != "" {
		rows = append(rows, u.detail(v.note))
	}
	if v.self != "" {
		rows = append(rows, u.detail("This kithd: "+v.self))
	}
	rows = append(rows, u.deviceListRows()...)
	if v.pairing != nil {
		rows = append(rows, u.pairingRows(v.pairing)...)
	} else {
		rows = append(rows, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, func(gtx C) D {
					return u.field(gtx, u.editor(&v.name, "list it as (optional: the name it gives)").Layout)
				}),
				layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
				layout.Rigid(func(gtx C) D { return u.button(gtx, &v.pair, "Pair a device", true, false) }),
			)
		})
	}
	return append(rows, u.joinRows()...)
}

// deviceListRows are the devices paired, each with Unpair, which asks first.
func (u *ui) deviceListRows() []layout.Widget {
	v := &u.devices
	switch {
	case !v.read:
		if v.note == "" {
			return []layout.Widget{u.detail("Reading the devices")}
		}
		return nil
	case len(v.list) == 0:
		return []layout.Widget{u.detail("No device is paired yet.")}
	}
	v.unpair = sized(v.unpair, len(v.list))
	var rows []layout.Widget
	for i := range v.list {
		d := &v.list[i]
		what := "device"
		if d.Role == domain.RoleBridge {
			what = "bridge"
		}
		if !d.AddedAt.IsZero() {
			what += ", paired " + d.AddedAt.Local().Format(time.DateOnly)
		}
		if v.asking == d.ID {
			rows = append(rows,
				material.Body1(u.th, "Unpair "+cmp.Or(d.Name, d.ID)+"? Its connections are cut, and it can no longer reach this kithd.").Layout,
				func(gtx C) D {
					return layout.Flex{}.Layout(gtx,
						layout.Rigid(func(gtx C) D {
							return layout.Inset{Right: unit.Dp(6)}.Layout(gtx, func(gtx C) D { return u.button(gtx, &v.sure, "Unpair", true, false) })
						}),
						layout.Rigid(func(gtx C) D { return u.button(gtx, &v.keep, "Keep it", true, false) }),
					)
				})
			continue
		}
		label := "Unpair"
		if v.unpairing == d.ID {
			label = "Unpairing"
		}
		rows = append(rows, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(material.Body1(u.th, cmp.Or(d.Name, "unnamed")+"  ").Layout),
				layout.Flexed(1, u.detail(what+"  "+d.ID)),
				layout.Rigid(func(gtx C) D { return u.button(gtx, &v.unpair[i], label, v.unpairing == "", false) }),
			)
		})
	}
	return rows
}

// pairingRows are the pairing under way: the code and line to join with, then the device
// that answered with Confirm and Refuse, then how it ended.
func (u *ui) pairingRows(p *pairingRun) []layout.Widget {
	rows := []layout.Widget{func(gtx C) D {
		return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, material.Subtitle1(u.th, "Pair a device").Layout)
	}}
	actions := func(btns ...func(gtx C) D) layout.Widget {
		return func(gtx C) D {
			children := make([]layout.FlexChild, len(btns))
			for i, b := range btns {
				children[i] = layout.Rigid(func(gtx C) D { return layout.Inset{Right: unit.Dp(6)}.Layout(gtx, b) })
			}
			return layout.Flex{}.Layout(gtx, children...)
		}
	}
	closeAs := func(label string) func(gtx C) D {
		return func(gtx C) D { return u.button(gtx, &p.close, label, true, false) }
	}
	switch {
	case p.ended != "":
		return append(rows, u.detail(p.ended), actions(closeAs("Close")))
	case p.pending != nil:
		d := p.pending
		asks := cmp.Or(d.Name, "A device") + " asks to pair"
		if d.Role == domain.RoleBridge {
			asks += " as a bridge: it joins the mesh, and every bridge admits its devices"
		}
		rows = append(rows, material.Body1(u.th, asks+".").Layout, u.detail(d.ID),
			material.Body1(u.th, "It shows").Layout, material.H4(u.th, d.Digits).Layout,
			u.detail("Confirm only if the device asking shows the same six digits."))
		if p.note != "" {
			rows = append(rows, material.Body1(u.th, p.note).Layout)
		}
		return append(rows, actions(
			func(gtx C) D { return u.button(gtx, &p.refuse, "Refuse", !p.sending, false) },
			func(gtx C) D { return u.button(gtx, &p.confirm, "Confirm", !p.sending, false) },
		))
	}
	rows = append(rows, u.detail("On the new device, scan this code, or paste the line below into kith join or its window's Join a bridge."))
	if p.code != nil {
		code := p.code
		rows = append(rows, func(gtx C) D { return drawQR(gtx, code) })
	} else if p.note == "" {
		rows = append(rows, u.detail("Making the code"))
	}
	if p.uri != "" {
		rows = append(rows, func(gtx C) D { return u.field(gtx, material.Editor(u.th, &p.uriField, "").Layout) })
	}
	good := "Good once"
	if !p.expires.IsZero() {
		good += ", until " + p.expires.Local().Format("15:04")
	}
	rows = append(rows, u.detail(good+". Waiting for the device. Closing this ends the pairing."))
	if p.note != "" {
		rows = append(rows, material.Body1(u.th, p.note).Layout)
	}
	return append(rows, actions(closeAs("Cancel")))
}

// joinRows are Join a bridge: the line and a name to be listed as, then the bridge asked
// about, then the digits to compare, then how it ended.
func (u *ui) joinRows() []layout.Widget {
	v := &u.devices
	rows := []layout.Widget{
		func(gtx C) D {
			return layout.Inset{Top: unit.Dp(8)}.Layout(gtx, material.Subtitle1(u.th, "Join a bridge").Layout)
		},
		u.detail("Use another kithd from this device: paste the line its kith pair or its window's Pair a device shows. Once joined, this window, the terminal client and kith-notify here reach kithd there."),
	}
	j := v.join
	button := func(btn *widget.Clickable, label string) func(gtx C) D {
		return func(gtx C) D {
			return layout.Inset{Right: unit.Dp(6)}.Layout(gtx, func(gtx C) D { return u.button(gtx, btn, label, true, false) })
		}
	}
	switch {
	case j == nil || j.failed != "":
		if j != nil {
			rows = append(rows, material.Body1(u.th, "Not joined: "+j.failed).Layout)
		}
		return append(rows, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(2, func(gtx C) D { return u.field(gtx, u.editor(&v.joinURI, "kith://pair…").Layout) }),
				layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
				layout.Flexed(1, func(gtx C) D { return u.field(gtx, u.editor(&v.joinName, "list this device as (optional)").Layout) }),
				layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
				layout.Rigid(func(gtx C) D { return u.button(gtx, &v.joinStart, "Join", true, false) }),
			)
		})
	case j.joined != "":
		return append(rows, material.Body1(u.th, "Joined the bridge "+j.joined+". Start the window again to reach it.").Layout,
			func(gtx C) D { return layout.Flex{}.Layout(gtx, layout.Rigid(button(&j.dismiss, "Close"))) })
	case !j.started:
		return append(rows,
			material.Body1(u.th, "Join the bridge "+j.invite.ID.String()+" at "+strings.Join(j.invite.Addresses, ", ")+"? This machine then reaches kithd there.").Layout,
			func(gtx C) D {
				return layout.Flex{}.Layout(gtx, layout.Rigid(button(&j.sure, "Join it")), layout.Rigid(button(&j.keep, "Keep this one")))
			})
	case j.digits == "":
		rows = append(rows, u.detail("Reaching the bridge"))
	default:
		rows = append(rows, material.Body1(u.th, "The bridge shows").Layout, material.H4(u.th, j.digits).Layout,
			u.detail("Confirm there only if it shows these six digits."))
	}
	return append(rows, func(gtx C) D { return layout.Flex{}.Layout(gtx, layout.Rigid(button(&j.dismiss, "Cancel"))) })
}
