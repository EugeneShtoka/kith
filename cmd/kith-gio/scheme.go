//go:build gio

package main

import (
	"context"
	"log"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
)

// The system's color scheme, which [gui.theme] mode "system" follows, as the desktop's
// does (Electron reads the same): the desktop portal's org.freedesktop.appearance
// color-scheme, read at start and followed as it changes (SettingChanged). 1 is dark;
// 0 (no preference) and 2 are light, as Electron takes them; no portal at all leaves the
// window dark, as it was.

const (
	portalName   = "org.freedesktop.portal.Desktop"
	portalPath   = dbus.ObjectPath("/org/freedesktop/portal/desktop")
	portalIface  = "org.freedesktop.portal.Settings"
	appearance   = "org.freedesktop.appearance"
	colorScheme  = "color-scheme"
	portalAnswer = 2 * time.Second // a portal that does not answer by then is none
)

// schemeOf is the scheme a portal's color-scheme value says (a uint32, in as many
// variants as the portal wraps it).
func schemeOf(v dbus.Variant) scheme {
	for {
		inner, ok := v.Value().(dbus.Variant)
		if !ok {
			break
		}
		v = inner
	}
	n, ok := v.Value().(uint32)
	switch {
	case !ok:
		return schemeUnknown
	case n == 1:
		return schemeDark
	}
	return schemeLight
}

// changedScheme is the scheme a portal signal says, if it is color-scheme's change.
func changedScheme(sig *dbus.Signal) (scheme, bool) {
	if sig == nil || sig.Name != portalIface+".SettingChanged" || len(sig.Body) != 3 {
		return schemeUnknown, false
	}
	ns, _ := sig.Body[0].(string)
	key, _ := sig.Body[1].(string)
	v, ok := sig.Body[2].(dbus.Variant)
	if ns != appearance || key != colorScheme || !ok {
		return schemeUnknown, false
	}
	return schemeOf(v), true
}

// followPortal reads the desktop portal's scheme, and sends each change of it until ctx
// ends; no session bus or portal is schemeUnknown and no changes (a nil channel).
func followPortal(ctx context.Context) (scheme, <-chan scheme) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		log.Printf("color scheme: %v (\"system\" mode drawn dark)", err)
		return schemeUnknown, nil
	}
	asked, cancel := context.WithTimeout(ctx, portalAnswer)
	defer cancel()
	first := schemeUnknown
	var v dbus.Variant
	if err := conn.Object(portalName, portalPath).CallWithContext(asked, portalIface+".Read", 0, appearance, colorScheme).Store(&v); err == nil {
		first = schemeOf(v)
	}
	if err := conn.AddMatchSignal(dbus.WithMatchObjectPath(portalPath), dbus.WithMatchInterface(portalIface), dbus.WithMatchMember("SettingChanged")); err != nil {
		_ = conn.Close()
		return first, nil
	}
	signals := make(chan *dbus.Signal, 8)
	conn.Signal(signals)
	changes := make(chan scheme)
	go func() {
		defer func() { _ = conn.Close() }()
		for {
			select {
			case <-ctx.Done():
				return
			case sig := <-signals:
				if s, ok := changedScheme(sig); ok {
					select {
					case changes <- s:
					case <-ctx.Done():
						return
					}
				}
			}
		}
	}()
	return first, changes
}

// useScheme draws by the system's scheme s from now on.
func (u *ui) useScheme(s scheme) {
	u.mu.Lock()
	if u.pal.scheme != s {
		u.useSettings(themeFrom(u.pal.shared, u.pal.own, u.pal.themes, s), u.device)
	}
	u.mu.Unlock()
	u.w.Invalidate()
}

// schemeFor is the system's scheme now; each change of it is drawn by the ui shown then,
// until ctx ends.
func schemeFor(ctx context.Context, shown *atomic.Pointer[ui]) scheme {
	first, schemes := followScheme(ctx)
	if schemes != nil {
		go func() {
			for s := range schemes {
				if u := shown.Load(); u != nil {
					u.useScheme(s)
				}
			}
		}()
	}
	return first
}
