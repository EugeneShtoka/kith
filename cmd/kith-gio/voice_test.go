//go:build gio && !android

package main

import (
	"context"
	"image"
	"os"
	"path/filepath"
	"slices"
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

// Send held offers Voice note beside Send later; chosen, it records until Send, which
// sends the recording as a voice note its length long and removes its file, or ✕,
// which drops it; Send pressed at once drops it as a slip. Send stays Send throughout,
// and a tap with words sends them. ffmpeg here is a stand-in writing a file until told q.
func TestVoiceNoteIsInSendsMenu(t *testing.T) {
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
	send := f32.Pt(385, 15) // the row's right end
	left := func() []os.DirEntry {
		entries, _ := os.ReadDir(run)
		return entries
	}
	labels := func() []string {
		var out []string
		for _, n := range r.AppendSemantics(nil) {
			out = append(out, n.Desc.Label+n.Desc.Description)
		}
		return out
	}
	record := func() {
		t.Helper()
		put(pointer.Press, send)
		frame(0)
		frame(holdTime)
		put(pointer.Release, send)
		frame(0)
		if !u.sendMenu || !slices.Contains(labels(), "Voice note") || !slices.Contains(labels(), "Send later") {
			t.Fatalf("Send held offers %q", labels())
		}
		u.voiceBtn.Click()
		frame(0)
		if u.voice == nil || u.sendMenu || !slices.Contains(labels(), "Send") {
			t.Fatalf("Voice note: recording %v, menu %v, labels %q; note %q", u.voice != nil, u.sendMenu, labels(), u.note)
		}
	}
	tapSend := func() {
		put(pointer.Press, send)
		put(pointer.Release, send)
		frame(0)
		frame(0)
	}

	frame(0)
	record()
	frame(1500 * time.Millisecond)
	frame(1000 * time.Millisecond)
	tapSend()
	settled(t, u, "the voice note sent", func() bool { s, _ := k.took(); return len(s) == 1 && len(left()) == 0 })
	sent, data := k.took()
	if sent[0].GetVoiceMs() != 2500 || sent[0].GetRoomId() != "!r" || string(data[0]) != "OggS-test" {
		t.Errorf("sent %v with %q, want a 2.5s voice note of the recording", sent[0], data[0])
	}

	record()
	frame(time.Second)
	u.voiceDrop.Click()
	frame(0)
	record()
	tapSend()
	settled(t, u, "the dropped recordings removed", func() bool { return len(left()) == 0 && u.voice == nil })
	time.Sleep(50 * time.Millisecond) // a send would have gone by now
	if s, _ := k.took(); len(s) != 1 {
		t.Errorf("a dropped or slipped note sent %d more", len(s)-1)
	}

	u.composer.SetText("hi")
	tapSend()
	if u.composer.Text() != "" || u.voice != nil {
		t.Errorf("a tap on Send with words left %q, recording %v", u.composer.Text(), u.voice != nil)
	}
}
