//go:build gio

package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"gioui.org/widget"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/config"
)

// settingsKithd stands in for kithd's bridge settings: a few settings, the file's revision
// bumped by every write, a write over an older one refused as kithd refuses it. held, when
// set, holds each read until it is closed.
type settingsKithd struct {
	backendv1connect.UnimplementedBackendServiceHandler
	mu     sync.Mutex
	values map[string]*v1.ConfigValue // what the file sets, by path
	rev    int
	writes int
	held   chan struct{}
}

func flagValue(on bool) *v1.ConfigValue {
	return &v1.ConfigValue{Value: &v1.ConfigValue_Flag{Flag: on}}
}
func textValue(t string) *v1.ConfigValue {
	return &v1.ConfigValue{Value: &v1.ConfigValue_Text{Text: t}}
}

func newSettingsKithd() *settingsKithd {
	return &settingsKithd{values: map[string]*v1.ConfigValue{"filters.hide": listOf([]string{"a", "b"})}}
}

// fixtureSettings are the settings kithd lists, made afresh, none set.
func fixtureSettings() []*v1.ConfigSetting {
	least, most := int64(1), int64(50)
	return []*v1.ConfigSetting{
		{Path: "notifications.sound", Group: "notifications", Label: "Sound", Kind: v1.ConfigSettingKind_CONFIG_SETTING_KIND_TOGGLE, Fallback: flagValue(true)},
		{Path: "notifications.max_per_room", Group: "notifications", Label: "At most per room", Kind: v1.ConfigSettingKind_CONFIG_SETTING_KIND_NUMBER, Least: &least, Most: &most, Conflict: true},
		{Path: "display.time_format", Group: "display", Label: "Time", Kind: v1.ConfigSettingKind_CONFIG_SETTING_KIND_CHOICE,
			Choices: []*v1.ConfigChoice{{Value: "24h"}, {Value: "12h"}}, Fallback: textValue("24h"), Doc: "How times are written."},
		{Path: "filters.hide", Group: "filters", Label: "Hide", Kind: v1.ConfigSettingKind_CONFIG_SETTING_KIND_LIST},
		{Path: "advanced.flush", Group: "advanced", Label: "Flush", Kind: v1.ConfigSettingKind_CONFIG_SETTING_KIND_DURATION},
	}
}

// setting is path's setting as the file sets it now; k.mu held.
func (k *settingsKithd) setting(path string) *v1.ConfigSetting {
	for _, s := range fixtureSettings() {
		if s.GetPath() == path {
			s.Value = k.values[path]
			return s
		}
	}
	return nil
}

func (k *settingsKithd) ConfigSettings(ctx context.Context, _ *connect.Request[v1.ConfigSettingsRequest]) (*connect.Response[v1.ConfigSettingsResponse], error) {
	k.mu.Lock()
	out := &v1.ConfigSettingsResponse{Revision: strconv.Itoa(k.rev)}
	for _, s := range fixtureSettings() {
		out.Settings = append(out.Settings, k.setting(s.GetPath()))
	}
	held := k.held
	k.mu.Unlock()
	if held != nil {
		select {
		case <-held:
		case <-ctx.Done():
		}
	}
	return connect.NewResponse(out), nil
}

func (k *settingsKithd) SetConfigSetting(_ context.Context, r *connect.Request[v1.SetConfigSettingRequest]) (*connect.Response[v1.SetConfigSettingResponse], error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.writes++
	if r.Msg.GetBaseRevision() != strconv.Itoa(k.rev) {
		cerr := connect.NewError(connect.CodeAborted, nil)
		cerr.Meta().Set("Mx-Sentinel", "config-moved")
		return nil, cerr
	}
	k.set(r.Msg.GetPath(), r.Msg.GetValue())
	return connect.NewResponse(&v1.SetConfigSettingResponse{Revision: strconv.Itoa(k.rev), Setting: k.setting(r.Msg.GetPath())}), nil
}

// set is a write of path, by the page or (meanwhile) another writer; k.mu held.
func (k *settingsKithd) set(path string, v *v1.ConfigValue) {
	k.rev++
	if v == nil {
		delete(k.values, path)
	} else {
		k.values[path] = v
	}
}

func (k *settingsKithd) meanwhile(path string, v *v1.ConfigValue) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.set(path, v)
}

func (k *settingsKithd) value(path string) *v1.ConfigValue {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.values[path]
}

