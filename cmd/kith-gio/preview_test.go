//go:build gio

package main

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
)

// imageKithd answers LoadImage as kith-proxy does: the whole picture with code, or
// (code Unavailable, the bridge out of reach) its preview when the call asks a size.
type imageKithd struct {
	backendv1connect.UnimplementedBackendServiceHandler
	whole   connect.Code // 0: the whole picture loads
	preview bool         // a preview is kept
	mu      sync.Mutex
	asked   []int32 // each call's max_side
}

func (k *imageKithd) LoadImage(_ context.Context, r *connect.Request[v1.LoadImageRequest]) (*connect.Response[v1.LoadImageResponse], error) {
	k.mu.Lock()
	k.asked = append(k.asked, r.Msg.GetMaxSide())
	k.mu.Unlock()
	side := 64
	if r.Msg.GetMaxSide() > 0 {
		if !k.preview {
			return nil, connect.NewError(connect.CodeUnavailable, nil)
		}
		side = 16
	} else if k.whole != 0 {
		return nil, connect.NewError(k.whole, nil)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, side, side))); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&v1.LoadImageResponse{Data: b.Bytes()}), nil
}

// A picture that does not load whole because the bridge is out of reach is drawn from
// the preview kith-proxy keeps, asked at the desktop's size; any other failure, or no
// preview kept, leaves it failed; a whole picture asks no preview.
func TestAPictureOfflineIsDrawnFromItsPreview(t *testing.T) {
	for _, c := range []struct {
		name    string
		whole   connect.Code
		preview bool
		ok      bool
		drawn   bool // drawn from the preview
		asked   []int32
	}{
		{"whole", 0, true, true, false, []int32{0}},
		{"offline, kept", connect.CodeUnavailable, true, true, true, []int32{0, previewSide}},
		{"offline, none kept", connect.CodeUnavailable, false, false, false, []int32{0, previewSide}},
		{"refused", connect.CodeNotFound, true, false, false, []int32{0}},
	} {
		t.Run(c.name, func(t *testing.T) {
			k := &imageKithd{whole: c.whole, preview: c.preview}
			u := kithdUI(t, k)
			u.imageSlots = make(chan struct{}, 1)
			p := new(picture)
			u.loadImage(t.Context(), "matrix:!r:x", "$e", p, 360, 300, false)
			if p.ok != c.ok || p.preview != c.drawn {
				t.Errorf("ok %v preview %v (err %v), want ok %v preview %v", p.ok, p.preview, p.err, c.ok, c.drawn)
			}
			if c.drawn && p.op.Size() != image.Pt(16, 16) {
				t.Errorf("drawn at %v, want the preview's 16×16", p.op.Size())
			}
			if !slices.Equal(k.asked, c.asked) {
				t.Errorf("asked %v, want %v", k.asked, c.asked)
			}
		})
	}
}

// A video's poster is its preview alone, the thumbnail kithd scales: the video itself is
// never asked; with none (the network has no thumbnail, or offline) it stays undrawn,
// for the ▶ button.
func TestAVideosPosterAsksOnlyItsPreview(t *testing.T) {
	for _, kept := range []bool{true, false} {
		k := &imageKithd{preview: kept}
		u := kithdUI(t, k)
		u.imageSlots = make(chan struct{}, 1)
		p := new(picture)
		u.loadImage(t.Context(), "matrix:!r:x", "$v", p, 360, 300, true)
		if p.ok != kept || !slices.Equal(k.asked, []int32{previewSide}) {
			t.Errorf("thumbnail kept %v: ok %v (err %v) after asking %v, want ok %v after only the preview", kept, p.ok, p.err, k.asked, kept)
		}
	}
}
