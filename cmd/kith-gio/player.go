//go:build gio

package main

import (
	"context"
	"fmt"
	"image"
	"os"
	"strconv"
	"sync/atomic"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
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
	speed float64 // what it plays at, as the keys set it
	// paused is what the last play/pause left, for the dock's button; it still says
	// playing once a recording has played to its end, where the button plays it again.
	paused atomic.Bool

	engine // what plays it: mpv (player_mpv.go) or Android's MediaPlayer (player_android.go)
}

// The player keys' speeds, as the desktop's and the TUI's (audio.MinSpeed, MaxSpeed,
// speedStep).
const (
	minSpeed  = 0.25
	maxSpeed  = 4.0
	speedStep = 0.25
)

// play fetches m's attachment and starts it once the next frame places it.
func (u *ui) play(ctx context.Context, m domain.Message) {
	u.stopLocked()
	p := &player{msg: m, video: videoWindow && m.Media.Type == domain.MediaVideo, speed: u.device.Display.Media.Audio.PlaySpeed()}
	u.player = p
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
	}()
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
	default:
		return false
	}
	go func() {
		if err := p.control(asked); err != nil {
			u.say("The player did not take it: " + err.Error())
		}
		u.w.Invalidate() // the dock's button shows what play/pause left
	}()
	return true
}

// speedNote is how fast the player plays, "" at its speed for the place.
func (p *player) speedNote(audio config.Audio) string {
	if p.speed == audio.PlaySpeed() {
		return ""
	}
	return " at " + strconv.FormatFloat(p.speed, 'f', -1, 64) + "×"
}

// stopLocked ends the player, its window and its file.
func (u *ui) stopLocked() {
	p := u.player
	if p == nil {
		return
	}
	u.player = nil
	p.end()
	if p.win != nil {
		p.win.close()
	}
	if p.file != "" {
		_ = os.Remove(p.file)
	}
}