// bridgeUI is a window on k, the settings page open and the bridge's settings read.
func bridgeUI(t *testing.T, k *settingsKithd) *ui {
	t.Helper()
	u := kithdUI(t, k)
	u.pal = themeOf(config.Config{}, config.Device{})
	u.devicePath = filepath.Join(t.TempDir(), "device.toml")
	if err := os.WriteFile(u.devicePath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	u.openSettings()
	p := u.settings
	u.mu.Unlock()
	u.readBridge(t.Context(), p)
	if p.bridge.read == nil {
		t.Fatal(p.bridge.note)
	}
	return u
}

// setBridge sets path as a row would, and waits until it is set.
func setBridge(t *testing.T, u *ui, path string, v *v1.ConfigValue) {
	t.Helper()
	u.mu.Lock()
	u.changeBridge(t.Context(), path, v)
	p := u.settings
	u.mu.Unlock()
	settled(t, u, "the setting set", func() bool { return !p.busy })
}

// A setting is set over the file as the page read it: another writer's change since, of
// another setting, is kept and the setting set onto it; of the same setting, theirs is
// kept and the page says so; the same change already made is not written again.
func TestABridgeSettingIsSetOverTheFileAsShown(t *testing.T) {
	const path = "display.time_format"
	for _, tc := range []struct {
		label  string
		other  func(k *settingsKithd)
		want   string // the time format kithd holds after
		sound  *v1.ConfigValue
		kept   bool
		writes int
	}{
		{"alone", nil, "12h", nil, false, 1},
		{"another setting meanwhile", func(k *settingsKithd) { k.meanwhile("notifications.sound", flagValue(false)) }, "12h", flagValue(false), false, 2},
		{"the same setting meanwhile", func(k *settingsKithd) { k.meanwhile(path, textValue("24h")) }, "24h", nil, true, 1},
		{"the same change meanwhile", func(k *settingsKithd) { k.meanwhile(path, textValue("12h")) }, "12h", nil, false, 1},
	} {
		t.Run(tc.label, func(t *testing.T) {
			k := newSettingsKithd()
			u := bridgeUI(t, k)
			if tc.other != nil {
				tc.other(k)
			}
			setBridge(t, u, path, textValue("12h"))
			u.mu.Lock()
			defer u.mu.Unlock()
			p := u.settings
			if got := k.value(path).GetText(); got != tc.want || !sameConfig(k.value("notifications.sound"), tc.sound) {
				t.Fatalf("kithd holds %q, sound %v", got, k.value("notifications.sound"))
			}
			if (p.bridge.note != "") != tc.kept || k.writes != tc.writes {
				t.Fatalf("the page says %q after %d writes", p.bridge.note, k.writes)
			}
			if got := configValueAt(p.bridge.read, path).GetText(); got != tc.want {
				t.Fatalf("the page shows %q, kithd holds %q", got, tc.want)
			}
		})
	}
}

// A read begun before a change of the page's own shows the file from before it: it is
// dropped when it answers after the change.
func TestAReadOlderThanAChangeIsDropped(t *testing.T) {
	k := newSettingsKithd()
	u := bridgeUI(t, k)
	p := u.settings
	k.mu.Lock()
	k.held = make(chan struct{})
	k.mu.Unlock()
	read := make(chan struct{})
	go func() {
		u.readBridge(t.Context(), p)
		close(read)
	}()
	settled(t, u, "the read begun", func() bool { return p.bridge.reads == 2 })
	k.mu.Lock()
	held := k.held
	k.held = nil
	k.mu.Unlock()
	setBridge(t, u, "notifications.sound", flagValue(false))
	close(held)
	<-read
	u.mu.Lock()
	defer u.mu.Unlock()
	if got := configValueAt(p.bridge.read, "notifications.sound"); !sameConfig(got, flagValue(false)) {
		t.Fatalf("the page shows sound %v after the older read", got)
	}
}

// What is typed is taken as the setting's kind takes it; an empty entry clears it.
func TestATypedEntryIsTakenByItsKind(t *testing.T) {
	settings := fixtureSettings()
	number, duration, text := settings[1], settings[4], &v1.ConfigSetting{Kind: v1.ConfigSettingKind_CONFIG_SETTING_KIND_TEXT}
	for _, tc := range []struct {
		s       *v1.ConfigSetting
		entry   string
		want    *v1.ConfigValue
		problem string
	}{
		{number, " 7 ", &v1.ConfigValue{Value: &v1.ConfigValue_Number{Number: 7}}, ""},
		{number, "51", nil, "51 is not from 1 to 50"},
		{number, "0", nil, "0 is not from 1 to 50"},
		{number, "seven", nil, "seven is not a whole number"},
		{duration, "1h30m", textValue("1h30m"), ""},
		{duration, "-5s", nil, "-5s is not a length of time: write 90s, 10m or 1h30m"},
		{duration, "soon", nil, "soon is not a length of time: write 90s, 10m or 1h30m"},
		{text, " as typed ", textValue(" as typed "), ""},
		{number, "  ", nil, ""},
	} {
		got, problem := typedConfig(tc.s, tc.entry)
		if !sameConfig(got, tc.want) || problem != tc.problem {
			t.Errorf("%q is %v, %q; want %v, %q", tc.entry, got, problem, tc.want, tc.problem)
		}
	}
	if line := settingLine(number); !strings.Contains(line, conflictNote) || !strings.Contains(line, "from 1 to 50") {
		t.Errorf("a conflicted number's line: %q", line)
	}
	if line := settingLine(settings[0]); line != "" {
		t.Errorf("a toggle with no bounds or conflict: %q", line)
	}
}

// The rows set what they show: a toggle turns, a choice is picked, a list entry is
// removed, Reset clears.
func TestTheBridgeRowsSetTheirSettings(t *testing.T) {
	k := newSettingsKithd()
	u := bridgeUI(t, k)
	drawSettings(t, u)
	p := u.settings
	click := func(what string, btn func() *widget.Clickable) {
		t.Helper()
		u.mu.Lock()
		btn().Click()
		u.mu.Unlock()
		drawSettings(t, u)
		settled(t, u, what, func() bool { return !p.busy })
		drawSettings(t, u)
	}
	row := func(path string) *bridgeRow { return p.bridge.rows[path] }
	click("sound turned", func() *widget.Clickable { return &row("notifications.sound").choices[0] })
	click("12h picked", func() *widget.Clickable { return &row("display.time_format").choices[1] })
	click("a removed", func() *widget.Clickable { return &row("filters.hide").drop[0] })
	click("the time reset", func() *widget.Clickable { return &row("display.time_format").reset })
	for path, want := range map[string]*v1.ConfigValue{
		"notifications.sound": flagValue(false),
		"display.time_format": nil,
		"filters.hide":        listOf([]string{"b"}),
	} {
		if got := k.value(path); !sameConfig(got, want) {
			t.Errorf("%s is %v, want %v", path, got, want)
		}
	}
}

// Two values say the same only when both are unset, or of one kind and equal (a list in
// order).
func TestSameConfigValues(t *testing.T) {
	number := func(n int64) *v1.ConfigValue { return &v1.ConfigValue{Value: &v1.ConfigValue_Number{Number: n}} }
	for _, tc := range []struct {
		a, b *v1.ConfigValue
		same bool
	}{
		{nil, nil, true}, {nil, textValue(""), false}, {flagValue(true), flagValue(true), true},
		{flagValue(true), flagValue(false), false}, {number(1), number(1), true}, {number(1), textValue("1"), false},
		{textValue("a"), textValue("a"), true}, {textValue("a"), textValue("b"), false},
		{listOf([]string{"a", "b"}), listOf([]string{"a", "b"}), true}, {listOf([]string{"a", "b"}), listOf([]string{"b", "a"}), false},
		{listOf(nil), listOf([]string{}), true}, {&v1.ConfigValue{}, &v1.ConfigValue{}, true}, {&v1.ConfigValue{}, textValue(""), false},
	} {
		if sameConfig(tc.a, tc.b) != tc.same || sameConfig(tc.b, tc.a) != tc.same {
			t.Errorf("%v and %v: same %v", tc.a, tc.b, !tc.same)
		}
	}
}

// A doc broken by hand for a terminal reads as paragraphs and list items on a page that
// wraps it: the hand breaks and the column spaces go, a blank line and an item stay.
func TestASettingsDocIsReflowed(t *testing.T) {
	doc := "What a badge counts, and what makes a room unread to a tag's `unread` (every device\n" +
		"alike, since kithd builds the rail):\n\n" +
		"  messages      — what you have not read, from the local cache (default)\n" +
		"  notifications — what your push rules would have notified you about, as the\n" +
		"                  homeserver counts it (a muted room badges nothing)"
	want := "What a badge counts, and what makes a room unread to a tag's `unread` (every device alike, since kithd builds the rail):\n\n" +
		"messages — what you have not read, from the local cache (default)\n" +
		"notifications — what your push rules would have notified you about, as the homeserver counts it (a muted room badges nothing)"
	if got := reflowed(doc); got != want {
		t.Errorf("reflowed:\n%s\nwant:\n%s", got, want)
	}
}
