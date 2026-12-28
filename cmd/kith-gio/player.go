//go:build gio

package main

import (
	"context"
	"fmt"
	"image"
	"os"
	"strconv"
	"sync/atomic"
	"time"

	"gioui.org/app"
	"golang.org/x/exp/shiny/materialdesign/icons"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// The dock's bar.
var (
	playIcon   = mustIcon(icons.AVPlayArrow)
	pauseIcon  = mustIcon(icons.AVPause)
	stopIcon   = mustIcon(icons.AVStop)
	fullIcon   = mustIcon(icons.NavigationFullscreen)
	unfullIcon = mustIcon(icons.NavigationFullscreenExit)
	soundIcon  = mustIcon(icons.AVVolumeUp)
	muteIcon   = mustIcon(icons.AVVolumeOff)
)

// player is one attachment playing: on a desktop in mpv, a video in a child X window of
// the Gio window (mpv --wid), a voice note with no window; on Android in its MediaPlayer,
// a video in a SurfaceView over the Gio view. All of it runs on the frame loop's
// goroutine but the fetch, which only fills file or err under ui.mu, and what
// [keys.player] asks of the engine, on a goroutine of its own (control).
type player struct {
	msg   domain.Message
	file  string // the attachment's bytes, in a private temp file; "" while fetching
	err   error
	win   *child // the video's X window; nil for a voice note, or before the first frame
	at    image.Rectangle
	video bool
	// inRow is a video of the main timeline, which plays in its message's row rather than
	// the dock (a recording: inPlace); full is any video over the whole window, fullscreen.
	inRow, full bool
	bare        bool    // fullscreen, its bar hidden: a tap on the video shows it again
	speed       float64 // what it plays at, as the keys set it
	// paused is whether it stands still, for the bar's button: paused, or played to its
	// end, where the button plays it again.
	paused atomic.Bool
	// pos and length are where it is and how long it is, in seconds, as followPlayer last
	// read them (length 0 till then); seeking is the bar's ball held, away from pos.
	pos, length float64
	seeking     bool
	// size is a video's picture in pixels, as its message says or, where the network does
	// not, as the engine read it; zero till then.
	size image.Point
	// volume is what the dock's slider last sent, 0 to 1 (both engines start at full);
	// muted is the dock's speaker button, which sends 0 and keeps the slider's level.
	volume float64
	muted  bool

	engine // what plays it: mpv (player_mpv.go) or Android's MediaPlayer (player_android.go)
}

// The player keys' speeds, as the desktop's and the TUI's (audio.MinSpeed, MaxSpeed,
// speedStep).
const (
	minSpeed  = 0.25
	maxSpeed  = 4.0
	speedStep = 0.25
)

// speeds is what the dock's speed button steps through, from the slowest again past the last.
var speeds = []float64{0.75, 1, 1.25, 1.5, 2}

// nextSpeed is the dock's speed after s: the first of speeds above it.
func nextSpeed(s float64) float64 {
	for _, f := range speeds {
		if f > s {
			return f
		}
	}
	return speeds[0]
}

// play fetches m's attachment and starts it once the next frame places it.
func (u *ui) play(ctx context.Context, m domain.Message) {
	u.stopLocked()
	video := videoWindow && m.Media.Type == domain.MediaVideo
	p := &player{msg: m, video: video, inRow: video && isMain(m), speed: u.device.Display.Media.Audio.PlaySpeed(), volume: 1}
	if m.Media.Width > 0 && m.Media.Height > 0 {
		p.size = image.Pt(m.Media.Width, m.Media.Height)
	}
	u.player = p
	u.volume.Value = 1
	go func() {
		data, err := u.backend.LoadImage(ctx, m.RoomID, m.ID)
		var file string
		if err == nil {
			file, err = private(data)
		}
		u.mu.Lock()
		p.file, p.err = file, err
		if u.player != p && file != "" {
			_ = os.Remove(file) // stopped while fetching
		}
		u.mu.Unlock()
		u.w.Invalidate()
		if err == nil {
			u.followPlayer(p)
		}
	}()
}

// followPlayer reads where p is until it is no longer the player, for the bar's ball and
// its button.
func (u *ui) followPlayer(p *player) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for range tick.C {
		if !u.readPlayer(p) {
			return
		}
	}
}

