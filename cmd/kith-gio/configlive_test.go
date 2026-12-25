//go:build gio

package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"gioui.org/app"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
)

// A config change reaches the open window: the theme, the device's keys, [display] and
// [composer], the unread counts and the profiles are drawn as the files now say; a device
// file that does not check keeps the window's last settings, the config's still taken.
func TestAConfigChangeIsDrawnWithoutARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle(backendv1connect.NewBackendServiceHandler(backendv1connect.UnimplementedBackendServiceHandler{}))
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: time.Minute}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	devicePath := filepath.Join(t.TempDir(), "device.toml")
	var was config.Device
	was.Keys.FillDefaults()
	start := config.Config{Profiles: []config.Profile{{Name: "Home", Include: []string{"*"}}}}
	u := newUI(new(app.Window), daemon.NewRemote(path), true, themeOf(start, was), was, devicePath)
	u.profiles.names = []string{"Home"}
	if !u.markdown || !u.display.SendsTyping() || u.ghostKeys["right"] != "insert.complete" {
		t.Fatalf("the defaults: markdown %v, send_typing %v, ghost keys %v", u.markdown, u.display.SendsTyping(), u.ghostKeys)
	}

	device := "[composer]\nmarkdown = false\n\n[display]\nsend_typing = false\n\n[keys.insert]\ncomplete = \"alt+right\"\n"
	if err = os.WriteFile(devicePath, []byte(device), 0o600); err != nil {
		t.Fatal(err)
	}
	changed := config.Config{
		Display:  config.Display{Unread: config.UnreadNotifications},
		GUI:      config.GUI{Theme: config.GUITheme{Mode: "light"}},
		Profiles: []config.Profile{{Name: "Home", Include: []string{"*"}}, {Name: "Work", Include: []string{"*"}}},
	}
	u.configChanged(t.Context(), config.Snapshot{Config: changed})

	read, err := config.LoadDevice(devicePath)
	if err != nil {
		t.Fatal(err)
	}
	read.Keys.FillDefaults()
	if u.pal.background != themeOf(changed, read).background || u.th.Bg != u.pal.background {
		t.Errorf("background %v (theme's %v), want the light one", u.pal.background, u.th.Bg)
	}
	if u.markdown || u.display.SendsTyping() {
		t.Errorf("markdown %v, send_typing %v: want the device file's", u.markdown, u.display.SendsTyping())
	}
	if u.ghostKeys["alt+right"] != "insert.complete" || u.ghostKeys["right"] != "" {
		t.Errorf("ghost keys %v: want complete on alt+right only", u.ghostKeys)
	}
	if u.local || !slices.Equal(u.profiles.names, []string{"Home", "Work"}) {
		t.Errorf("local %v, profiles %v", u.local, u.profiles.names)
	}

	// A device file that does not load keeps the settings; the config's theme is still taken.
	if err = os.WriteFile(devicePath, []byte("[display\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	u.configChanged(t.Context(), config.Snapshot{Config: start})
	if u.markdown || u.display.SendsTyping() || u.ghostKeys["alt+right"] != "insert.complete" {
		t.Errorf("markdown %v, send_typing %v, ghost keys %v: want the last settings kept", u.markdown, u.display.SendsTyping(), u.ghostKeys)
	}
	if u.pal.background != themeOf(start, read).background {
		t.Errorf("background %v, want the dark one again", u.pal.background)
	}
}

// themeKithd serves one theme file, dusk, until refuse is set.
type themeKithd struct {
	backendv1connect.UnimplementedBackendServiceHandler
	refuse atomic.Bool
}

func (k *themeKithd) ThemeFiles(context.Context, *connect.Request[v1.ThemeFilesRequest]) (*connect.Response[v1.ThemeFilesResponse], error) {
	if k.refuse.Load() {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("theme bad: base grey"))
	}
	return connect.NewResponse(&v1.ThemeFilesResponse{Themes: []*v1.ThemeFile{
		{Name: "dusk", Base: "dark", Roles: map[string]string{"background": "#1b1d2b"}},
	}}), nil
}

// A config change draws a theme file kithd serves; one kithd refuses to serve leaves
// the files the window drew by.
func TestAConfigChangeDrawsTheThemeFilesKithdServes(t *testing.T) {
	k := &themeKithd{}
	u := kithdUI(t, k)
	u.devicePath = filepath.Join(t.TempDir(), "device.toml")
	dusk := config.Config{GUI: config.GUI{Theme: config.GUITheme{Mode: "dusk"}}, Profiles: []config.Profile{{Name: "Home", Include: []string{"*"}}}}
	want, _ := hexColor("#1b1d2b")
	u.configChanged(t.Context(), config.Snapshot{Config: dusk})
	if u.pal.background != want {
		t.Fatalf("mode dusk draws background %v, want dusk's %v", u.pal.background, want)
	}
	k.refuse.Store(true)
	u.configChanged(t.Context(), config.Snapshot{Config: dusk})
	if u.pal.background != want {
		t.Fatalf("with the files refused, background %v, want dusk's still", u.pal.background)
	}
}
