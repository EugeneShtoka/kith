//go:build gio

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	pc "github.com/EugeneShtoka/kith/internal/api/backend/v1/protoconv"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/devicekey"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/pairing"
)

// pairKithd stands in for kithd's devices: a list, a pairing that gives its ticket, waits
// for the test to have a device answer (answer closed), then for the confirmation, and
// ends with its outcome. refuse fails every pairing with it; ended is closed when a
// pairing's stream ends, however.
type pairKithd struct {
	backendv1connect.UnimplementedBackendServiceHandler
	mu       sync.Mutex
	devices  []*v1.Device
	reads    int
	removed  []string
	confirms []string
	ticket   *v1.PairingTicket
	answer   chan struct{}
	outcome  chan v1.PairingOutcome
	ended    chan struct{}
	refuse   error
}

func newPairKithd(t *testing.T) *pairKithd {
	t.Helper()
	key, err := devicekey.Generate()
	if err != nil {
		t.Fatal(err)
	}
	id, err := devicekey.IDOf(key.Public())
	if err != nil {
		t.Fatal(err)
	}
	return &pairKithd{
		devices: []*v1.Device{{Name: "laptop", Id: "dev-laptop"}, {Name: "phone", Id: "dev-phone"}},
		ticket: pc.PairingTicketToProto(domain.PairingTicket{Token: pairing.NewToken().String(), Addresses: []string{"192.0.2.1:7443"},
			ID: id.String(), Expires: time.Now().Add(10 * time.Minute)}),
		answer: make(chan struct{}), outcome: make(chan v1.PairingOutcome, 1), ended: make(chan struct{}),
	}
}

func (k *pairKithd) Devices(context.Context, *connect.Request[v1.DevicesRequest]) (*connect.Response[v1.DevicesResponse], error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.reads++
	return connect.NewResponse(&v1.DevicesResponse{Self: "dev-kithd", Devices: slices.Clone(k.devices)}), nil
}

func (k *pairKithd) RemoveDevice(_ context.Context, r *connect.Request[v1.RemoveDeviceRequest]) (*connect.Response[v1.RemoveDeviceResponse], error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.removed = append(k.removed, r.Msg.GetId())
	k.devices = slices.DeleteFunc(k.devices, func(d *v1.Device) bool { return d.GetId() == r.Msg.GetId() })
	return connect.NewResponse(&v1.RemoveDeviceResponse{}), nil
}

