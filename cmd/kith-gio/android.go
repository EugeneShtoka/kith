//go:build gio && android

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync/atomic"

	emoji "eliasnaur.com/font/noto/emoji/color"
	"eliasnaur.com/font/roboto/robotobold"
	"gioui.org/app"
	"gioui.org/font"
	"gioui.org/font/opentype"
	"gioui.org/io/event"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"gioui.org/x/explorer"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/devicekey"
	"github.com/EugeneShtoka/kith/internal/filedialog"
	"github.com/EugeneShtoka/kith/internal/pairing"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// faces names Android's own fonts: the theme's shaper holds only system fonts, and go-text
// knows neither Roboto nor a Hebrew font, so sans-serif alone is Noto Sans CJK, which
// lacks і є ґ and Hebrew, and a rune its families lack is tofu, not a fallback. Noto Sans
// Symbols is the only one with the reply arrow ↳ and the drop button's ✕. Android 15's
// own emoji font is COLRv1 outlines, which Gio draws as blank space, so the app's own
// bitmap one (ownFonts) comes before it.
const faces = "Roboto, Noto Sans Hebrew, Noto Sans Symbols, sans-serif, kith emoji, emoji"

// ownFonts is the bitmap Noto Color Emoji Gio's module carries (Emoji 15.0), as "kith
// emoji", not the name of the phone's own; and Roboto Bold, since the phone's Roboto is
// one variable font Gio draws at its default weight only, so bold text (a badge's count,
// an unread room) would draw regular.
// shortcut: emoji newer than 15.0 are blank; draw COLRv1, or a newer bitmap font, then.
func ownFonts() []font.FontFace {
	var out []font.FontFace
	if bold, err := opentype.Parse(robotobold.TTF); err != nil {
		log.Printf("the bold font: %v", err)
	} else {
		out = append(out, font.FontFace{Font: font.Font{Typeface: "Roboto", Weight: font.Bold}, Face: bold})
	}
	ff, err := opentype.ParseCollection(emoji.TTF)
	if err != nil {
		log.Printf("the emoji font: %v", err)
		return out
	}
	for i := range ff {
		ff[i].Font.Typeface = "kith emoji"
	}
	return append(out, ff...)
}

// picksFiles: Android has no XDG portal to choose a file through, so Settings leaves out
// Import a chat.
// shortcut: no chat import on the phone; offer it once the Kotlin frame has a file picker.
const picksFiles = false

// ruleChannels: Android sounds a notification by its channel, not a file the app plays,
// so each named rule posts on a channel of its own, which Settings opens.
const ruleChannels = true

// takeView reads the phone's night mode again with each view Android hands over: a
// switch of it rebuilds the activity, and the view with it.
func (u *ui) takeView(e event.Event) {
	keepView(e)
	pickerSees(u.w, e)
	if _, ok := e.(app.AndroidViewEvent); ok {
		u.useScheme(phoneScheme())
	}
}

// docPicker is Android's document picker for the one window, made on its first event.
var docPicker atomic.Pointer[explorer.Explorer]

// pickerSees hands the picker each of w's events: it opens over the view Android hands
// over, which may come while the join screen shows.
func pickerSees(w *app.Window, e event.Event) {
	if docPicker.Load() == nil {
		docPicker.Store(explorer.NewExplorer(w))
	}
	docPicker.Load().ListenEvents(e)
}

// saveFile has Android's document picker make a file, offering name, and writes data
// into it; it returns the name offered.
func saveFile(_ context.Context, name string, data []byte) (string, error) {
	w, err := docPicker.Load().CreateFile(name)
	if errors.Is(err, explorer.ErrUserDecline) {
		return "", filedialog.ErrCanceled
	}
	if err != nil {
		return "", fmt.Errorf("the phone's file picker: %w", err)
	}
	if _, err = w.Write(data); err != nil {
		_ = w.Close()
		return "", fmt.Errorf("writing %s: %w", name, err)
	}
	if err = w.Close(); err != nil {
		return "", fmt.Errorf("writing %s: %w", name, err)
	}
	return name, nil
}

// chooseFile asks Android's document picker for a file and copies it under the app's
// cache, by its own name: the picker hands over a content:// stream, not a path.
// shortcut: copies stay until Android clears the app's cache; an unsent one is sent
// again from its copy.
func chooseFile(context.Context, string) (string, error) {
	r, err := docPicker.Load().ChooseFile()
	if errors.Is(err, explorer.ErrUserDecline) {
		return "", filedialog.ErrCanceled
	}
	if err != nil {
		return "", fmt.Errorf("the phone's file picker: %w", err)
	}
	defer func() { _ = r.Close() }() // read only
	name := "file"
	if f, ok := r.(*explorer.File); ok {
		if base := filepath.Base(f.Name()); base != "." && base != ".." && base != "/" {
			name = base // the providing app names it: no folder of its own
		}
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("no cache directory: %w", err)
	}
	parent := filepath.Join(cache, "kith", "picked")
	if err = os.MkdirAll(parent, 0o700); err != nil {
		return "", fmt.Errorf("keeping the file: %w", err)
	}
	dir, err := os.MkdirTemp(parent, "") // two picks of one name each keep theirs
	if err != nil {
		return "", fmt.Errorf("keeping the file: %w", err)
	}
	path := filepath.Join(dir, name)
	out, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fmt.Errorf("keeping the file: %w", err)
	}
	_, err = io.Copy(out, r)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("keeping the file: %w", err)
	}
	return path, nil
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
		ev := w.Event()
		keepView(ev)
		pickerSees(w, ev)
		switch e := ev.(type) {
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
	key, err := clientKey(storage, allowFile)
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
