//go:build gio

package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"gioui.org/app"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	pc "github.com/EugeneShtoka/kith/internal/api/backend/v1/protoconv"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// history is a stand-in kithd for one room: the network holds every message, the cache
// those from cachedFrom on; it counts the reads of each.
type history struct {
	backendv1connect.UnimplementedBackendServiceHandler
	all        []domain.Message
	cachedFrom int

	mu              sync.Mutex
	around, network int
}

func (h *history) MessagesAround(_ context.Context, r *connect.Request[v1.MessagesAroundRequest]) (*connect.Response[v1.MessagesAroundResponse], error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.around++
	cache := h.all[h.cachedFrom:]
	i := slices.IndexFunc(cache, func(m domain.Message) bool { return string(m.ID) == r.Msg.GetEventId() })
	if i < 0 {
		return connect.NewResponse(&v1.MessagesAroundResponse{}), nil // not cached
	}
	from := max(0, i-int(r.Msg.GetBefore()))
	return connect.NewResponse(&v1.MessagesAroundResponse{Messages: pc.MessagesToProto(cache[from : i+1])}), nil
}

// Timeline pages back from a token that is an index into all.
func (h *history) Timeline(_ context.Context, r *connect.Request[v1.TimelineRequest]) (*connect.Response[v1.TimelineResponse], error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.network++
	end, err := strconv.Atoi(r.Msg.GetFrom())
	if err != nil {
		return nil, err
	}
	start := max(0, end-int(r.Msg.GetLimit()))
	next := ""
	if start > 0 {
		next = strconv.Itoa(start)
	}
	page := domain.TimelinePage{Messages: h.all[start:end], Next: next}
	return connect.NewResponse(&v1.TimelineResponse{Page: pc.TimelinePageToProto(page)}), nil
}

// A jump reads the cache back to its message in pages of cachedPage, and the network's
// pages only once the cache is read out; a message in neither says it is gone.
func TestAJumpReadsTheCacheBackBeforeTheNetwork(t *testing.T) {
	const total, held = 9000, 50
	all := make([]domain.Message, total)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range all {
		all[i] = domain.Message{ID: domain.EventID(fmt.Sprintf("$%d", i)), Body: "m", Timestamp: base.Add(time.Duration(i) * time.Second)}
	}
	for _, tc := range []struct {
		name                  string
		cachedFrom            int
		jump                  domain.EventID
		wantAround, wantPages int
		wantGone              bool
	}{
		// 8950 to read back: five cached pages, the last reaching $0.
		{"cached", 0, "$0", 5, 0, false},
		{"cached, near", 0, "$8000", 1, 0, false},
		// The cache from $6000: two pages reach it, a third finds nothing new; then the
		// network from the held page's token, 500 at a time, down to $100.
		{"older than the cache", 6000, "$100", 3, 18, false},
		{"in neither", 6000, "$nope", 3, 18, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &history{all: all, cachedFrom: tc.cachedFrom}
			path := filepath.Join(t.TempDir(), "s")
			var lc net.ListenConfig
			ln, err := lc.Listen(t.Context(), "unix", path)
			if err != nil {
				t.Fatal(err)
			}
			mux := http.NewServeMux()
			mux.Handle(backendv1connect.NewBackendServiceHandler(h))
			srv := &http.Server{Handler: mux, ReadHeaderTimeout: time.Minute}
			go func() { _ = srv.Serve(ln) }()
			t.Cleanup(func() { _ = srv.Close() })

			u := &ui{w: new(app.Window), backend: daemon.NewRemote(path)}
			u.timeline = timeline{room: "!r", msgs: slices.Clone(all[total-held:]), next: strconv.Itoa(total - held)}
			u.current = "!r"
			u.jumpTo(t.Context(), "!r", tc.jump)
			deadline := time.Now().Add(30 * time.Second)
			for {
				u.mu.Lock()
				if tl := &u.timeline; !tl.loading {
					tl.shown = tl.shown[:0] // as layoutTimeline lists them
					for i := range tl.msgs {
						if isMain(tl.msgs[i]) {
							tl.shown = append(tl.shown, i)
						}
					}
					u.seek(t.Context())
				}
				done := u.timeline.jump == ""
				u.mu.Unlock()
				if done {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the jump never ended")
				}
				time.Sleep(time.Millisecond)
			}
			if h.around != tc.wantAround || h.network != tc.wantPages {
				t.Errorf("read the cache %d times and the network %d; want %d and %d", h.around, h.network, tc.wantAround, tc.wantPages)
			}
			if gone := strings.Contains(u.note, "no longer cached"); gone != tc.wantGone {
				t.Errorf("note %q, want gone %v", u.note, tc.wantGone)
			}
			if !tc.wantGone && u.timeline.sel != tc.jump {
				t.Errorf("selected %q, want %q", u.timeline.sel, tc.jump)
			}
		})
	}
}
