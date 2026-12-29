//go:build gio

package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"gioui.org/app"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget/material"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
)

// linkBackend is a stand-in kithd whose LoadPicture gives each call to calls and
// answers what comes back on its channel: a picture, or none for out of reach.
type linkBackend struct {
	backendv1connect.UnimplementedBackendServiceHandler
	calls chan chan []byte
}

func (b *linkBackend) LoadPicture(ctx context.Context, _ *connect.Request[v1.LoadPictureRequest]) (*connect.Response[v1.LoadPictureResponse], error) {
	answer := make(chan []byte)
	b.calls <- answer
	select {
	case data := <-answer:
		if data == nil {
			return nil, connect.NewError(connect.CodeUnavailable, errors.New("out of reach"))
		}
		return connect.NewResponse(&v1.LoadPictureResponse{Data: data}), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// A picture asked for before the bridge was reached is asked for again once it is, whether
// that ask had failed by then or fails after; one there already is not.
func TestAPictureRefusedOfflineIsFetchedOnceAttached(t *testing.T) {
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	for _, failsAfter := range []bool{false, true} {
		b := &linkBackend{calls: make(chan chan []byte, 8)}
		path := filepath.Join(t.TempDir(), "s")
		var lc net.ListenConfig
		ln, err := lc.Listen(t.Context(), "unix", path)
		if err != nil {
			t.Fatal(err)
		}
		mux := http.NewServeMux()
		mux.Handle(backendv1connect.NewBackendServiceHandler(b))
		srv := &http.Server{Handler: mux, ReadHeaderTimeout: time.Minute}
		go func() { _ = srv.Serve(ln) }()
		t.Cleanup(func() { _ = srv.Close() })
		u := newUI(new(app.Window), daemon.NewRemote(path), true, themeOf(config.Config{}, config.Device{}), config.Device{}, "")
		u.th = material.NewTheme()
		icon := face{person: "file:x"}
		draw := func() bool {
			u.mu.Lock()
			defer u.mu.Unlock()
			gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(24, 24))}
			_, ok := u.layoutPicture(t.Context(), gtx, icon, 24)
			return ok
		}
		// settled waits for the picture held now to have been answered.
		settled := func() {
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
				u.mu.Lock()
				p := u.faces[icon]
				done := p.ok || p.err != nil
				u.mu.Unlock()
				if done {
					return
				}
				if time.Now().After(deadline) {
					t.Fatal("the picture was never answered")
				}
			}
		}
		next := func() chan []byte {
			select {
			case c := <-b.calls:
				return c
			case <-time.After(10 * time.Second):
				t.Fatalf("fails after attaching %v: the picture was not asked for", failsAfter)
				return nil
			}
		}

		draw()
		first := next()
		if !failsAfter {
			first <- nil
			settled()
		}
		u.attached(t.Context(), true)
		if draw() {
			t.Error("a picture drawn before any came")
		}
		second := next()
		if failsAfter {
			first <- nil
		}
		second <- data.Bytes()
		settled()
		u.attached(t.Context(), true)
		if !draw() {
			t.Errorf("fails after attaching %v: the picture there is not drawn", failsAfter)
		}
		if len(b.calls) != 0 {
			t.Error("a picture there already was asked for again")
		}
	}
}
