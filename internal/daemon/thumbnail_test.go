package daemon_test

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"image/png"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"

	"github.com/EugeneShtoka/kith/internal/api"
	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/apitest"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// thumbnailed is a backend whose network hands over videos' thumbnails, counting what
// is fetched.
type thumbnailed struct {
	apitest.Nop
	whole, thumb []byte
	thumbErr     error
	loads        atomic.Int32
}

func (b *thumbnailed) LoadImage(context.Context, domain.RoomID, domain.EventID) ([]byte, error) {
	b.loads.Add(1)
	return b.whole, nil
}

func (b *thumbnailed) LoadThumbnail(context.Context, domain.RoomID, domain.EventID) ([]byte, error) {
	return b.thumb, b.thumbErr
}

// A video's preview is its network's thumbnail scaled, and the video is never fetched
// for it: one without a thumbnail is refused as having no picture, and the network off
// is said as the error it is, never as no picture (which kith-proxy would keep). An attachment that is no video (nil) is previewed from its
// own bytes, and LoadImage asking no preview is the attachment as it is.
func TestAVideosPreviewIsItsThumbnailNeverTheVideo(t *testing.T) {
	t.Parallel()
	picture := func(w, h int) []byte {
		var b bytes.Buffer
		if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, w, h))); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	backend := &thumbnailed{whole: []byte("a whole mp4"), thumb: picture(90, 160)}
	_, h := attach(t, backend)
	c := daemon.Client(h.path)
	ask := func(side int32) (*connect.Response[v1.LoadImageResponse], error) {
		return c.LoadImage(t.Context(), connect.NewRequest(&v1.LoadImageRequest{
			RoomId: mx + "!a:example.org", EventId: mx + "$m:example.org", MaxSide: side,
		}))
	}
	res, err := ask(40)
	if err != nil {
		t.Fatal(err)
	}
	got, err := jpeg.Decode(bytes.NewReader(res.Msg.GetData()))
	if err != nil || got.Bounds().Dx() != 22 || got.Bounds().Dy() != 40 {
		t.Fatalf("a video's preview at 40 = %v, %v; want its thumbnail as a 22×40 JPEG", got.Bounds(), err)
	}
	if n := backend.loads.Load(); n != 0 {
		t.Errorf("the video fetched %d times for its preview", n)
	}

	backend.thumb, backend.thumbErr = nil, domain.ErrNoThumbnail
	if _, err := ask(40); connect.CodeOf(err) != connect.CodeInvalidArgument || backend.loads.Load() != 0 {
		t.Errorf("a video without a thumbnail = %v after %d fetches; want invalid argument, none", err, backend.loads.Load())
	}
	backend.thumbErr = api.ErrNetworkOff
	if _, err := ask(40); err == nil || connect.CodeOf(err) == connect.CodeInvalidArgument || backend.loads.Load() != 0 {
		t.Errorf("a thumbnail with the network off = %v after %d fetches; want its error, not no picture, and none", err, backend.loads.Load())
	}

	backend.thumbErr, backend.whole = nil, picture(400, 200)
	if res, err := ask(40); err != nil || len(res.Msg.GetData()) == 0 || backend.loads.Load() != 1 {
		t.Errorf("a picture's preview = %v after %d fetches; want it from the picture", err, backend.loads.Load())
	}
	backend.thumb = picture(10, 10)
	if res, err := ask(0); err != nil || !bytes.Equal(res.Msg.GetData(), backend.whole) {
		t.Errorf("no preview asked = %v; want the attachment as it is, never its thumbnail", err)
	}
}
