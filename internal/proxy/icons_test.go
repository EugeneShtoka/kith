package proxy

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
)

// iconBridge is a fakeBridge whose rails have icons, by profile, and the pictures it
// gives by icon: one it lacks answers none, one in failing fails. It counts those asked.
type iconBridge struct {
	*fakeBridge
	mu       sync.Mutex
	icons    map[string][]string
	pictures map[string]string
	failing  map[string]bool
	asked    map[string]int
}

func (b *iconBridge) Rail(ctx context.Context, r *connect.Request[v1.RailRequest]) (*connect.Response[v1.RailResponse], error) {
	res, err := b.fakeBridge.Rail(ctx, r)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, icon := range b.icons[r.Header().Get(profileHeader)] {
		res.Msg.Rows = append(res.Msg.Rows, &v1.RailRow{Icon: icon})
	}
	return res, nil
}

func (b *iconBridge) LoadPicture(_ context.Context, r *connect.Request[v1.LoadPictureRequest]) (*connect.Response[v1.LoadPictureResponse], error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	icon := r.Msg.GetPerson()
	b.asked[icon]++
	if b.failing[icon] {
		return nil, connect.NewError(connect.CodeInternal, errors.New("unreadable"))
	}
	return connect.NewResponse(&v1.LoadPictureResponse{Data: []byte(b.pictures[icon])}), nil
}

// change makes a change to b under its lock, and has profile's rail read again.
func (b *iconBridge) change(profile string, f func()) {
	b.mu.Lock()
	f()
	b.mu.Unlock()
	b.bumpRail(profile)
}

// Caches a derived result: the proxy keeps every profile's rail icons' pictures, each
// asked once, and serves them held; one failing or missing keeps no other from being
// kept and is asked again; one no rail names any more is dropped, one another profile
// still names is not.
func TestTheRailsIconsAreHeldOffline(t *testing.T) {
	t.Parallel()
	b := &iconBridge{
		fakeBridge: newFakeBridge(map[string][]string{"Home": {"!a"}, "Work": {"!c"}}, "Home", "Work"),
		icons:      map[string][]string{"Home": {"file:bad", "file:gone", "", "🏠", "file:home", "file:both"}, "Work": {"file:both", "file:work"}},
		pictures:   map[string]string{"file:bad": "bad", "file:home": "home", "file:both": "both", "file:work": "work"},
		failing:    map[string]bool{"file:bad": true},
		asked:      map[string]int{},
	}
	_, h := backendv1connect.NewBackendServiceHandler(b)
	r := &reachable{srv: httptest.NewServer(h)}
	t.Cleanup(r.srv.Close)
	path := filepath.Join(t.TempDir(), "proxy.db")
	store := openTestStore(t, path, newKey(t))
	t.Cleanup(func() { _ = store.Close() })
	serveProxyOf(t, r, store, path, true)
	view := heldView(t, store)
	// holds is whether the held proxy answers exactly the pictures want, by icon; ""
	// for one that is unavailable.
	holds := func(want map[string]string) func() error {
		return func() error {
			for icon, data := range want {
				res, err := view.LoadPicture(t.Context(), inProfile(&v1.LoadPictureRequest{Person: icon}, "Home"))
				switch {
				case data == "" && connect.CodeOf(err) != connect.CodeUnavailable:
					return fmt.Errorf("%s held: %s, want unavailable", icon, connect.CodeOf(err))
				case data != "" && err != nil:
					return fmt.Errorf("%s held: %w", icon, err)
				case data != "" && string(res.Msg.GetData()) != data:
					return fmt.Errorf("%s held = %q, want %q", icon, res.Msg.GetData(), data)
				}
			}
			return nil
		}
	}

	eventually(t, settle, "the icons kept but those the bridge does not give",
		holds(map[string]string{"file:bad": "", "file:gone": "", "file:home": "home", "file:both": "both", "file:work": "work"}))
	for name, req := range map[string]*v1.LoadPictureRequest{
		"a room's picture": {RoomId: "!a"}, "a person's": {RoomId: "!a", Person: "file:home"}, "no picture's name": {Person: "🏠"},
	} {
		if _, err := view.LoadPicture(t.Context(), inProfile(req, "Home")); connect.CodeOf(err) != connect.CodeUnavailable {
			t.Errorf("%s held: %v, want unavailable", name, err)
		}
	}

	b.change("Home", func() {
		b.icons["Home"] = []string{"file:bad", "file:gone", "file:new"}
		b.pictures["file:gone"], b.pictures["file:new"] = "back", "new"
		b.failing = nil
	})
	eventually(t, settle, "the icons as the rails name them now",
		holds(map[string]string{"file:bad": "bad", "file:gone": "back", "file:new": "new", "file:home": "", "file:both": "both", "file:work": "work"}))
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, icon := range []string{"file:home", "file:both", "file:work", "file:new"} {
		if b.asked[icon] != 1 {
			t.Errorf("%s asked %d times, want once", icon, b.asked[icon])
		}
	}
}
