//go:build gio

package main

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/EugeneShtoka/kith/internal/config"
)

// From the ? overlay, open asks for a row's keys: they are written to the device file and
// act at once; a clash is refused with its reason and asked again, checked against the file
// as another writer left it; "-" leaves the row there to bind again.
func TestAKeyIsReassignedFromTheHelp(t *testing.T) {
	u, r, frame := desktopUI(t)
	u.devicePath = filepath.Join(t.TempDir(), "device.toml")
	press := func(names ...key.Name) {
		for _, n := range names {
			r.Queue(key.Event{Name: n, State: key.Press})
			frame()
			frame()
			frame()
		}
	}
	frame()
	u.windowKey(t.Context(), "help")
	row := func() helpRow {
		return u.helpRows[slices.IndexFunc(u.helpRows, func(r helpRow) bool { return r.path == "timeline.reply" })]
	}
	u.helping.at = slices.Index(u.helpRows, row())
	answer := func(keys string) {
		t.Helper()
		if u.prompting == nil {
			press(key.NameReturn)
		}
		if u.prompting == nil {
			t.Fatal("open asked nothing")
		}
		u.prompting.field.SetText(keys)
		press(key.NameReturn)
	}
	filed := func() string {
		dev, _, err := config.ReadDevice(u.devicePath)
		if err != nil {
			t.Fatal(err)
		}
		keys, _ := dev.Keys.Binding("timeline.reply")
		return keys
	}

	answer("f8")
	if u.prompting != nil || filed() != "f8" || row().keys != "f8" || !slices.Contains(u.keymap.press("f8", false), "timeline.reply") {
		t.Fatalf("file %q, row %+v, asking %v", filed(), row(), u.prompting != nil)
	}
	meanwhile(t, u, func(d *config.Device) { d.Keys.Bindings["timeline.react"] = "f9" })
	answer("f9")
	if u.prompting == nil || !strings.Contains(u.prompting.note, `"f9" is already bound`) || u.prompting.field.Text() != "f9" || filed() != "f8" {
		t.Fatalf("a clash: asking %v, file %q", u.prompting != nil, filed())
	}
	press("?", "K") // typed, not the overlay's
	if u.helping == nil || u.prompting == nil {
		t.Fatal("typing in the prompt closed a card")
	}
	answer("-")
	if row().keys != "none" || filed() != "-" {
		t.Fatalf("unbound: row %+v, file %q", row(), filed())
	}
	answer("")
	if want, _ := config.DefaultKeys().Binding("timeline.reply"); filed() != want {
		t.Errorf("empty: file %q, want the default %q", filed(), want)
	}
}
