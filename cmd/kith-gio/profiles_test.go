//go:build gio

package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"gioui.org/app"
	"gioui.org/widget"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// profiled is a stand-in kithd that stores each draft written, noting the profile each
// request named. A write it is told to hold waits for release; failing, it refuses all.
type profiled struct {
	backendv1connect.UnimplementedBackendServiceHandler
	failing bool
	hold    chan struct{} // closed to answer the held write; nil holds none
	held    chan struct{} // closed once the held write has arrived

	mu      sync.Mutex
	holding bool     // the first write is held
	writes  []string // "profile room body"
	reads   []string // the profile each read of the drafts named
}

func (p *profiled) ReplaceDraft(_ context.Context, r *connect.Request[v1.ReplaceDraftRequest]) (*connect.Response[v1.ReplaceDraftResponse], error) {
	if p.failing {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("down"))
	}
	p.mu.Lock()
	first := !p.holding && p.hold != nil
	p.holding = p.holding || first
	p.mu.Unlock()
	if first {
		close(p.held)
		<-p.hold
	}
	d := r.Msg.GetDraft()
	p.mu.Lock()
	p.writes = append(p.writes, r.Header().Get("Kith-Profile")+" "+d.GetRoomId()+" "+d.GetBody())
	p.mu.Unlock()
	return connect.NewResponse(&v1.ReplaceDraftResponse{Saved: true, Stored: r.Msg.GetDraft()}), nil
}

func (p *profiled) Drafts(_ context.Context, r *connect.Request[v1.DraftsRequest]) (*connect.Response[v1.DraftsResponse], error) {
	p.mu.Lock()
	p.reads = append(p.reads, r.Header().Get("Kith-Profile"))
	p.mu.Unlock()
	return connect.NewResponse(&v1.DraftsResponse{}), nil
}

// A move to another profile writes every draft not yet stored in the profile it was
// typed in, a write already on the wire too, before kithd is asked for the new one, which
// the device then remembers; a draft that cannot be written keeps the window where it is.
func TestAMoveWritesTheDraftsInTheProfileLeft(t *testing.T) {
	for _, tc := range []struct {
		name   string
		onWire bool // a write of the open room's draft is on the wire as the move starts
		fail   bool
		writes []string
		moved  bool
	}{
		{"typed, not yet written", false, false, []string{"Home !r typed", "Home !s aside"}, true},
		// The write on the wire says "typed"; the words since go once it is answered.
		{"a write on the wire", true, false, []string{"Home !r typed", "Home !r typed more", "Home !s aside"}, true},
		{"kithd refuses drafts", false, true, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := &profiled{failing: tc.fail}
			if tc.onWire {
				k.hold, k.held = make(chan struct{}), make(chan struct{})
			}
			path := filepath.Join(t.TempDir(), "s")
			var lc net.ListenConfig
			ln, err := lc.Listen(t.Context(), "unix", path)
			if err != nil {
				t.Fatal(err)
			}
			mux := http.NewServeMux()
			mux.Handle(backendv1connect.NewBackendServiceHandler(k))
			srv := &http.Server{Handler: mux, ReadHeaderTimeout: time.Minute}
			go func() { _ = srv.Serve(ln) }()
			t.Cleanup(func() { _ = srv.Close() })

			backend := daemon.NewRemote(path)
			backend.UseProfile("Home")
			devicePath := filepath.Join(t.TempDir(), "device.toml")
			u := &ui{
				w: new(app.Window), backend: backend, drafts: newDrafts(), devicePath: devicePath,
				mentions: map[*widget.Editor][]domain.Mention{},
				profiles: profileMenu{names: []string{"Home", "Work"}, current: "Home", switching: "Work"},
			}
			u.current = "!r"
			u.composer.SetText("typed")
			u.drafts.local[place{room: "!s"}] = domain.StoredDraft{RoomID: "!s", Body: "aside"}
			if tc.onWire {
				u.mu.Lock()
				u.writeDraft(t.Context(), u.composition(place{room: "!r"}))
				u.mu.Unlock()
				<-k.held
				u.composer.SetText("typed more")
			}

			left := false
			followed := make(chan struct{})
			written := 0 // the drafts stored as the stream reader is told to end
			leave := func() {
				k.mu.Lock()
				left, written = true, len(k.writes)
				k.mu.Unlock()
				close(followed)
			}
			result := make(chan bool)
			var dev config.Device
			go func() {
				var ok bool
				dev, ok = u.moveTo(t.Context(), "Work", leave, followed)
				result <- ok
			}()
			if tc.onWire {
				close(k.hold)
			}
			moved := <-result

			if moved != tc.moved || left != tc.moved {
				t.Fatalf("moved %v, left %v; want %v", moved, left, tc.moved)
			}
			k.mu.Lock()
			writes := slices.Sorted(slices.Values(k.writes)) // the places are written at once
			k.mu.Unlock()
			if !slices.Equal(writes, tc.writes) {
				t.Errorf("writes %q, want %q", writes, tc.writes)
			}
			if tc.moved && written != len(tc.writes) {
				t.Errorf("the window left with %d drafts written, want %d", written, len(tc.writes))
			}
			if _, err = backend.Drafts(t.Context()); err != nil {
				t.Fatal(err)
			}
			want, remembered := "Home", ""
			if tc.moved {
				want, remembered = "Work", "Work"
			}
			if got := k.reads[len(k.reads)-1]; got != want {
				t.Errorf("a request after the move named %q, want %q", got, want)
			}
			stored, err := config.LoadDevice(devicePath)
			if err != nil {
				t.Fatal(err)
			}
			if stored.ProfileInUse != remembered || dev.ProfileInUse != remembered {
				t.Errorf("profile_in_use %q (returned %q), want %q", stored.ProfileInUse, dev.ProfileInUse, remembered)
			}
			if !tc.moved && (u.profiles.switching != "" || u.note == "") {
				t.Errorf("switching %q, note %q: want the window back, saying why", u.profiles.switching, u.note)
			}
		})
	}
}

