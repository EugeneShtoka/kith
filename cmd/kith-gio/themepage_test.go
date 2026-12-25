//go:build gio

package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"gioui.org/app"
	"gioui.org/widget/material"
	"github.com/godbus/dbus/v5"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/config"
)

// configKithd stands in for kithd's config: the bridge's config.toml as its text, its
// revision bumped by every write, a write over an older one refused as kithd refuses it.
type configKithd struct {
	backendv1connect.UnimplementedBackendServiceHandler
	mu     sync.Mutex
	cfg    config.Config
	rev    int
	writes int
}

func (k *configKithd) GetConfig(context.Context, *connect.Request[v1.GetConfigRequest]) (*connect.Response[v1.GetConfigResponse], error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return connect.NewResponse(&v1.GetConfigResponse{Config: config.Encode(k.cfg), Revision: strconv.Itoa(k.rev)}), nil
}

func (k *configKithd) UpdateConfig(_ context.Context, r *connect.Request[v1.UpdateConfigRequest]) (*connect.Response[v1.UpdateConfigResponse], error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.writes++
	if r.Msg.GetBaseRevision() != strconv.Itoa(k.rev) {
		cerr := connect.NewError(connect.CodeAborted, nil)
		cerr.Meta().Set("Mx-Sentinel", "config-moved")
		return nil, cerr
	}
	cfg, err := config.Decode(r.Msg.GetConfig())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	k.cfg, k.rev = cfg, k.rev+1
	return connect.NewResponse(&v1.UpdateConfigResponse{Revision: strconv.Itoa(k.rev)}), nil
}

func (k *configKithd) Accounts(context.Context, *connect.Request[v1.AccountsRequest]) (*connect.Response[v1.AccountsResponse], error) {
	return connect.NewResponse(&v1.AccountsResponse{}), nil
}

// setShared is another writer's change of every device's theme.
func (k *configKithd) setShared(key, value string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.cfg.GUI.Theme.Set(key, value)
	k.rev++
}

func (k *configKithd) shared(key string) string {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, _ := k.cfg.GUI.Theme.Get(key)
	return v
}

// themeUI is a window on k whose device file holds device, the settings page open and its
// theme read.
func themeUI(t *testing.T, k *configKithd, device string) *ui {
	t.Helper()
	u := kithdUI(t, k)
	u.pal = themeOf(config.Config{}, config.Device{})
	u.devicePath = filepath.Join(t.TempDir(), "device.toml")
	if err := os.WriteFile(u.devicePath, []byte(device), 0o600); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	u.openSettings()
	p := u.settings
	u.mu.Unlock()
	u.readTheme(t.Context(), p)
	if !p.theme.sharedRead {
		t.Fatal(p.themeNote)
	}
	return u
}

// own is this device's value of key, as its file holds it now.
func own(t *testing.T, u *ui, key string) string {
	t.Helper()
	v, _ := onFile(t, u).GUI.Theme.Get(key)
	return v
}

// changeColor writes key = now as the row would, and waits until it is written.
func changeColor(t *testing.T, u *ui, key string, ownFile bool, now string) {
	t.Helper()
	u.mu.Lock()
	u.changeTheme(t.Context(), key, ownFile, now)
	p := u.settings
	u.mu.Unlock()
	settled(t, u, "the theme written", func() bool { return !p.busy })
}

