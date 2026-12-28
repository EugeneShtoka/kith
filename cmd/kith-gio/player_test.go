//go:build gio && !android

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// fakeMPV is mpv's IPC socket: it answers every command, a property as props has it (false
// when not there), with an event before each answer, and hands each command on as text.
func fakeMPV(t *testing.T, props map[string]any) (string, chan string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mpv.sock")
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	got := make(chan string, 16)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		lines := bufio.NewScanner(conn)
		for lines.Scan() {
			var asked struct {
				Command []any `json:"command"`
			}
			if json.Unmarshal(lines.Bytes(), &asked) != nil {
				return
			}
			got <- strings.TrimSpace(fmt.Sprintln(asked.Command...))
			var data any = false
			if v, ok := props[fmt.Sprint(asked.Command[1])]; ok {
				data = v
			}
			if _, err := fmt.Fprintf(conn, "{\"event\":\"playback-restart\"}\n{\"request_id\":1,\"error\":\"success\",\"data\":%v}\n", data); err != nil {
				return
			}
		}
	}()
	return path, got
}

// sent is the next command mpv was sent.
func sent(t *testing.T, got chan string) string {
	t.Helper()
	select {
	case c := <-got:
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("mpv was sent nothing")
		return ""
	}
}

// The player keys go to mpv while something plays: a skip by the step, the speed by its
// step within the bounds and back, and play/pause, from the start once it has ended, which
// the player keeps for the dock's button; with nothing playing they pass the key on.
func TestThePlayerKeysGoToMPV(t *testing.T) {
	path, got := fakeMPV(t, nil)
	u := &ui{w: new(app.Window), player: &player{engine: engine{mpv: new(exec.Cmd), ipc: path}, speed: 1}}
	u.playerKey("player.back")
	if c := sent(t, got); c != "seek -10 relative" {
		t.Errorf("back: %q", c)
	}
	u.playerKey("player.faster")
	if c := sent(t, got); c != "set_property speed 1.25" {
		t.Errorf("faster: %q", c)
	}
	for range 8 {
		u.playerKey("player.slower")
		sent(t, got)
	}
	if u.player.speed != minSpeed {
		t.Errorf("slowest %v, want %v", u.player.speed, minSpeed)
	}
	u.playerKey("player.normal_speed")
	if c := sent(t, got); c != "set_property speed 1" {
		t.Errorf("normal: %q", c)
	}
	u.playerKey("player.play_pause")
	if c := sent(t, got) + "; " + sent(t, got) + "; " + sent(t, got); c != "get_property eof-reached; get_property pause; set_property pause true" {
		t.Errorf("play/pause: %q", c)
	}
	if !pausedAfter(u.player) {
		t.Error("play/pause while playing: the player does not say paused")
	}

	path, got = fakeMPV(t, map[string]any{"eof-reached": true})
	u.player = &player{engine: engine{mpv: new(exec.Cmd), ipc: path}, speed: 1}
	u.player.paused.Store(true) // as --keep-open leaves it at the end
	u.playerKey("player.play_pause")
	var asked []string
	for range 3 {
		asked = append(asked, sent(t, got))
	}
	if c := strings.Join(asked, "; "); c != "get_property eof-reached; seek 0 absolute; set_property pause false" {
		t.Errorf("play/pause at the end: %q", c)
	}
	if pausedAfter(u.player) {
		t.Error("play/pause at the end: the player still says paused")
	}

	u.player = nil
	if u.playerKey("player.play_pause") {
		t.Error("taken with nothing playing")
	}
}

// The dock's speed button steps through speeds, from the slowest again past the last, and
// its slider sends the volume once a drag ends, nothing while muted but 0, and nothing
// again at the volume it plays at.
func TestTheDockSendsSpeedAndVolumeToMPV(t *testing.T) {
	path, got := fakeMPV(t, nil)
	u := &ui{w: new(app.Window), player: &player{engine: engine{mpv: new(exec.Cmd), ipc: path}, speed: 1.5, volume: 1}}
	for _, want := range []string{"set_property speed 2", "set_property speed 0.75", "set_property speed 1"} {
		u.playerKey("player.next_speed")
		if c := sent(t, got); c != want {
			t.Errorf("speed button: %q, want %q", c, want)
		}
	}
	p := u.player
	u.setVolume(p, 0.4, true)
	u.setVolume(p, 0.4, false)
	if c := sent(t, got); c != "set_property volume 40" {
		t.Errorf("slider let go at 0.4: %q", c)
	}
	p.muted = true
	u.setVolume(p, 0.4, false)
	if c := sent(t, got); c != "set_property volume 0" {
		t.Errorf("muted: %q", c)
	}
	u.setVolume(p, 0.7, false) // moved while muted: still silent, nothing new to send
	p.muted = false
	u.setVolume(p, 0.7, false)
	if c := sent(t, got); c != "set_property volume 70" {
		t.Errorf("unmuted at 0.7: %q", c)
	}
	select {
	case c := <-got:
		t.Errorf("sent %q more than asked", c)
	case <-time.After(100 * time.Millisecond):
	}
}