// takeAsks does what the shell's controls over p asked: the next speed, or fullscreen
// and back.
func (u *ui) takeAsks(p *player, asks []string) {
	if len(asks) == 0 {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.player != p {
		return
	}
	for _, a := range asks {
		switch a {
		case "speed":
			u.playerKey("player.next_speed")
		case "full":
			u.setFull(p, !p.full)
		}
	}
	u.w.Invalidate()
}

// readPlayer reads where p is once; false when it is no longer the player.
func (u *ui) readPlayer(p *player) bool {
	u.mu.Lock()
	gone, running, before := u.player != p || p.err != nil, p.running(), p.pos
	sizeless := p.video && p.size == image.Point{}
	win := p.win
	u.mu.Unlock()
	if gone || !running {
		return !gone
	}
	if win != nil {
		u.takeAsks(p, win.asks())
	}
	was := p.paused.Load()
	pos, length, err := p.progress()
	if err != nil {
		return true // not open yet
	}
	var size image.Point
	if sizeless {
		size, _ = p.picture() // asked again at the next read
	}
	u.mu.Lock()
	if size.X > 0 && size.Y > 0 {
		p.size = size
	}
	moved := pos != p.pos || length != p.length
	if p.pos == before { // else the ball was let go elsewhere meanwhile: pos is from before that
		p.pos = pos
	}
	p.length = length
	u.mu.Unlock()
	if moved || was != p.paused.Load() {
		u.w.Invalidate()
	}
	return true
}

// private writes data to a file only this user can read, in mediaDir.
func private(data []byte) (string, error) {
	dir, err := mediaDir()
	if err != nil {
		return "", fmt.Errorf("keep the attachment: %w", err)
	}
	f, err := os.CreateTemp(dir, "kith-gio-media-*")
	if err != nil {
		return "", fmt.Errorf("keep the attachment: %w", err)
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("keep the attachment: %w", err)
	}
	return f.Name(), nil
}

// place puts the video's window at r (window pixels) and starts mpv the first time;
// a voice note starts with no window.
func (u *ui) place(r image.Rectangle) {
	p := u.player
	if p == nil || p.file == "" || p.err != nil {
		return
	}
	if !p.video {
		if !p.running() {
			p.err = p.start("--no-video")
		}
		return
	}
	if r.Empty() { // its row scrolled out of sight: the picture goes out of the window too
		if p.win != nil && !p.at.Empty() {
			p.win.move(image.Rectangle{Min: image.Pt(-p.at.Dx()-1, -p.at.Dy()-1), Max: image.Pt(-1, -1)})
			p.at = image.Rectangle{}
		}
		return
	}
	view := u.parentView()
	if view == 0 {
		p.err = fmt.Errorf("no X11 window to play in (Wayland needs a subsurface)")
		return
	}
	if p.win == nil {
		p.win, p.err = openChild(view, r)
		if p.err != nil {
			return
		}
		p.at = r
		p.err = p.start("--wid=" + strconv.FormatUint(p.win.id(), 10))
		p.win.overlay(overlayOf(p))
		return
	}
	if r != p.at {
		p.win.move(r)
		p.at = r
	}
}

// playerKey is a [keys.player] action while something plays, as the desktop's: false
// when nothing does, so the key does what it does elsewhere. What it asks is in mpv's
// words, which control on Android reads too.
func (u *ui) playerKey(path string) bool {
	p := u.player
	if p == nil {
		return false
	}
	if path == "player.stop" {
		u.stopLocked()
		return true
	}
	if !p.running() {
		return false // fetching, or it could not start
	}
	audio := u.device.Display.Media.Audio
	speed := func(f float64) [][]any {
		p.speed = min(max(f, minSpeed), maxSpeed)
		return [][]any{{"set_property", "speed", p.speed}}
	}
	var asked [][]any
	switch path {
	case "player.play_pause":
		asked = nil // decided on mpv's answer (control)
	case "player.back", "player.forward":
		step := audio.SkipStep().Seconds()
		if path == "player.back" {
			step = -step
		}
		asked = [][]any{{"seek", step, "relative"}}
	case "player.slower":
		asked = speed(p.speed - speedStep)
	case "player.faster":
		asked = speed(p.speed + speedStep)
	case "player.normal_speed":
		asked = speed(audio.PlaySpeed())
	case "player.next_speed": // the dock's speed button
		asked = speed(nextSpeed(p.speed))
	default:
		return false
	}
	u.tell(p, asked)
	return true
}

// tell sends the player what is asked, off the frame loop.
func (u *ui) tell(p *player, asked [][]any) {
	go func() {
		if err := p.control(asked); err != nil {
			u.say("The player did not take it: " + err.Error())
		}
		u.w.Invalidate() // the dock's button shows what play/pause left
	}()
}

// setVolume sends the player v (0 to 1), or 0 while muted, once dragging the slider
// ends, unless it plays at that already. mpv's volume is 0 to 100.
func (u *ui) setVolume(p *player, v float64, dragging bool) {
	if p.muted {
		v = 0
	}
	if dragging || v == p.volume || !p.running() {
		return
	}
	p.volume = v
	u.tell(p, [][]any{{"set_property", "volume", v * 100}})
}

// seekBar keeps the bar's ball where p is, and once a drag of it (changed) ends, moves p
// to it.
func (u *ui) seekBar(p *player, changed, dragging bool) {
	p.seeking = (p.seeking || changed) && p.length > 0
	switch {
	case p.seeking && dragging:
	case p.seeking:
		p.seeking = false
		p.pos = float64(u.position.Value) * p.length
		u.tell(p, [][]any{{"seek", p.pos, "absolute"}})
	case p.length > 0:
		u.position.Value = float32(min(1, p.pos/p.length))
	default:
		u.position.Value = 0
	}
}

// setFull puts p's video over the whole window and the window fullscreen, or back; a phone
// turns to the way the video is, its own rotation off or not, and back.
func (u *ui) setFull(p *player, full bool) {
	p.full, p.bare = full, false
	if p.win != nil {
		p.win.overlay(overlayOf(p))
	}
	if full {
		u.w.Option(app.Fullscreen.Option(), turnFor(p.size).Option())
	} else {
		u.w.Option(app.Windowed.Option(), app.AnyOrientation.Option())
	}
}

// The shell's controls over a video's picture (overlay): none (the dock's bar has them),
// small in its row, or fullscreen.
const (
	overlayNone = iota
	overlayRow
	overlayFull
)

// overlayOf is which of the shell's controls p's picture has.
func overlayOf(p *player) int {
	switch {
	case p.full:
		return overlayFull
	case p.inRow:
		return overlayRow
	default:
		return overlayNone
	}
}

// insets is what the window keeps clear of a phone's system bars: nothing in fullscreen,
// where Android hides them but still counts their room.
func (u *ui) insets(in app.Insets) app.Insets {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.player != nil && u.player.full {
		return app.Insets{}
	}
	return in
}

// turnFor is how a phone is held to watch a picture of size.
func turnFor(size image.Point) app.Orientation {
	switch {
	case size.X > size.Y:
		return app.LandscapeOrientation
	case size.X < size.Y:
		return app.PortraitOrientation
	default:
		return app.AnyOrientation // square, or not known
	}
}

// within is the largest box in size's proportions in the middle of area, all of it while
// they are not known.
func within(size image.Point, area image.Rectangle) image.Rectangle {
	if size.X <= 0 || size.Y <= 0 {
		return area
	}
	w, h := area.Dx(), area.Dx()*size.Y/size.X
	if h > area.Dy() {
		w, h = area.Dy()*size.X/size.Y, area.Dy()
	}
	at := area.Min.Add(image.Pt((area.Dx()-w)/2, (area.Dy()-h)/2))
	return image.Rectangle{Min: at, Max: at.Add(image.Pt(w, h))}
}

// leaveFull takes Esc out of fullscreen, ahead of what it does elsewhere.
func (u *ui) leaveFull(name string) bool {
	p := u.player
	if p == nil || !p.full || name != "esc" {
		return false
	}
	u.setFull(p, false)
	return true
}

// inPlace is whether p's controls are in its message's row: a video of the main timeline's,
// and a recording's while the timeline or thread it is in is shown. Else they are in the
// dock, so what plays can always be stopped.
func (u *ui) inPlace(p *player) bool {
	t := &u.timeline
	switch {
	case p.video:
		return p.inRow
	case isMain(p.msg):
		return t.thread == "" || !u.narrow // a phone shows the thread alone
	default:
		return t.thread == p.msg.ThreadRoot
	}
}

// videoBox is where the playing video's row drew its box last, in the list's
// coordinates, from the rows the list drew; empty when id's row was not drawn or its box
// is not wholly inside view (scrolled past, or under the timeline's edge).
func (t *timeline) videoBox(id domain.EventID, heights map[int]int, view image.Rectangle) image.Rectangle {
	pos := t.list.Position
	y := -pos.Offset
	for k := pos.First; k < pos.First+pos.Count && k < len(t.shown); k++ {
		if t.msgs[t.shown[k]].ID != id {
			y += heights[k]
			continue
		}
		st := t.state[id]
		if st == nil || st.videoSize == (image.Point{}) {
			break
		}
		at := st.videoAt.Add(image.Pt(0, y))
		if r := (image.Rectangle{Min: at, Max: at.Add(st.videoSize)}); r.In(view) {
			return r
		}
		break
	}
	return image.Rectangle{}
}

// speedLabel is the dock's speed button: how fast it plays.
func speedLabel(s float64) string { return strconv.FormatFloat(s, 'f', -1, 64) + "×" }

// stopLocked ends the player, its window and its file.
func (u *ui) stopLocked() {
	p := u.player
	if p == nil {
		return
	}
	u.player = nil
	if p.full {
		u.setFull(p, false)
	}
	p.end()
	if p.win != nil {
		p.win.close()
	}
	if p.file != "" {
		_ = os.Remove(p.file)
	}
}