// A color is written to its file over that file as the page read it: another writer's
// change there since, of another key, is kept and the color written onto it; of the same
// key, theirs is kept and the page says so. The window draws by what is written.
func TestAThemeColorIsWrittenToItsFileAndKeepsAnotherWriters(t *testing.T) {
	const key = "dark.accent"
	for _, tc := range []struct {
		label   string
		ownFile bool
		other   func(t *testing.T, k *configKithd, u *ui)
		accent  string // what the file written holds after
		text    string // dark.text in that file after
		kept    bool
	}{
		{"every device's, alone", false, nil, "#112233", "", false},
		{"every device's, another key meanwhile", false, func(_ *testing.T, k *configKithd, _ *ui) { k.setShared("dark.text", "#eeeeee") }, "#112233", "#eeeeee", false},
		{"every device's, the same key meanwhile", false, func(_ *testing.T, k *configKithd, _ *ui) { k.setShared(key, "#445566") }, "#445566", "", true},
		{"every device's, this device's file meanwhile", false, func(t *testing.T, _ *configKithd, u *ui) {
			meanwhile(t, u, func(d *config.Device) { d.GUI.Theme.Set("dark.text", "#eeeeee") })
		}, "#112233", "", false},
		{"this device's, alone", true, nil, "#112233", "", false},
		{"this device's, another key meanwhile", true, func(t *testing.T, _ *configKithd, u *ui) {
			meanwhile(t, u, func(d *config.Device) { d.GUI.Theme.Set("dark.text", "#eeeeee") })
		}, "#112233", "#eeeeee", false},
		{"this device's, the same key meanwhile", true, func(t *testing.T, _ *configKithd, u *ui) {
			meanwhile(t, u, func(d *config.Device) { d.GUI.Theme.Set(key, "#445566") })
		}, "#445566", "", true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			k := &configKithd{}
			u := themeUI(t, k, "")
			if tc.other != nil {
				tc.other(t, k, u)
			}
			changeColor(t, u, key, tc.ownFile, "#112233")
			accent, text := k.shared(key), k.shared("dark.text")
			if tc.ownFile {
				accent, text = own(t, u, key), own(t, u, "dark.text")
			}
			u.mu.Lock()
			defer u.mu.Unlock()
			note := u.settings.themeNote
			if accent != tc.accent || text != tc.text || (note != "") != tc.kept {
				t.Fatalf("the file holds accent %q text %q; the page says %q", accent, text, note)
			}
			if want, _ := hexColor(tc.accent); u.pal.accent != want {
				t.Fatalf("the window draws accent %v, want %s", u.pal.accent, tc.accent)
			}
		})
	}
}

// "only this device" on keeps the value drawn in this device's file, over every device's;
// off takes it out. A value that is no color is refused before anything is written.
func TestOnlyThisDeviceAndAColorRefused(t *testing.T) {
	k := &configKithd{}
	k.setShared("light.accent", "#123456")
	u := themeUI(t, k, "")
	changeColor(t, u, "light.accent", true, "#123456")
	if got := own(t, u, "light.accent"); got != "#123456" {
		t.Fatalf("this device's light.accent %q", got)
	}
	changeColor(t, u, "light.accent", true, "")
	if got := own(t, u, "light.accent"); got != "" || k.shared("light.accent") != "#123456" {
		t.Fatalf("off: this device's %q, every device's %q", got, k.shared("light.accent"))
	}
	writes := k.writes
	u.mu.Lock()
	u.changeTheme(t.Context(), "light.accent", false, "blue")
	note, busy := u.settings.themeNote, u.settings.busy
	u.mu.Unlock()
	if note == "" || busy || k.writes != writes {
		t.Fatalf("%q was taken (note %q, busy %v, writes %d)", "blue", note, busy, k.writes-writes)
	}
}

// The system's scheme decides "system" mode, and only it: the portal's value in any
// wrapping, its change signal and nothing else, and the palette drawn again on a change.
func TestTheSystemsSchemeDrawsSystemMode(t *testing.T) {
	for _, tc := range []struct {
		v    any
		want scheme
	}{
		{uint32(1), schemeDark}, {uint32(0), schemeLight}, {uint32(2), schemeLight},
		{dbus.MakeVariant(uint32(1)), schemeDark}, {"dark", schemeUnknown},
	} {
		if got := schemeOf(dbus.MakeVariant(tc.v)); got != tc.want {
			t.Errorf("schemeOf(%v) = %v, want %v", tc.v, got, tc.want)
		}
	}
	signal := func(ns, key string) *dbus.Signal {
		return &dbus.Signal{Name: portalIface + ".SettingChanged", Body: []any{ns, key, dbus.MakeVariant(uint32(2))}}
	}
	if s, ok := changedScheme(signal(appearance, colorScheme)); !ok || s != schemeLight {
		t.Errorf("color-scheme's change: %v %v", s, ok)
	}
	if _, ok := changedScheme(signal(appearance, "accent-color")); ok {
		t.Error("another setting's change taken for the scheme")
	}

	light, _ := hexColor(builtIn["light"]["background"])
	dark, _ := hexColor(builtIn["dark"]["background"])
	u := &ui{w: new(app.Window), th: material.NewTheme(), pal: themeOf(config.Config{}, config.Device{})}
	if u.pal.background != dark {
		t.Fatal("system mode with no portal is not dark")
	}
	u.useScheme(schemeLight)
	if u.pal.background != light || u.th.Bg != light {
		t.Fatal("system mode did not follow a light scheme")
	}
	var dev config.Device
	dev.GUI.Theme.Set("mode", "dark")
	if p := themeFrom(config.GUITheme{}, dev.GUI.Theme, nil, schemeLight); p.background != dark {
		t.Fatal("dark mode followed the system's scheme")
	}
}
