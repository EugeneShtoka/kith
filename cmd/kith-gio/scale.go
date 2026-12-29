//go:build gio

package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"gioui.org/unit"
)

// The window's scale, as the desktop's (main/scale.ts): its zoom (ctrl+= / ctrl+- /
// ctrl+0) and its text size. Only the window has them (decision 5), so it keeps them in
// a file of its own, scale.json in kith-gio's folder of the user's config, not in
// device.toml. The zoom scales everything drawn; the text size, text alone, 15 px as the
// window draws it without one. How its columns are laid out is kept there too.

// windowScale is scale.json.
type windowScale struct {
	Zoom     float32 `json:"zoom"`
	FontSize int     `json:"fontSize"`
	RoomList int     `json:"roomList"` // the room list's width, dp
	// SpaceIcons draws the spaces beside the room list as their icons alone.
	SpaceIcons bool `json:"spaceIcons"`
	// SpacesHidden and RoomsHidden fold those columns away.
	SpacesHidden bool `json:"spacesHidden"`
	RoomsHidden  bool `json:"roomsHidden"`
}

// zooms are the steps ctrl+= and ctrl+- move through, as a browser's.
var zooms = []float32{0.5, 0.67, 0.75, 0.8, 0.9, 1, 1.1, 1.25, 1.5, 1.75, 2}

// fontSizes are the text sizes the settings page offers, in px, as the desktop's.
var fontSizes = [...]int{12, 13, 14, 15, 16, 17, 18, 20}

// roomListWidths are the room list's widths the settings page offers, in dp.
var roomListWidths = [...]int{180, 200, 225, 250, 275, 300, 350, 400, 450}

var defaultScale = windowScale{Zoom: 1, FontSize: 15, RoomList: 300}

// valid is s with each value the window does not offer its default.
func (s windowScale) valid() windowScale {
	if !slices.Contains(zooms, s.Zoom) {
		s.Zoom = defaultScale.Zoom
	}
	if !slices.Contains(fontSizes[:], s.FontSize) {
		s.FontSize = defaultScale.FontSize
	}
	if !slices.Contains(roomListWidths[:], s.RoomList) {
		s.RoomList = defaultScale.RoomList
	}
	return s
}

// apply is gtx drawn at the scale.
func (s windowScale) apply(gtx C) C {
	s = s.valid()
	gtx.Metric.PxPerDp *= s.Zoom
	gtx.Metric.PxPerSp *= s.Zoom * float32(s.FontSize) / float32(defaultScale.FontSize)
	return gtx
}

// columns are the widths of the spaces' column and the room list.
func (s windowScale) columns() (spaces, rooms unit.Dp) {
	spaces = railWidth
	if s.SpaceIcons {
		spaces = railIconsWidth
	}
	return spaces, unit.Dp(s.valid().RoomList)
}

// zoomKey is what a key (as keyName names it) does to the zoom: "in", "out", "reset",
// or nothing ("").
func zoomKey(name string) string {
	rest, ok := strings.CutPrefix(name, "ctrl+")
	if !ok {
		return ""
	}
	switch strings.TrimPrefix(rest, "shift+") {
	case "=", "+":
		return "in"
	case "-", "_":
		return "out"
	case "0":
		return "reset"
	}
	return ""
}

// zoomed is the zoom after a zoom key: the next step in or out, held at the ends.
func zoomed(zoom float32, how string) float32 {
	if how == "reset" {
		return defaultScale.Zoom
	}
	at := slices.Index(zooms, zoom)
	if at < 0 {
		at = slices.Index(zooms, defaultScale.Zoom)
	}
	if how == "in" {
		at++
	} else {
		at--
	}
	return zooms[max(0, min(len(zooms)-1, at))]
}

// scaleStore is scale.json, shared by every profile's ui: read once at start, each
// change written whole (to a file beside it, then renamed over it) by one writer at a
// time, which writes the scale as it is until no change is left unwritten, so the last
// change is what is left.
type scaleStore struct {
	path    string // "" keeps it in memory only
	mu      sync.Mutex
	now     windowScale
	dirty   bool // now is not yet written
	writing bool // a writer runs
}

// scalePath is where the window keeps its scale; "" where the user has no config folder.
func scalePath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "kith-gio", "scale.json")
}

// loadScale reads the store at path; one missing or unreadable is the defaults.
func loadScale(path string) *scaleStore {
	st := &scaleStore{path: path, now: defaultScale}
	if data, err := os.ReadFile(filepath.Clean(path)); err == nil {
		var s windowScale
		if json.Unmarshal(data, &s) == nil {
			st.now = s.valid()
		}
	}
	return st
}

// get is the scale now; a nil store is the defaults.
func (st *scaleStore) get() windowScale {
	if st == nil {
		return defaultScale
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.now
}

// set changes the scale now and writes it behind.
func (st *scaleStore) set(change func(*windowScale)) {
	if st == nil {
		return
	}
	st.mu.Lock()
	change(&st.now)
	st.now = st.now.valid()
	st.dirty = st.path != ""
	start := st.dirty && !st.writing
	st.writing = st.writing || start
	st.mu.Unlock()
	if start {
		go st.flush()
	}
}

// flush writes the scale until no change is left unwritten.
func (st *scaleStore) flush() {
	for {
		st.mu.Lock()
		if !st.dirty {
			st.writing = false
			st.mu.Unlock()
			return
		}
		s := st.now
		st.dirty = false
		st.mu.Unlock()
		if err := st.write(s); err != nil {
			log.Printf("the window's scale: %v", err)
		}
	}
}

// write puts s in the file whole: beside it first, then renamed over it.
func (st *scaleStore) write(s windowScale) error {
	data, err := json.Marshal(s)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(st.path), 0o700)
	}
	part := st.path + ".part"
	if err == nil {
		err = os.WriteFile(part, append(data, '\n'), 0o600)
	}
	if err == nil {
		err = os.Rename(part, st.path)
	}
	if err != nil {
		return fmt.Errorf("writing %s: %w", st.path, err)
	}
	return nil
}