func (k *pairKithd) StartPairing(ctx context.Context, _ *connect.Request[v1.StartPairingRequest], st *connect.ServerStream[v1.StartPairingResponse]) error {
	defer close(k.ended)
	if k.refuse != nil {
		return k.refuse
	}
	if err := st.Send(&v1.StartPairingResponse{Event: &v1.StartPairingResponse_Ticket{Ticket: k.ticket}}); err != nil {
		return err
	}
	select {
	case <-k.answer:
	case <-ctx.Done():
		return ctx.Err()
	}
	pending := &v1.PendingDevice{Name: "tablet", Id: "dev-tablet", Digits: "123456", Role: "client"}
	if err := st.Send(&v1.StartPairingResponse{Event: &v1.StartPairingResponse_Pending{Pending: pending}}); err != nil {
		return err
	}
	select {
	case o := <-k.outcome:
		if o == v1.PairingOutcome_PAIRING_OUTCOME_CONFIRMED {
			k.mu.Lock()
			k.devices = append(k.devices, &v1.Device{Name: "tablet", Id: "dev-tablet"})
			k.mu.Unlock()
		}
		return st.Send(&v1.StartPairingResponse{Event: &v1.StartPairingResponse_Outcome{Outcome: o}})
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (k *pairKithd) ConfirmPairing(_ context.Context, r *connect.Request[v1.ConfirmPairingRequest]) (*connect.Response[v1.ConfirmPairingResponse], error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.confirms = append(k.confirms, r.Msg.GetToken()+" "+strconv.FormatBool(r.Msg.GetAccept()))
	o := v1.PairingOutcome_PAIRING_OUTCOME_REFUSED
	if r.Msg.GetAccept() {
		o = v1.PairingOutcome_PAIRING_OUTCOME_CONFIRMED
	}
	select {
	case k.outcome <- o:
	default: // a second answer for one pairing: kithd heard it, and it changes nothing
	}
	return connect.NewResponse(&v1.ConfirmPairingResponse{}), nil
}

// devicesUI is a window on k with the settings page open and the devices read.
func devicesUI(t *testing.T, k *pairKithd) *ui {
	t.Helper()
	u := kithdUI(t, k)
	u.pal = themeOf(config.Config{}, config.Device{})
	u.devicePath = filepath.Join(t.TempDir(), "device.toml")
	if err := os.WriteFile(u.devicePath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	u.openSettings()
	u.mu.Unlock()
	u.readDevices(t.Context())
	if !u.devices.read {
		t.Fatal(u.devices.note)
	}
	drawSettings(t, u)
	return u
}

// clickDrawn clicks what btn picks, and draws the page as the frames around it do.
func clickDrawn(t *testing.T, u *ui, btn func(v *devicesView)) {
	t.Helper()
	u.mu.Lock()
	btn(&u.devices)
	u.mu.Unlock()
	drawSettings(t, u)
}

// A pairing shows the line and QR code the new device joins with, then the device that
// answered with the digits both show; confirmed, it is paired and listed, refused,
// nothing is: kithd hears the answer for the pairing's token.
func TestAPairingIsAnsweredForTheDeviceShown(t *testing.T) {
	for _, accept := range []bool{true, false} {
		t.Run(strconv.FormatBool(accept), func(t *testing.T) {
			k := newPairKithd(t)
			u := devicesUI(t, k)
			clickDrawn(t, u, func(v *devicesView) { v.pair.Click() })
			var p *pairingRun
			settled(t, u, "the code shown", func() bool { p = u.devices.pairing; return p != nil && p.code != nil })
			inv, err := pairing.ParseURI(p.uriField.Text())
			if err != nil || inv.Token.String() != k.ticket.GetToken() || inv.ID.String() != k.ticket.GetId() {
				t.Fatalf("the line %q reads as %+v, %v", p.uriField.Text(), inv, err)
			}
			drawSettings(t, u)
			close(k.answer)
			settled(t, u, "the device shown", func() bool { return p.pending != nil })
			drawSettings(t, u)
			for range 2 { // a second click before the outcome sends nothing more
				clickDrawn(t, u, func(*devicesView) {
					if accept {
						p.confirm.Click()
					} else {
						p.refuse.Click()
					}
				})
			}
			want, listed := pairingEnds[2], 2 // refused
			if accept {
				want, listed = pairingEnds[1], 3
			}
			settled(t, u, "ended", func() bool { return p.ended != "" })
			settled(t, u, "the list read", func() bool { return len(u.devices.list) == listed })
			drawSettings(t, u)
			k.mu.Lock()
			confirms := slices.Clone(k.confirms)
			k.mu.Unlock()
			if p.ended != want || !slices.Equal(confirms, []string{k.ticket.GetToken() + " " + strconv.FormatBool(accept)}) {
				t.Fatalf("the page says %q; kithd heard %v", p.ended, confirms)
			}
			clickDrawn(t, u, func(*devicesView) { p.close.Click() })
			if u.devices.pairing != nil {
				t.Fatal("Close left the pairing shown")
			}
		})
	}
}

// Closing a pairing before it ends ends it in kithd, unconfirmed: what kithd answers
// after is dropped, and another can open.
func TestAClosedPairingEndsInKithd(t *testing.T) {
	k := newPairKithd(t)
	u := devicesUI(t, k)
	clickDrawn(t, u, func(v *devicesView) { v.pair.Click() })
	var p *pairingRun
	settled(t, u, "the code shown", func() bool { p = u.devices.pairing; return p != nil && p.code != nil })
	drawSettings(t, u)
	clickDrawn(t, u, func(*devicesView) { p.close.Click() })
	select {
	case <-k.ended:
	case <-time.After(5 * time.Second):
		t.Fatal("kithd's pairing never ended")
	}
	stays(t, u, "closed", func() bool { return u.devices.pairing == nil && p.ended == "" })
	k.ended = make(chan struct{})
	clickDrawn(t, u, func(v *devicesView) { v.pair.Click() })
	settled(t, u, "another opened", func() bool { return u.devices.pairing != nil && u.devices.pairing != p })
	u.mu.Lock()
	u.closePairing()
	u.mu.Unlock()
}

// A pairing kithd refuses for listening nowhere says what to set; another failure says
// why.
func TestARefusedPairingSaysWhy(t *testing.T) {
	for _, tc := range []struct {
		refuse error
		want   string
	}{
		{connect.NewError(connect.CodeFailedPrecondition, errors.New("set [remote] listen to pair a device")), notListening},
		{connect.NewError(connect.CodeInternal, errors.New("the key store is locked")), "Not paired: "},
	} {
		k := newPairKithd(t)
		k.refuse = tc.refuse
		u := devicesUI(t, k)
		clickDrawn(t, u, func(v *devicesView) { v.pair.Click() })
		var p *pairingRun
		settled(t, u, "ended", func() bool { p = u.devices.pairing; return p != nil && p.ended != "" })
		if !strings.HasPrefix(p.ended, tc.want) {
			t.Errorf("the page says %q", p.ended)
		}
		drawSettings(t, u)
	}
}

// Unpair asks first; Keep it unpairs nothing, Unpair unpairs that device and reads the
// list again.
func TestUnpairAsksFirst(t *testing.T) {
	k := newPairKithd(t)
	u := devicesUI(t, k)
	clickDrawn(t, u, func(v *devicesView) { v.unpair[1].Click() })
	clickDrawn(t, u, func(v *devicesView) { v.keep.Click() })
	clickDrawn(t, u, func(v *devicesView) { v.unpair[1].Click() })
	if u.devices.asking != "dev-phone" {
		t.Fatalf("asking about %q", u.devices.asking)
	}
	clickDrawn(t, u, func(v *devicesView) { v.sure.Click() })
	settled(t, u, "unpaired", func() bool { return u.devices.note == "Unpaired phone." && len(u.devices.list) == 1 })
	k.mu.Lock()
	defer k.mu.Unlock()
	if !slices.Equal(k.removed, []string{"dev-phone"}) {
		t.Fatalf("kithd unpaired %v", k.removed)
	}
}

// Join reads the pasted line first: one that is no pairing's says so, one that is asks
// with the bridge it names before anything is dialed, and Keep this one drops it.
func TestJoinAsksWithTheBridgeNamed(t *testing.T) {
	k := newPairKithd(t)
	u := devicesUI(t, k)
	u.mu.Lock()
	u.devices.joinURI.SetText("https://example.invalid/not-a-pairing")
	u.mu.Unlock()
	clickDrawn(t, u, func(v *devicesView) { v.joinStart.Click() })
	if j := u.devices.join; j == nil || j.failed == "" || j.started {
		t.Fatalf("a line that is none: %+v", j)
	}
	id, _ := devicekey.ParseID(k.ticket.GetId())
	token, _ := pairing.ParseToken(k.ticket.GetToken())
	line := pairing.Invite{Addresses: k.ticket.GetAddresses(), ID: id, Token: token, Expires: time.Now().Add(time.Hour)}.URI()
	u.mu.Lock()
	u.devices.joinURI.SetText(line)
	u.mu.Unlock()
	clickDrawn(t, u, func(v *devicesView) { v.joinStart.Click() })
	j := u.devices.join
	if j == nil || j.failed != "" || j.started || j.invite.ID != id {
		t.Fatalf("a pairing's line: %+v", j)
	}
	clickDrawn(t, u, func(*devicesView) { j.keep.Click() })
	if u.devices.join != nil || j.started {
		t.Fatalf("Keep this one left %+v", u.devices.join)
	}
}
