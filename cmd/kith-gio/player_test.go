//go:build gio && !android

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/app"
)

// fakeMPV is mpv's IPC socket: it answers every command, the end reached as ended says,
// with an event before each answer, and hands each command on as text.
func fakeMPV(t *testing.T, ended bool) (string, chan string) {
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
			if _, err := fmt.Fprintf(conn, "{\"event\":\"playback-restart\"}\n{\"request_id\":1,\"error\":\"success\",\"data\":%v}\n", ended); err != nil {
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
	path, got := fakeMPV(t, false)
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

	path, got = fakeMPV(t, true)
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
	path, got := fakeMPV(t, false)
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

// pausedAfter is what p says once the exchange mpv was last sent ends: control holds talk
// until then.
func pausedAfter(p *player) bool {
	p.talk.Lock()
	defer p.talk.Unlock()
	return p.paused.Load()
}