// The bar's button and ball follow mpv: played to its end the player says it stands still,
// so the button offers play; the ball is where mpv is, stays where a drag holds it, and
// moves mpv there once let go, a tap within one frame included.
func TestTheBarFollowsAndSeeksMPV(t *testing.T) {
	path, got := fakeMPV(t, map[string]any{"time-pos": 20.0, "duration": 20.0, "pause": true})
	p := &player{engine: engine{mpv: new(exec.Cmd), ipc: path}, speed: 1}
	u := &ui{w: new(app.Window), player: p}
	u.seekBar(p, true, false)
	if u.position.Value != 0 || p.seeking {
		t.Errorf("before the length is known: ball at %v, seeking %v", u.position.Value, p.seeking)
	}
	pos, length, err := p.progress()
	if err != nil || pos != 20 || length != 20 {
		t.Fatalf("progress %v of %v, %v", pos, length, err)
	}
	for range 3 {
		sent(t, got)
	}
	if _, _, name, _ := playerState(&player{file: "x"}); name != "Pause" {
		t.Errorf("while playing the button is %q", name)
	}
	p.file = "x"
	if _, _, name, _ := playerState(p); name != "Play" {
		t.Errorf("at the end the button is %q", name)
	}

	p.pos, p.length = 5, 20
	u.seekBar(p, false, false)
	if u.position.Value != 0.25 {
		t.Errorf("ball at %v, want 0.25", u.position.Value)
	}
	u.position.Value = 0.5 // dragged
	u.seekBar(p, true, true)
	u.seekBar(p, false, true)
	if u.position.Value != 0.5 {
		t.Errorf("held ball moved to %v", u.position.Value)
	}
	u.seekBar(p, false, false)
	if c := sent(t, got); c != "seek 10 absolute" {
		t.Errorf("let go at half: %q", c)
	}
	u.position.Value = 0.75
	u.seekBar(p, true, false)
	if c := sent(t, got); c != "seek 15 absolute" {
		t.Errorf("tapped: %q", c)
	}
}

// A read of where mpv is gives the ball its place, but not one under way as the ball is let
// go elsewhere, which is from before the seek; a stopped player is read no more.
func TestAReadUnderWayDoesNotTakeTheBallBack(t *testing.T) {
	path, got := fakeMPV(t, map[string]any{"time-pos": 5.0, "duration": 20.0})
	p := &player{engine: engine{mpv: new(exec.Cmd), ipc: path}, speed: 1}
	u := &ui{w: new(app.Window), player: p}
	if !u.readPlayer(p) || p.pos != 5 || p.length != 20 {
		t.Fatalf("read %v of %v, want 5 of 20", p.pos, p.length)
	}
	for range 3 {
		sent(t, got)
	}
	p.talk.Lock() // the read waits here, begun before the ball is let go
	read := make(chan bool)
	go func() { read <- u.readPlayer(p) }()
	time.Sleep(50 * time.Millisecond)
	u.mu.Lock()
	p.pos = 15
	u.mu.Unlock()
	p.talk.Unlock()
	<-read
	if p.pos != 15 {
		t.Errorf("the ball went back to %v from 15", p.pos)
	}
	u.player = nil
	if u.readPlayer(p) {
		t.Error("a stopped player is still read")
	}
}

// pausedAfter is what p says once the exchange mpv was last sent ends: control holds talk
// until then.
func pausedAfter(p *player) bool {
	p.talk.Lock()
	defer p.talk.Unlock()
	return p.paused.Load()
}