// A window closing writes every draft not yet stored, the one being typed too; a bridge
// that does not answer keeps it no longer than closeWait.
func TestClosingWritesTheDraftsNotStored(t *testing.T) {
	for _, tc := range []struct {
		name     string
		silent   bool // the bridge's socket is never served
		writes   []string
		inBounds time.Duration
	}{
		{"the bridge answers", false, []string{"Home !r typed", "Home !s aside"}, time.Second},
		{"the bridge is silent", true, nil, closeWait + time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := &profiled{}
			path := filepath.Join(t.TempDir(), "s")
			var lc net.ListenConfig
			ln, err := lc.Listen(t.Context(), "unix", path)
			if err != nil {
				t.Fatal(err)
			}
			mux := http.NewServeMux()
			mux.Handle(backendv1connect.NewBackendServiceHandler(k))
			srv := &http.Server{Handler: mux, ReadHeaderTimeout: time.Minute}
			if tc.silent { // nothing accepts: each write waits on its connection
				t.Cleanup(func() { _ = ln.Close() })
			} else {
				go func() { _ = srv.Serve(ln) }()
				t.Cleanup(func() { _ = srv.Close() })
			}

			backend := daemon.NewRemote(path)
			backend.UseProfile("Home")
			u := &ui{
				w: new(app.Window), backend: backend, drafts: newDrafts(),
				mentions: map[*widget.Editor][]domain.Mention{},
			}
			u.current = "!r"
			u.composer.SetText("typed")
			u.drafts.local[place{room: "!s"}] = domain.StoredDraft{RoomID: "!s", Body: "aside"}

			start := time.Now()
			u.closing(t.Context())
			if took := time.Since(start); took > tc.inBounds {
				t.Errorf("closing took %v, want under %v", took, tc.inBounds)
			}
			k.mu.Lock()
			writes := slices.Sorted(slices.Values(k.writes))
			k.mu.Unlock()
			if !slices.Equal(writes, tc.writes) {
				t.Errorf("writes %q, want %q", writes, tc.writes)
			}
		})
	}
}
