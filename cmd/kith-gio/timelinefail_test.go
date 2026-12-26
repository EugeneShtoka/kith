//go:build gio

package main

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"gioui.org/widget"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	pc "github.com/EugeneShtoka/kith/internal/api/backend/v1/protoconv"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// failingTimeline refuses a room's newest page with code the first fails times, then
// answers one message.
type failingTimeline struct {
	backendv1connect.UnimplementedBackendServiceHandler
	code  connect.Code
	fails int
	mu    sync.Mutex
	asked int
}

func (k *failingTimeline) Timeline(context.Context, *connect.Request[v1.TimelineRequest]) (*connect.Response[v1.TimelineResponse], error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.asked++
	if k.asked <= k.fails {
		return nil, connect.NewError(k.code, nil)
	}
	page := domain.TimelinePage{Messages: []domain.Message{{ID: "$1", Body: "hi", Timestamp: time.Unix(1, 0)}}}
	return connect.NewResponse(&v1.TimelineResponse{Page: pc.TimelinePageToProto(page)}), nil
}

// A room whose messages do not load says so in its own pane, never over the window;
// out of reach (kith-proxy still held) it is asked again and fills once answered; any
// other refusal is not asked again.
func TestARoomThatFailsToLoadSaysSoAndIsAskedAgainOffline(t *testing.T) {
	for _, c := range []struct {
		name   string
		code   connect.Code
		filled bool
		asked  int
	}{
		{"out of reach, then answered", connect.CodeUnavailable, true, 2},
		{"refused", connect.CodeNotFound, false, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			k := &failingTimeline{code: c.code, fails: 1}
			u := kithdUI(t, k)
			u.timeline = timeline{
				room: "!r", loading: true, slots: map[string]int{}, pictures: map[string]string{},
				threads: map[domain.EventID][]domain.Thread{}, state: map[domain.EventID]*msgState{},
				reactions: map[domain.EventID][]domain.Reaction{}, threadBtns: map[domain.EventID]*widget.Clickable{},
				images: map[domain.EventID]*picture{},
			}
			u.current = "!r"
			u.fill(t.Context(), "!r")
			u.mu.Lock()
			defer u.mu.Unlock()
			if u.err != "" {
				t.Errorf("the window says %q over everything", u.err)
			}
			if got := len(u.timeline.msgs) > 0; got != c.filled {
				t.Errorf("filled %v, want %v (room says %q)", got, c.filled, u.timeline.err)
			}
			if c.filled == (u.timeline.err != "") {
				t.Errorf("the room says %q", u.timeline.err)
			}
			if !c.filled && !strings.Contains(u.timeline.err, "timeline") {
				t.Errorf("the room says %q, want why", u.timeline.err)
			}
			if k.asked != c.asked {
				t.Errorf("asked %d times, want %d", k.asked, c.asked)
			}
		})
	}
}
