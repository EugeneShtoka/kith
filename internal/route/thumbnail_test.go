package route

import (
	"context"
	"slices"
	"testing"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// thumbnailing is a network that hands over videos' thumbnails.
type thumbnailing struct {
	*fake
	thumb []byte
}

func (t *thumbnailing) LoadThumbnail(context.Context, domain.RoomID, domain.EventID) ([]byte, error) {
	return t.thumb, nil
}

// A thumbnail is asked of the room's network when it hands them over; a network that
// hands over none answers nil, so the attachment's own bytes are its picture.
func TestAThumbnailIsAskedOnlyOfANetworkThatHasThem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, _, _ := twoNetworks(t)
	if got, err := r.LoadThumbnail(ctx, whatsappRoomID, "whatsapp:44881234567/3EB0"); got != nil || err != nil {
		t.Errorf("a network with no thumbnails = %q, %v; want nil, nil", got, err)
	}
	wa := &thumbnailing{fake: newFake("whatsapp"), thumb: []byte("jpeg")}
	r = routed(newFakeMatrix(), map[domain.Protocol]Adapter{domain.ProtocolWhatsApp: wa})
	if got, err := r.LoadThumbnail(ctx, whatsappRoomID, "whatsapp:44881234567/3EB0"); !slices.Equal(got, wa.thumb) || err != nil {
		t.Errorf("a network with thumbnails = %q, %v; want its thumbnail", got, err)
	}
}
