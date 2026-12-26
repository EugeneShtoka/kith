//go:build gio && !android

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

// recorder is a voice note being recorded: ffmpeg from the default PulseAudio (or
// PipeWire's) input, mono Opus in Ogg, as networks take voice notes.
type recorder struct {
	cmd  *exec.Cmd
	keys io.WriteCloser // ffmpeg's stdin: q ends the file cleanly
	path string
}

// micAllowed is whether the microphone may be used: a desktop asks nothing.
func (*ui) micAllowed() bool { return true }

// startRecording starts recording into path, until stopped or ctx ends.
func startRecording(ctx context.Context, path string) (*recorder, error) {
	cmd := exec.CommandContext(ctx, "ffmpeg", // #nosec G204 -- fixed arguments; path is the window's own file
		"-hide_banner", "-loglevel", "error", "-nostats", "-f", "pulse", "-i", "default",
		"-ac", "1", "-c:a", "libopus", "-b:a", "32k", "-application", "voip", "-y", path)
	keys, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("ffmpeg's input: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start ffmpeg: %w", err)
	}
	return &recorder{cmd: cmd, keys: keys, path: path}, nil
}

// stop ends the recording, its file complete.
func (r *recorder) stop() error {
	_, _ = io.WriteString(r.keys, "q")
	_ = r.keys.Close()
	done := make(chan error, 1)
	go func() { done <- r.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("ffmpeg: %w", err)
		}
	case <-time.After(3 * time.Second):
		_ = r.cmd.Process.Kill()
		<-done
		return errors.New("ffmpeg did not finish the file")
	}
	return nil
}

// cancel ends the recording and removes its file.
func (r *recorder) cancel() {
	_ = r.cmd.Process.Kill()
	_ = r.cmd.Wait()
	_ = os.Remove(r.path)
}
