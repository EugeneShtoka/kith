//go:build gio

package main

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"gioui.org/app"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
)

// sendsBridge is a bridge that hands on each draft it is sent.
type sendsBridge struct {
	backendv1connect.UnimplementedBackendServiceHandler
	got chan *v1.Draft
}

func (s sendsBridge) Send(_ context.Context, r *connect.Request[v1.SendRequest]) (*connect.Response[v1.SendResponse], error) {
	s.got <- r.Msg.GetDraft()
	return connect.NewResponse(&v1.SendResponse{}), nil
}

// With [composer] markdown off, every message the composer sends goes as plain text, as
// the terminal client's do: typed, /me, and /plain; with it on, only /plain does.
func TestTheComposerSendsPlainWhenMarkdownIsOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	bridge := sendsBridge{got: make(chan *v1.Draft, 1)}
	mux := http.NewServeMux()
	mux.Handle(backendv1connect.NewBackendServiceHandler(bridge))
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: time.Minute}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	var dev config.Device
	dev.Keys.FillDefaults()
	u := newUI(new(app.Window), daemon.NewRemote(path), true, themeOf(config.Config{}, dev), dev, filepath.Join(t.TempDir(), "device.toml"))
	u.current = "!r"
	for _, markdown := range []bool{true, false} {
		for _, typed := range []string{"a *word*", "/me waves", "/plain a *word*"} {
			u.markdown = markdown
			u.composer.SetText(typed)
			u.submit(t.Context(), &u.composer, "")
			select {
			case d := <-bridge.got:
				if want := !markdown || typed == "/plain a *word*"; d.GetPlain() != want {
					t.Errorf("markdown %v, typed %q: sent plain %v, want %v", markdown, typed, d.GetPlain(), want)
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("markdown %v, typed %q: nothing sent", markdown, typed)
			}
		}
	}
}