// A video playing in its row goes over the box the row drew, moved by the rows drawn
// above it and the list's offset, and out of sight while that box is not wholly inside
// the timeline: half under its top edge, or its row not drawn at all.
func TestAVideoInItsRowGoesOverItsBoxOnlyWhileWhollyShown(t *testing.T) {
	tl := &timeline{
		msgs:  []domain.Message{{ID: "$a"}, {ID: "$v"}, {ID: "$c"}},
		shown: []int{0, 1, 2},
		state: map[domain.EventID]*msgState{"$v": {videoAt: image.Pt(40, 30), videoSize: image.Pt(320, 180)}},
	}
	heights := map[int]int{0: 100, 1: 260, 2: 80}
	view := image.Rect(0, 0, 800, 600)
	for _, c := range []struct {
		name string
		pos  layout.Position
		want image.Rectangle
	}{
		{"under the row above it", layout.Position{First: 0, Count: 3}, image.Rect(40, 130, 360, 310)},
		{"scrolled to its own row", layout.Position{First: 1, Offset: 20, Count: 2}, image.Rect(40, 10, 360, 190)},
		{"half under the top edge", layout.Position{First: 1, Offset: 100, Count: 2}, image.Rectangle{}},
		{"its row not drawn", layout.Position{First: 2, Count: 1}, image.Rectangle{}},
	} {
		tl.list.Position = c.pos
		if got := tl.videoBox("$v", heights, view); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if got := tl.videoBox("$v", heights, image.Rect(0, 0, 800, 200)); got != (image.Rectangle{}) {
		t.Errorf("past the bottom edge: %v, want none", got)
	}
}

// A phone turned on its side while a video plays in its row keeps the picture, and the bar
// under it, in sight: the picture shrinks to the low timeline, and the rows scroll back to
// it where they moved away. Turned upright again it is still there.
func TestATurnedPhoneKeepsThePlayingVideoAndItsBarInSight(t *testing.T) {
	const barHeight = 36
	u := newUI(new(app.Window), nil, true, themeOf(config.Config{}, config.Device{}), config.Device{}, "")
	u.timeline = timeline{state: map[domain.EventID]*msgState{}, images: map[domain.EventID]*picture{}, slots: map[string]int{}}
	long := strings.Repeat("words that wrap in a narrow timeline ", 12)
	for i := range 30 {
		m := domain.Message{ID: domain.EventID(fmt.Sprintf("$%d", i)), SenderName: "Someone", Body: long, Timestamp: time.Unix(int64(i)*3600, 0)}
		if i == 15 {
			m.Body, m.Media = "", &domain.Media{Type: domain.MediaVideo, Width: 1280, Height: 720}
			u.player = &player{msg: m, size: image.Pt(1280, 720), video: true, inRow: true, file: "x", speed: 1, err: errors.New("no window here"), at: image.Rect(0, 0, 1, 1)}
		}
		u.timeline.msgs = append(u.timeline.msgs, m)
	}
	u.timeline.list.Axis = layout.Vertical
	u.timeline.list.Position = layout.Position{First: 14, BeforeEnd: true}
	for _, turn := range []struct {
		name string
		size image.Point
	}{{"upright", image.Pt(400, 700)}, {"on its side", image.Pt(480, 215)}, {"upright again", image.Pt(400, 700)}} {
		u.narrow = turn.size.X < turn.size.Y
		for range 2 {
			gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(turn.size)}
			u.layoutTimeline(t.Context(), gtx)
		}
		pos, st := u.timeline.list.Position, u.timeline.state["$15"]
		if pos.First > 15 || pos.First+pos.Count <= 15 {
			t.Fatalf("%s: rows %d to %d, without the video", turn.name, pos.First, pos.First+pos.Count-1)
		}
		if st.videoAt.Y+st.videoSize.Y+barHeight > turn.size.Y {
			t.Errorf("%s: the picture %v at %v leaves no room for the bar in %v", turn.name, st.videoSize, st.videoAt, turn.size)
		}
		if turn.name == "on its side" && (pos.First != 15 || pos.Offset != 0) {
			t.Errorf("%s: scrolled to row %d+%d, not to the video", turn.name, pos.First, pos.Offset)
		}
	}
}

// Fullscreen, the bar goes from one side of the screen to the other, a phone's on its side
// too; in a row or the dock it is no wider than the picture may be.
func TestTheBarSpansTheScreenInFullscreen(t *testing.T) {
	u := newUI(new(app.Window), nil, true, themeOf(config.Config{}, config.Device{}), config.Device{}, "")
	for _, c := range []struct {
		full        bool
		width, want int
	}{{true, 900, 900}, {true, 400, 400}, {false, 900, 640}, {false, 400, 400}} {
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(c.width, 400)}}
		p := &player{video: true, full: c.full, speed: 1, length: 20}
		if d := u.playerBar(gtx, p, true, pauseIcon, "Pause"); d.Size.X != c.want {
			t.Errorf("fullscreen %v in %d: the bar is %d wide, want %d", c.full, c.width, d.Size.X, c.want)
		}
	}
}

