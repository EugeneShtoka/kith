//go:build gio

package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
)

// The zoom steps through the browser's steps, held at the ends, and ctrl+0 sets it back;
// only ctrl's chords move it.
func TestZoomKeysStepTheZoom(t *testing.T) {
	for _, tc := range []struct {
		name key.Name
		mods key.Modifiers
		how  string
	}{
		{"=", key.ModCtrl, "in"}, {"+", key.ModCtrl | key.ModShift, "in"}, {"-", key.ModCtrl, "out"},
		{"0", key.ModCtrl, "reset"}, {"=", 0, ""}, {"0", key.ModAlt, ""}, {"K", key.ModCtrl, ""},
	} {
		if got := zoomKey(keyName(key.Event{Name: tc.name, Modifiers: tc.mods})); got != tc.how {
			t.Errorf("%q with %v zooms %q, want %q", tc.name, tc.mods, got, tc.how)
		}
	}
	for _, tc := range []struct {
		from float32
		how  string
		want float32
	}{
		{1, "in", 1.1}, {1, "out", 0.9}, {2, "in", 2}, {0.5, "out", 0.5}, {1.75, "reset", 1}, {1.3, "in", 1.1},
	} {
		if got := zoomed(tc.from, tc.how); got != tc.want {
			t.Errorf("%v zoomed %s is %v, want %v", tc.from, tc.how, got, tc.want)
		}
	}
}

// The scale draws everything at the zoom and text at its size besides; an unknown value
// in the file is the default.
func TestTheScaleDrawsAndIsKept(t *testing.T) {
	gtx := windowScale{Zoom: 1.5, FontSize: 18}.apply(layout.Context{Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2}})
	if gtx.Metric.PxPerDp != 3 || gtx.Metric.PxPerSp != 2*1.5*18/15 {
		t.Fatalf("drawn at %+v", gtx.Metric)
	}
	if got := (windowScale{Zoom: 3, FontSize: 19}).valid(); got != defaultScale {
		t.Fatalf("an unknown scale is %+v", got)
	}

	path := filepath.Join(t.TempDir(), "kith-gio", "scale.json")
	if got := loadScale(path).get(); got != defaultScale {
		t.Fatalf("no file is %+v", got)
	}
	u := settingsUI(t, "")
	u.scale = loadScale(path)
	var r input.Router
	gtx = layout.Context{Ops: new(op.Ops), Source: r.Source()}
	for _, typing := range []bool{false, true, true} {
		u.press(t.Context(), gtx, "ctrl+=", typing)
	}
	drawSettings(t, u)
	u.mu.Lock()
	u.settings.sizes[0].Click()
	u.settings.widths[slices.Index(roomListWidths[:], 225)].Click()
	u.settings.iconsOnly.Click()
	u.mu.Unlock()
	drawSettings(t, u)
	want := windowScale{Zoom: 1.5, FontSize: 12, RoomList: 225, SpaceIcons: true}
	if got := u.scale.get(); got != want {
		t.Fatalf("the window's scale is %+v, want %+v", got, want)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		u.scale.mu.Lock()
		writing := u.scale.writing
		u.scale.mu.Unlock()
		if !writing {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("the scale is still being written")
		}
	}
	if got := loadScale(path).get(); got != want {
		t.Fatalf("the file holds %+v, want %+v", got, want)
	}
	for _, text := range []string{"{not json", `{"zoom": 3, "fontSize": 19, "roomList": 7}`} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := loadScale(path).get(); got != defaultScale {
			t.Fatalf("a file of %s is %+v", text, got)
		}
	}
}
