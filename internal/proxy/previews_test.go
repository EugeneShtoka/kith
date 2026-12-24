package proxy

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
)

// pictureBridge is f answering LoadImage as kithd does: the attachment, or with
// max_side its preview, named by the message and the attachment's name; a picture
// named bad.* is no picture kithd reads, one named flaky.* fails to download. It counts
// the previews asked, by event.
type pictureBridge struct {
	*fakeBridge
	asked sync.Map // event → *int
	mu    sync.Mutex
}

func (b *pictureBridge) LoadImage(_ context.Context, r *connect.Request[v1.LoadImageRequest]) (*connect.Response[v1.LoadImageResponse], error) {
	b.fakeBridge.mu.Lock()
	var media *v1.Media
	for _, msgs := range b.msgs {
		if i := slices.IndexFunc(msgs, func(m *v1.Message) bool { return m.GetId() == r.Msg.GetEventId() }); i >= 0 {
			media = msgs[i].GetMedia()
		}
	}
	b.fakeBridge.mu.Unlock()
	if media == nil {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no such message"))
	}
	if r.Msg.GetMaxSide() <= 0 {
		return connect.NewResponse(&v1.LoadImageResponse{Data: []byte("whole:" + media.GetName())}), nil
	}
	b.mu.Lock()
	n, _ := b.asked.LoadOrStore(r.Msg.GetEventId(), new(int))
	*n.(*int)++
	b.mu.Unlock()
	switch {
	case media.GetType() != "image" || strings.HasPrefix(media.GetName(), "bad."):
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("not a picture"))
	case strings.HasPrefix(media.GetName(), "flaky."):
		return nil, connect.NewError(connect.CodeInternal, errors.New("the network failed the download"))
	}
	return connect.NewResponse(&v1.LoadImageResponse{Data: []byte(previewOfBridge(r.Msg.GetEventId(), media.GetName()))}), nil
}

func previewOfBridge(event, name string) string { return "preview:" + event + ":" + name }

// previewsAsked is how many previews of event were asked.
func (b *pictureBridge) previewsAsked(event string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n, ok := b.asked.Load(event)
	if !ok {
		return 0
	}
	return *n.(*int)
}

// postMedia is a message in room carrying media; its event ID.
func (f *fakeBridge) postMedia(room string, media *v1.Media) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids++
	m := &v1.Message{
		Id: fmt.Sprintf("$%d", f.ids), RoomId: room, Sender: "@alice:x", Media: media,
		Timestamp: timestamppb.New(time.UnixMilli(int64(1_700_000_000_000 + f.ids*1000))),
	}
	f.msgs[room] = append(f.msgs[room], m)
	f.changes = append(f.changes, m)
	f.changedAt = append(f.changedAt, time.Now())
	f.ring()
	return m.GetId()
}

// replaceMedia is an edit replacing the attachment of room's message id.
func (f *fakeBridge) replaceMedia(room, id string, media *v1.Media) {
	f.mu.Lock()
	defer f.mu.Unlock()
	msgs := f.msgs[room]
	i := slices.IndexFunc(msgs, func(m *v1.Message) bool { return m.GetId() == id })
	m := &v1.Message{Id: id, RoomId: room, Sender: msgs[i].GetSender(), Media: media, Timestamp: msgs[i].GetTimestamp(), Edited: true}
	msgs[i] = m
	f.changes = append(f.changes, m)
	f.changedAt = append(f.changedAt, time.Now())
	f.ring()
}

func picture(name string) *v1.Media { return &v1.Media{Type: "image", Name: name, Mime: "image/jpeg"} }

// previewHeld is the preview c, the proxy held, answers in profile for room's event.
func previewHeld(ctx context.Context, c backendv1connect.BackendServiceClient, profile, room, event string, side int32) (string, error) {
	res, err := c.LoadImage(ctx, inProfile(&v1.LoadImageRequest{RoomId: room, EventId: event, MaxSide: side}, profile))
	if err != nil {
		return "", err
	}
	return string(res.Msg.GetData()), nil
}

// Caches a derived result, enforces scope: the proxy fetches a preview of every picture
// it holds and serves it held, only when asked with max_side, only in a profile holding
// the room; a picture an edit replaced is fetched again; what is no picture, or that
// kithd cannot preview, is not asked for again and again.
func TestThePicturesHeldArePreviewedAndServedOffline(t *testing.T) {
	t.Parallel()
	f := newFakeBridge(map[string][]string{"Home": {"!a"}, "Work": {"!c"}}, "Home", "Work")
	b := &pictureBridge{fakeBridge: f}
	photo := f.postMedia("!a", picture("photo.jpg"))
	work := f.postMedia("!c", picture("work.jpg"))
	clip := f.postMedia("!a", &v1.Media{Type: "video", Name: "clip.mp4"})
	bad := f.postMedia("!a", picture("bad.svg"))
	flaky := f.postMedia("!a", picture("flaky.jpg"))
	_, h := backendv1connect.NewBackendServiceHandler(b)
	r := &reachable{srv: httptest.NewServer(h)}
	t.Cleanup(r.srv.Close)
	path := filepath.Join(t.TempDir(), "proxy.db")
	store := openTestStore(t, path, newKey(t))
	t.Cleanup(func() { _ = store.Close() })
	serveProxyOf(t, r, store, path, true)
	view := heldView(t, store)
	ctx := t.Context()

	eventually(t, settle, "both pictures previewed", func() error {
		for _, p := range []struct{ profile, room, event, name string }{{"Home", "!a", photo, "photo.jpg"}, {"Work", "!c", work, "work.jpg"}} {
			got, err := previewHeld(ctx, view, p.profile, p.room, p.event, previewSide)
			if err != nil || got != previewOfBridge(p.event, p.name) {
				return fmt.Errorf("%s's preview held = %q, %w", p.event, got, err)
			}
		}
		if b.previewsAsked(bad) == 0 || b.previewsAsked(flaky) == 0 {
			return errors.New("the pictures kithd cannot preview not asked yet")
		}
		return nil
	})
	if _, err := previewHeld(ctx, view, "Home", "!c", work, previewSide); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("Home asked for Work's picture held: %v, want not found", err)
	}
	if got, err := previewHeld(ctx, view, "Home", "!a", photo, 0); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Errorf("the whole picture asked held = %q, %v; want unavailable: only its preview is held", got, err)
	}
	for _, event := range []string{bad, flaky} {
		if _, err := previewHeld(ctx, view, "Home", "!a", event, previewSide); connect.CodeOf(err) != connect.CodeUnavailable {
			t.Errorf("%s, which kithd cannot preview, held: %v, want unavailable", event, err)
		}
	}

	f.replaceMedia("!a", photo, picture("other.jpg"))
	eventually(t, settle, "the replaced picture previewed again", func() error {
		got, err := previewHeld(ctx, view, "Home", "!a", photo, previewSide)
		if err != nil || got != previewOfBridge(photo, "other.jpg") {
			return fmt.Errorf("%s's preview held = %q, %w", photo, got, err)
		}
		return nil
	})
	time.Sleep(3 * retryAfter) // passes enough to ask again what is asked again and again
	for event, want := range map[string]int{clip: 0, bad: 1, flaky: 1, photo: 2, work: 1} {
		if got := b.previewsAsked(event); got != want {
			t.Errorf("%s's preview asked %d times, want %d", event, got, want)
		}
	}
}