// A recording's bar is in its message while the timeline or thread that is in is shown, and
// in the dock else, so there is always one to stop it with; a video's is in its row or the
// dock as it started.
func TestARecordingsBarIsInItsMessageOrTheDock(t *testing.T) {
	note := domain.Message{ID: "$n", RoomID: "!a", Media: &domain.Media{Type: domain.MediaAudio}}
	reply := note
	reply.ThreadRoot = "$root"
	for _, c := range []struct {
		name   string
		p      *player
		thread domain.EventID
		narrow bool
		want   bool
	}{
		{"its room open", &player{msg: note}, "", true, true},
		{"a thread beside its room", &player{msg: note}, "$root", false, true},
		{"a thread over its room on a phone", &player{msg: note}, "$root", true, false},
		{"a reply in the open thread", &player{msg: reply}, "$root", true, true},
		{"a reply with its thread closed", &player{msg: reply}, "", false, false},
		{"a video in its row", &player{msg: note, video: true, inRow: true}, "", false, true},
		{"a thread's video", &player{msg: reply, video: true}, "$root", false, false},
	} {
		u := &ui{narrow: c.narrow, timeline: timeline{thread: c.thread}}
		if got := u.inPlace(c.p); got != c.want {
			t.Errorf("%s: in its message %v, want %v", c.name, got, c.want)
		}
	}
}

// Opening another room stops what plays, its bar gone with it; opening the same room again
// does not.
func TestOpeningAnotherRoomStopsWhatPlays(t *testing.T) {
	u := newUI(new(app.Window), kithdUI(t, &failingTimeline{}).backend, true, themeOf(config.Config{}, config.Device{}), config.Device{}, "")
	u.open(t.Context(), "!a")
	p := &player{msg: domain.Message{ID: "$n", RoomID: "!a", Media: &domain.Media{Type: domain.MediaAudio}}}
	playing := func() *player {
		u.mu.Lock()
		defer u.mu.Unlock()
		return u.player
	}
	u.mu.Lock()
	u.player = p
	u.mu.Unlock()
	u.open(t.Context(), "!a")
	if playing() != p {
		t.Error("opening its own room stopped it")
	}
	u.open(t.Context(), "!b")
	if playing() != nil {
		t.Error("it plays on in another room")
	}
}

// Fullscreen, a video keeps its proportions in the middle of the screen, and a phone turns
// the way the video is; one whose network does not say its size is asked of the engine.
func TestAFullscreenVideoKeepsItsProportionsAndTurnsThePhone(t *testing.T) {
	area := image.Rect(10, 20, 1010, 520)
	for _, c := range []struct {
		name string
		size image.Point
		want image.Rectangle
		turn app.Orientation
	}{
		{"wide", image.Pt(640, 320), area, app.LandscapeOrientation},
		{"very wide", image.Pt(400, 100), image.Rect(10, 145, 1010, 395), app.LandscapeOrientation},
		{"tall", image.Pt(720, 1440), image.Rect(385, 20, 635, 520), app.PortraitOrientation},
		{"square", image.Pt(100, 100), image.Rect(260, 20, 760, 520), app.AnyOrientation},
		{"not known", image.Point{}, area, app.AnyOrientation},
	} {
		if got := within(c.size, area); got != c.want {
			t.Errorf("%s: at %v, want %v", c.name, got, c.want)
		}
		if got := turnFor(c.size); got != c.turn {
			t.Errorf("%s: turned %v, want %v", c.name, got, c.turn)
		}
	}

	path, _ := fakeMPV(t, map[string]any{"time-pos": 1.0, "duration": 9.0, "dwidth": 1920.0, "dheight": 1080.0})
	p := &player{video: true, engine: engine{mpv: new(exec.Cmd), ipc: path}}
	u := &ui{w: new(app.Window), player: p}
	u.readPlayer(p)
	if p.size != image.Pt(1920, 1080) {
		t.Errorf("the engine's size read as %v", p.size)
	}
}

// Fullscreen, a video has the room of the phone's hidden bars too; else that is kept clear.
func TestAFullscreenVideoHasTheRoomOfThePhonesBars(t *testing.T) {
	bars := app.Insets{Top: 24, Right: 48}
	u := &ui{player: &player{video: true}}
	if got := u.insets(bars); got != bars {
		t.Errorf("in its row: %v, want %v", got, bars)
	}
	u.player.full = true
	if got := u.insets(bars); got != (app.Insets{}) {
		t.Errorf("fullscreen: %v, want none", got)
	}
}

