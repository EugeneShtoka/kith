//go:build gio && !android

package main

import (
	"context"
	"image"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"github.com/adrg/xdg"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/config"
)

// voiceKithd keeps each file sent: its bytes, room and voice note length.
type voiceKithd struct {
	backendv1connect.UnimplementedBackendServiceHandler
	mu       sync.Mutex
	uploaded []byte
	sent     []*v1.SendFileRequest
	data     [][]byte
}

func (k *voiceKithd) StartUpload(context.Context, *connect.Request[v1.StartUploadRequest]) (*connect.Response[v1.StartUploadResponse], error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.uploaded = nil
	return connect.NewResponse(&v1.StartUploadResponse{UploadId: "up"}), nil
}

func (k *voiceKithd) PutUpload(_ context.Context, r *connect.Request[v1.PutUploadRequest]) (*connect.Response[v1.PutUploadResponse], error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.uploaded = append(k.uploaded, r.Msg.GetData()...)
	return connect.NewResponse(&v1.PutUploadResponse{}), nil
}

func (k *voiceKithd) SendFile(_ context.Context, r *connect.Request[v1.SendFileRequest]) (*connect.Response[v1.SendFileResponse], error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.sent, k.data = append(k.sent, r.Msg), append(k.data, k.uploaded)
	return connect.NewResponse(&v1.SendFileResponse{}), nil
}

func (k *voiceKithd) took() ([]*v1.SendFileRequest, [][]byte) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.sent, k.data
}

// The mic, in Send's place while the composer is empty, records while held: let go, the
// recording is sent as a voice note its length long and its file removed; slid left
// first, or let go at once, nothing is sent and the file goes. With words in the
// composer, Send is back. ffmpeg here is a stand-in writing a file until told q.
func TestTheMicSendsAVoiceNoteWhileHeld(t *testing.T) {
	bin, run := t.TempDir(), t.TempDir()
	fake := "#!/bin/sh\nfor a; do out=$a; done\nprintf OggS-test > \"$out\"\nread -r k\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte(fake), 0o700); err != nil { // #nosec G306 -- a test's stand-in
		t.Fatal(err)
	}
	t.Cleanup(xdg.Reload) // after the variables are back
	t.Setenv("PATH", bin)
	t.Setenv("XDG_RUNTIME_DIR", run)
	xdg.Reload()

	k := &voiceKithd{}
	u := kithdUI(t, k)
	u.pal, u.current = themeOf(config.Config{}, config.Device{}), "!r"
	var r input.Router
	at := time.Unix(1000, 0)
	attach := new(widget.Clickable)
	frame := func(after time.Duration) {
		at = at.Add(after)
		u.mu.Lock()
		defer u.mu.Unlock()
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Now: at,
			Constraints: layout.Exact(image.Pt(400, 40)), Source: r.Source()}
		u.composerClicks(t.Context(), gtx, &u.composer, attach, "")
		gtx.Constraints.Min = image.Point{}
		u.layoutComposerActions(gtx, &u.composer, attach)
		r.Frame(gtx.Ops)
	}
	put := func(kind pointer.Kind, p f32.Point) {
		r.Queue(pointer.Event{Kind: kind, Source: pointer.Touch, Position: p})
	}
	mic := f32.Pt(385, 15)
	left := func() []os.DirEntry {
		entries, _ := os.ReadDir(run)
		return entries
	}

	frame(0)
	put(pointer.Press, mic)
	frame(0)
	if u.voice == nil {
		t.Fatalf("holding the mic recorded nothing; note %q", u.note)
	}
	frame(1500 * time.Millisecond)
	frame(1000 * time.Millisecond)
	put(pointer.Release, mic)
	frame(0)
	settled(t, u, "the voice note sent", func() bool { s, _ := k.took(); return len(s) == 1 && len(left()) == 0 })
	sent, data := k.took()
	if sent[0].GetVoiceMs() != 2500 || sent[0].GetRoomId() != "!r" || string(data[0]) != "OggS-test" {
		t.Errorf("sent %v with %q, want a 2.5s voice note of the recording", sent[0], data[0])
	}

	put(pointer.Press, mic)
	frame(0)
	frame(time.Second)
	put(pointer.Move, f32.Pt(mic.X-100, mic.Y))
	frame(0)
	if u.voice == nil || !u.voice.away {
		t.Fatal("sliding left did not mark the recording to cancel")
	}
	put(pointer.Release, f32.Pt(mic.X-100, mic.Y))
	frame(0)
	put(pointer.Press, mic)
	frame(0)
	frame(100 * time.Millisecond)
	put(pointer.Release, mic)
	frame(0)
	settled(t, u, "the dropped recordings removed", func() bool { return len(left()) == 0 && u.voice == nil })
	time.Sleep(50 * time.Millisecond) // a send would have gone by now
	if s, _ := k.took(); len(s) != 1 {
		t.Errorf("a slid or tapped mic sent %d notes, want none more", len(s)-1)
	}

	u.composer.SetText("hi")
	if u.wantsMic() {
		t.Error("with words in the composer the mic still shows")
	}
}
