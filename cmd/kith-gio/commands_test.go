//go:build gio

package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// folderWith is a commands folder holding greet, which prints its argument and room,
// and a note that is not executable.
func folderWith(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "greet"), []byte("#!/bin/sh\necho \"hi $1 in $KITH_ROOM_ID\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("not a command"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// ranOnce types words, waits for the command to come back and puts its output where it
// goes, holding u.mu where the window's frame would.
func ranOnce(t *testing.T, u *ui, words string) {
	t.Helper()
	u.mu.Lock()
	u.composer.SetText(words)
	taken := u.command(context.Background(), &u.composer, "", words)
	u.mu.Unlock()
	if !taken {
		t.Fatalf("%q: taken as a message", words)
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		u.mu.Lock()
		ran, running, note := u.ran != nil, u.running, u.note
		u.mu.Unlock()
		if ran {
			break
		}
		if running == "" || time.Now().After(deadline) {
			t.Fatalf("%q: never ran; said %q", words, note)
		}
		time.Sleep(10 * time.Millisecond)
	}
	u.mu.Lock()
	u.landCommand(context.Background(), C{})
	u.mu.Unlock()
}

// A command of the folder runs with its argument, and what it printed goes to the
// composer, or as its block's output says; only the folder's executables are offered.
func TestAFolderCommandRunsAndLands(t *testing.T) {
	room := domain.RoomID("matrix:a/!r")
	u := &ui{w: new(app.Window), cmds: commandsAt{dir: folderWith(t)}, current: room, mentions: map[*widget.Editor][]domain.Mention{}}
	if got := u.commandsHere(); !slices.Equal(got, []string{"greet"}) {
		t.Errorf("offered %q, want greet", got)
	}
	ranOnce(t, u, "/greet bob")
	if got := u.composer.Text(); got != "hi bob in "+string(room) {
		t.Errorf("composer %q", got)
	}
	u.device.UserCommands = []config.Command{{Name: "greet", Output: "status"}}
	ranOnce(t, u, "/greet ann")
	if got := u.composer.Text(); got != "" || u.note != "/greet: hi ann in "+string(room) {
		t.Errorf("status: composer %q, said %q", got, u.note)
	}
}

// Outside its places a command is refused and its words kept; a slash word the folder has
// no command of is a message.
func TestAFolderCommandOutsideItsPlaces(t *testing.T) {
	u := &ui{cmds: commandsAt{dir: folderWith(t)}, current: "matrix:a/!r"}
	u.device.UserCommands = []config.Command{{Name: "greet", In: []string{"work"}}}
	u.composer.SetText("/greet")
	if !u.command(context.Background(), &u.composer, "", "/greet") || u.note != "/greet is only for work" || u.running != "" {
		t.Errorf("said %q, running %q", u.note, u.running)
	}
	if u.composer.Text() != "/greet" {
		t.Errorf("words %q, want kept", u.composer.Text())
	}
	if len(u.commandsHere()) != 0 {
		t.Errorf("offered %q where it does not run", u.commandsHere())
	}
	for _, words := range []string{"/note.txt", "/nothing here", "/../greet"} {
		if u.command(context.Background(), &u.composer, "", words) {
			t.Errorf("%q: taken as a command", words)
		}
	}
}

// pressed presses names in turn, not typing, and does what the last completes, as the
// window's key handler would; false when it completes nothing or nothing takes it.
func pressed(u *ui, names ...string) bool {
	var paths []string
	for _, name := range names {
		paths = u.keymap.press(name, false)
	}
	return slices.ContainsFunc(paths, func(path string) bool { return u.do(context.Background(), C{}, path, 0) })
}

// A [[command]] block's keys run its command in the open room, its output landing in the
// composer, but not while a field takes typing; a second block on the same keys is left
// unbound. No room open, or no file of that name, is said; outside its places the key
// does nothing.
func TestAFolderCommandRunsOnItsKeys(t *testing.T) {
	room := domain.RoomID("matrix:a/!r")
	u := &ui{w: new(app.Window), th: material.NewTheme(), cmds: commandsAt{dir: folderWith(t)}, current: room, mentions: map[*widget.Editor][]domain.Mention{}}
	dev := config.Device{UserCommands: []config.Command{
		{Name: "greet", Keys: "ctrl+g g"}, {Name: "note.txt", Keys: "ctrl+g g"}, {Name: "gone", Keys: "ctrl+y"},
	}}
	u.useSettings(themeOf(config.Config{}, dev), dev)
	if got := u.keymap.bound["ctrl+g g"]; len(got) != 1 || got[0].path != "command.greet" {
		t.Errorf("ctrl+g g is bound to %v, want greet alone", got)
	}
	// A jump may not take the keys, and one written elsewhere leaves them bound.
	u.devicePath, u.rooms = filepath.Join(t.TempDir(), "device.toml"), []domain.Room{{ID: room, Name: "Ops"}}
	to := domain.JumpTarget{Kind: domain.JumpRoom, Name: string(room)}
	if u.bindShortcut(to, "ctrl+g g"); u.note != "ctrl+g g: already bound to running /greet ([[command]] keys)" {
		t.Errorf("a jump on greet's keys: said %q", u.note)
	}
	if u.bindShortcut(to, "ctrl+o"); len(u.jumps) != 1 {
		t.Fatalf("ctrl+o was not bound: said %q", u.note)
	}
	for _, name := range []string{"ctrl+g", "ctrl+y"} {
		if got := u.keymap.press(name, true); got != nil {
			t.Errorf("typing: %s did %q", name, got)
		}
	}
	u.mu.Lock()
	if !pressed(u, "ctrl+g", "g") {
		t.Fatal("ctrl+g g ran nothing")
	}
	u.mu.Unlock()
	settled(t, u, "greet ran", func() bool { return u.ran != nil })
	u.mu.Lock()
	u.landCommand(context.Background(), C{})
	if got := u.composer.Text(); got != "hi  in "+string(room) {
		t.Errorf("composer %q, said %q", got, u.note)
	}
	u.mu.Unlock()

	if !pressed(u, "ctrl+y") || u.note != "/gone: no command of that name in the commands folder" {
		t.Errorf("a missing command: said %q", u.note)
	}
	u.current = ""
	if !pressed(u, "ctrl+g", "g") || u.note != "/greet needs a room open" || u.running != "" {
		t.Errorf("no room: said %q, running %q", u.note, u.running)
	}
	u.current, u.note = room, ""
	dev.UserCommands[0].In = []string{"work"}
	u.useSettings(u.pal, dev)
	if !pressed(u, "ctrl+g", "g") || u.note != "" || u.running != "" {
		t.Errorf("outside its places: said %q, running %q", u.note, u.running)
	}
}
