package daemon_test

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"slices"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/daemon"
)

// LoadImage asking max_side answers the picture scaled to fit it, as a JPEG; asking
// none, the attachment's bytes as they are; and an attachment that is no picture is
// refused as an invalid argument, which kith-proxy keeps as having none.
func TestLoadImageAnswersAPreviewWhenAsked(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 800, 400))); err != nil {
		t.Fatal(err)
	}
	backend := &recording{image: b.Bytes()}
	_, h := attach(t, backend)
	c := daemon.Client(h.path)
	ask := func(side int32) (*connect.Response[v1.LoadImageResponse], error) {
		return c.LoadImage(t.Context(), connect.NewRequest(&v1.LoadImageRequest{
			RoomId: mx + "!a:example.org", EventId: mx + "$m:example.org", MaxSide: side,
		}))
	}
	res, err := ask(0)
	if err != nil || !slices.Equal(res.Msg.GetData(), backend.image) {
		t.Fatalf("LoadImage = %v; want the attachment's own bytes", err)
	}
	res, err = ask(80)
	if err != nil {
		t.Fatal(err)
	}
	got, err := jpeg.Decode(bytes.NewReader(res.Msg.GetData()))
	if err != nil || got.Bounds().Dx() != 80 || got.Bounds().Dy() != 40 {
		t.Fatalf("LoadImage with max_side 80 = %v, %v; want an 80×40 JPEG", got.Bounds(), err)
	}
	backend.image = []byte("%PDF-1.7")
	if _, err := ask(80); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("LoadImage with max_side of a PDF = %v, want invalid argument", err)
	}
	if res, err := ask(0); err != nil || string(res.Msg.GetData()) != "%PDF-1.7" {
		t.Errorf("LoadImage of a PDF = %v; want its bytes", err)
	}
}
