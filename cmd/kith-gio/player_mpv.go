//go:build gio && !android

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"github.com/adrg/xdg"
)

// videoWindow: a desktop plays a video in a window of its own (player_x11.go, player_windows.go).
const videoWindow = true

// ownControls: the Gio window draws the player's bar, in its row and fullscreen.
const ownControls = false

// mediaDir is where a playing attachment is kept: the runtime dir.
func mediaDir() (string, error) { return xdg.RuntimeDir, nil }

// ipcConn is a connection to mpv: a Unix socket's, or on Windows a named pipe's.
type ipcConn interface {
	io.ReadWriteCloser
	SetDeadline(t time.Time) error
}

// engine is mpv, over its IPC socket.
type engine struct {
	mpv *exec.Cmd
	ipc string // mpv's IPC socket

	talk sync.Mutex // one exchange with mpv at a time
	conn ipcConn
	read *bufio.Reader
}

// running is whether mpv has started.
func (p *player) running() bool { return p.mpv != nil }

func (p *player) start(arg string) error {
	p.ipc = ipcPath(p.file)
	// Not bound to a context: stopLocked kills it. --input-vo-keyboard=no leaves the keys
	// pressed over the video to the Gio window, Esc out of fullscreen among them.
	// #nosec G204 -- mpv with fixed flags, the window's own temp file and its socket beside it
	p.mpv = exec.CommandContext(context.Background(), mpvBinary, "--no-terminal", "--keep-open=yes", "--input-vo-keyboard=no", "--input-ipc-server="+p.ipc,
		"--speed="+strconv.FormatFloat(p.speed, 'f', -1, 64), arg, p.file)
	if err := p.mpv.Start(); err != nil {
		return fmt.Errorf("start mpv: %w", err)
	}
	return nil
}

// control sends mpv the commands asked, or with none toggles pause, from the start again
// once it has played to the end (--keep-open holds the last frame), and keeps in paused
// what the toggle left.
func (p *player) control(asked [][]any) error {
	p.talk.Lock()
	defer p.talk.Unlock()
	toggle, paused := asked == nil, false
	if toggle {
		ended, err := p.ask([]any{"get_property", "eof-reached"})
		if err != nil {
			return err
		}
		asked = [][]any{{"seek", 0, "absolute"}, {"set_property", "pause", false}}
		if ended != true {
			was, err := p.ask([]any{"get_property", "pause"})
			if err != nil {
				return err
			}
			paused = was != true
			asked = [][]any{{"set_property", "pause", paused}}
		}
	}
	for _, c := range asked {
		if _, err := p.ask(c); err != nil {
			return err
		}
	}
	if toggle {
		p.paused.Store(paused)
	}
	return nil
}

// progress is where mpv is and how long the recording is, in seconds, and keeps in paused
// whether it stands still, as it does at the end too (--keep-open).
func (p *player) progress() (pos, length float64, err error) {
	p.talk.Lock()
	defer p.talk.Unlock()
	at, err := p.ask([]any{"get_property", "time-pos"})
	if err != nil {
		return 0, 0, err
	}
	end, err := p.ask([]any{"get_property", "duration"})
	if err != nil {
		return 0, 0, err
	}
	paused, err := p.ask([]any{"get_property", "pause"})
	if err != nil {
		return 0, 0, err
	}
	p.paused.Store(paused == true)
	pos, _ = at.(float64)
	length, _ = end.(float64)
	return pos, length, nil
}

// picture is the size of the video's picture, as shown.
func (p *player) picture() (image.Point, error) {
	p.talk.Lock()
	defer p.talk.Unlock()
	w, err := p.ask([]any{"get_property", "dwidth"})
	if err != nil {
		return image.Point{}, err
	}
	h, err := p.ask([]any{"get_property", "dheight"})
	if err != nil {
		return image.Point{}, err
	}
	x, _ := w.(float64)
	y, _ := h.(float64)
	return image.Pt(int(x), int(y)), nil
}

// ask sends mpv one command and waits for its answer: its data, or its error. Events
// mpv sends meanwhile are passed over.
func (p *player) ask(command []any) (any, error) {
	if p.conn == nil {
		conn, err := dialMPV(p.ipc)
		if err != nil {
			return nil, fmt.Errorf("mpv is not listening yet: %w", err)
		}
		p.conn, p.read = conn, bufio.NewReader(conn)
	}
	fail := func(err error) (any, error) {
		_ = p.conn.Close()
		p.conn = nil
		return nil, err
	}
	line, err := json.Marshal(map[string]any{"command": command, "request_id": 1})
	if err != nil {
		return nil, fmt.Errorf("mpv command: %w", err)
	}
	_ = p.conn.SetDeadline(time.Now().Add(time.Second))
	if _, err := p.conn.Write(append(line, '\n')); err != nil {
		return fail(err)
	}
	for {
		text, err := p.read.ReadBytes('\n')
		if err != nil {
			return fail(err)
		}
		var answer struct {
			Error     string `json:"error"`
			Data      any    `json:"data"`
			RequestID *int   `json:"request_id"`
		}
		if json.Unmarshal(text, &answer) != nil || answer.RequestID == nil {
			continue // an event
		}
		if answer.Error != "success" {
			return nil, errors.New(answer.Error)
		}
		return answer.Data, nil
	}
}

// end kills mpv and closes its socket.
func (p *player) end() {
	if p.mpv != nil && p.mpv.Process != nil {
		_ = p.mpv.Process.Kill()
		reap(p.mpv)
	}
	go func() {
		p.talk.Lock() // after any exchange under way
		defer p.talk.Unlock()
		if p.conn != nil {
			_ = p.conn.Close()
		}
		if p.ipc != "" {
			_ = os.Remove(p.ipc)
		}
	}()
}
