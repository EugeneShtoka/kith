package whatsapp

import (
	"context"
	"errors"
	"slices"
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// A video's thumbnail is the JPEG its sender's phone put in the message, kept with its
// source, so it loads with nothing connected; a video sent without one has none, and a
// photo's preview is the photo itself (nil).
func TestAVideosThumbnailComesWithItsMessage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	account := Account{Name: "home", Digits: ownDigits}
	a, _, store := offline(t, account)
	client := linkedClient(t, store, ownDigits)
	thumb := []byte("\xff\xd8 a small jpeg")
	for id, msg := range map[string]*waE2E.Message{
		"3EB0V": {VideoMessage: &waE2E.VideoMessage{Mimetype: new("video/mp4"), DirectPath: new("/v/1"), JPEGThumbnail: thumb}},
		"3EB0W": {VideoMessage: &waE2E.VideoMessage{Mimetype: new("video/mp4"), DirectPath: new("/v/2")}},
		"3EB0P": {ImageMessage: &waE2E.ImageMessage{Mimetype: new("image/jpeg"), DirectPath: new("/v/3"), JPEGThumbnail: thumb}},
	} {
		e := danaWrites(id, "")
		e.Message = msg
		a.onMessage(ctx, account, client, e)
	}
	event := func(id string) domain.EventID { return domain.EventID("whatsapp:" + ownDigits + "/" + id) }
	if got, err := a.LoadThumbnail(ctx, danaChat, event("3EB0V")); err != nil || !slices.Equal(got, thumb) {
		t.Errorf("a video's thumbnail = %q, %v; want the one in its message", got, err)
	}
	if got, err := a.LoadThumbnail(ctx, danaChat, event("3EB0W")); !errors.Is(err, domain.ErrNoThumbnail) {
		t.Errorf("a video sent without one = %q, %v; want ErrNoThumbnail", got, err)
	}
	if got, err := a.LoadThumbnail(ctx, danaChat, event("3EB0P")); got != nil || err != nil {
		t.Errorf("a photo = %q, %v; want nil, nil: its own bytes are its picture", got, err)
	}
	if _, err := a.LoadThumbnail(ctx, danaChat, event("3EB0Z")); err == nil {
		t.Error("a message kith never kept has a thumbnail")
	}
}
