//go:build gio && android

package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"sync/atomic"

	"gioui.org/app"
	"gioui.org/io/event"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/devicekey"
	"github.com/EugeneShtoka/kith/internal/keystore"
	"github.com/EugeneShtoka/kith/internal/pairing"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// keyringless: Android has no keyring, so the device key is a file in the app's private
// storage, which only the app can read (design-android.md, decision 2).
// shortcut: the key is readable by the app's own process, not held by Keystore; sign
// through Keystore over JNI in design-android.md step 2.
const keyringless = true

// faces names Android's own fonts: the theme's shaper holds only system fonts, and go-text
// knows neither Roboto nor a Hebrew font, so sans-serif alone is Noto Sans CJK, which
// lacks і є ґ and Hebrew, and a rune its families lack is tofu, not a fallback. Noto Sans
// Symbols is the only one with the reply arrow ↳ and the drop button's ✕.
const faces = "Roboto, Noto Sans Hebrew, Noto Sans Symbols, sans-serif, emoji"

// picksFiles: Android has no XDG portal to choose a file through, so Settings leaves out
// Import a chat.
// shortcut: no chat import on the phone; offer it once the Kotlin frame has a file picker.
const picksFiles = false

// child is the video window, which Android does not have: a video plays as audio.
type child struct{}

func openChild(uintptr, image.Rectangle) (*child, error) {
	return nil, errors.New("no video window on Android")
}
func (*child) id() uint64           { return 0 }
func (*child) move(image.Rectangle) {}
func (*child) close()               {}

// takeView reads the phone's night mode again with each view Android hands over: a
// switch of it rebuilds the activity, and the view with it.
func (u *ui) takeView(e event.Event) {
	if _, ok := e.(app.AndroidViewEvent); ok {
		u.useScheme(phoneScheme())
	}
}

// links carries a kith:// link the app was asked to open to the join screen, which
// joining wakes to read it.
var (
	links   = make(chan string, 1)
	joining atomic.Pointer[app.Window]
)

// askedToOpen hands a link to the join screen, if it shows; a link opened after the phone
// has joined is not one it asks for.
func askedToOpen(link string) {
	select {
	case links <- link:
	default:
	}
	if w := joining.Load(); w != nil {
		w.Invalidate()
	}
}

// joinFirst shows, until this phone has joined a bridge, a screen that takes a
// kith://pair link, opened by the link itself or pasted, and pairs as `kith join` does.
func joinFirst(w *app.Window, path string) error {
	if _, joined, err := setup.JoinedBridge(path); err != nil || joined {
		return err
	}
	joining.Store(w)
	defer joining.Store(nil)
	j := &joinScreen{
		w: w, path: path, th: material.NewTheme(),
		ed:      widget.Editor{SingleLine: true, Submit: true},
		status:  "Run `kith pair` on a machine the bridge trusts, then open its kith://pair link, or paste the link above.",
		digits:  make(chan string, 1),
		outcome: make(chan error, 1),
	}
	var ops op.Ops
	for {
		switch e := w.Event().(type) {
		case app.DestroyEvent:
			if e.Err != nil {
				return e.Err
			}
			return errors.New("closed before joining a bridge")
		case app.FrameEvent:
			gtx := app.NewContext(&ops, e)
			if joined := j.take(); joined {
				return nil
			}
			j.layout(gtx)
			e.Frame(gtx.Ops)
		}
	}
}

// joinScreen is joinFirst's screen: the link field, Join, and how the pairing stands.
type joinScreen struct {
	w       *app.Window
	path    string
	th      *material.Theme
	ed      widget.Editor
	join    widget.Clickable
	status  string
	busy    bool
	digits  chan string
	outcome chan error
}

// take reads what arrived since the last frame: a link opened, the digits, or the
// pairing's end; true once the phone has joined.
func (j *joinScreen) take() bool {
	select {
	case link := <-links:
		if !j.busy {
			j.ed.SetText(link)
			j.start(link)
		}
	case d := <-j.digits:
		j.status = "This phone shows " + d + ". Confirm on the other device that it shows the same."
	case err := <-j.outcome:
		if err == nil {
			return true
		}
		j.busy, j.status = false, err.Error()
	default:
	}
	return false
}

// start pairs with the bridge uri names, unless it is not a pairing link.
func (j *joinScreen) start(uri string) {
	inv, err := pairing.ParseURI(uri)
	if err != nil {
		j.status = err.Error()
		return
	}
	j.busy, j.status = true, "Joining the bridge…"
	go func() {
		j.outcome <- joinBridge(j.path, inv, func(d string) { j.digits <- d; j.w.Invalidate() })
		j.w.Invalidate()
	}()
}

func (j *joinScreen) layout(gtx layout.Context) {
	submitted := false
	for {
		ev, ok := j.ed.Update(gtx)
		if !ok {
			break
		}
		_, sub := ev.(widget.SubmitEvent)
		submitted = submitted || sub
	}
	if (j.join.Clicked(gtx) || submitted) && !j.busy {
		j.start(j.ed.Text())
	}
	layout.UniformInset(unit.Dp(16)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		gap := layout.Spacer{Height: unit.Dp(12)}.Layout
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(material.H5(j.th, "Join a bridge").Layout),
			layout.Rigid(gap),
			layout.Rigid(material.Editor(j.th, &j.ed, "kith://pair?…").Layout),
			layout.Rigid(gap),
			layout.Rigid(material.Button(j.th, &j.join, "Join").Layout),
			layout.Rigid(gap),
			layout.Rigid(material.Body1(j.th, j.status).Layout),
		)
	})
}

// joinBridge answers inv's pairing as this phone, listed as "android", and keeps the
// bridge in the device file next to path once the trusted device confirms it.
func joinBridge(path string, inv pairing.Invite, digits func(string)) error {
	storage, allowFile, err := setup.ClientStorage(path)
	if err != nil {
		return err
	}
	key, err := keystore.LoadOrCreateDeviceKey(keystore.DeviceStore(storage, "client-device"), allowFile || keyringless)
	if err != nil {
		return fmt.Errorf("this phone's device key: %w", err)
	}
	cert, err := devicekey.Certificate(key)
	if err != nil {
		return fmt.Errorf("this phone's device key: %w", err)
	}
	self, err := devicekey.IDOf(key.Public())
	if err != nil {
		return fmt.Errorf("this phone's device key: %w", err)
	}
	b := daemon.NewBridgeRemote(cert, inv.ID, inv.Addresses)
	defer b.Stop()
	if err = b.Join(context.Background(), inv, self, "android", digits); err != nil {
		return fmt.Errorf("join: %w", err)
	}
	_, err = setup.RememberBridge(config.DevicePath(path), inv)
	return err
}