// Fullscreen, a tap on the video hides the bar, the video taking the whole screen, and
// another brings the bar back; leaving fullscreen and coming back shows it.
func TestATapOnAFullscreenVideoHidesItsBarAndAnotherShowsIt(t *testing.T) {
	u := newUI(new(app.Window), nil, true, themeOf(config.Config{}, config.Device{}), config.Device{}, "")
	p := &player{video: true, full: true, speed: 1, length: 20, size: image.Pt(1600, 900)}
	u.player = p
	var r input.Router
	shown := func() bool {
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(2000, 900)), Source: r.Source()}
		u.layoutFull(t.Context(), gtx)
		r.Frame(gtx.Ops)
		nodes := r.AppendSemantics(nil)
		for i := range nodes {
			if nodes[i].Desc.Description == "Stop" {
				return true
			}
		}
		return false
	}
	tapVideo := func() bool {
		at := f32.Pt(1000, 300)
		r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Touch, Position: at},
			pointer.Event{Kind: pointer.Release, Source: pointer.Touch, Position: at})
		shown()
		return shown()
	}
	if !shown() {
		t.Fatal("fullscreen opened without its bar")
	}
	if tapVideo() {
		t.Fatal("a tap on the video left the bar")
	}
	if !tapVideo() {
		t.Fatal("a second tap did not bring the bar back")
	}
	tapVideo()
	u.w = new(app.Window)
	u.setFull(p, false)
	u.setFull(p, true)
	if !shown() {
		t.Error("fullscreen again, the bar stayed hidden")
	}
}

// The shell's own controls (Android's, over a video's picture) ask for the next speed and
// for fullscreen and back; the player does both as the dock's buttons would.
func TestTheShellsControlsAskTheNextSpeedAndFullscreen(t *testing.T) {
	path, _ := fakeMPV(t, map[string]any{})
	p := &player{video: true, full: true, speed: 1, engine: engine{mpv: new(exec.Cmd), ipc: path}}
	u := newUI(new(app.Window), nil, true, themeOf(config.Config{}, config.Device{}), config.Device{}, "")
	u.player = p
	u.takeAsks(p, []string{"speed"})
	if p.speed != nextSpeed(1) || !p.full {
		t.Fatalf("speed asked: at %v, fullscreen %v; want %v, still fullscreen", p.speed, p.full, nextSpeed(1))
	}
	u.takeAsks(p, []string{"full"})
	if p.full {
		t.Error("fullscreen asked in fullscreen: it stayed")
	}
	u.takeAsks(p, []string{"full"})
	if !p.full {
		t.Error("fullscreen asked in its row: it stayed in the row")
	}
	other := &player{video: true, full: true, speed: 1}
	u.takeAsks(other, []string{"full", "speed"})
	if !other.full || other.speed != 1 {
		t.Error("a player no longer playing took the asks")
	}
}

// On a phone held upright, a video or GIF is as wide as the timeline, a tall one taller
// than its box elsewhere; a still picture, and anything on a phone on its side or a
// desktop, fits its box.
func TestMovingPicturesSpanTheTimelineOnAnUprightPhone(t *testing.T) {
	gtx := layout.Context{Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(400, 2000)}}
	for _, c := range []struct {
		name           string
		upright, moves bool
		w, h           int
		want           image.Point
	}{
		{"a wide video, upright", true, true, 1280, 720, image.Pt(400, 225)},
		{"a tall video, upright", true, true, 720, 1280, image.Pt(400, 711)},
		{"a small GIF, upright", true, true, 200, 100, image.Pt(400, 200)},
		{"a still picture, upright", true, false, 1280, 720, image.Pt(360, 202)},
		{"a tall video, on its side", false, true, 720, 1280, image.Pt(168, 300)},
	} {
		u := &ui{upright: c.upright}
		if w, h := u.mediaSize(gtx, c.moves, c.w, c.h, 360, 300); image.Pt(w, h) != c.want {
			t.Errorf("%s: %dx%d, want %v", c.name, w, h, c.want)
		}
	}
}

// On a phone, back out of a room stops what plays in it, a video's picture going with it,
// as opening another room does.
func TestBackOutOfARoomStopsWhatPlays(t *testing.T) {
	u := newUI(new(app.Window), nil, true, themeOf(config.Config{}, config.Device{}), config.Device{}, "")
	u.current, u.phone.roomShown = "!a", true
	u.player = &player{msg: domain.Message{ID: "$v", RoomID: "!a", Media: &domain.Media{Type: domain.MediaVideo}}, video: true, inRow: true}
	u.phone.leave.Click()
	u.phoneBack(layout.Context{Ops: new(op.Ops)})
	if u.phone.roomShown || u.player != nil {
		t.Errorf("back: room shown %v, playing %v; want the list, nothing playing", u.phone.roomShown, u.player != nil)
	}
}
