package telegram

import (
	"bytes"
	"errors"
	"sync"
	"testing"

	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgtest"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// A video's thumbnail is the largest size Telegram's servers keep of it, fetched by the
// video's fresh reference, never the stripped one inlined in the message; a video with
// none has no thumbnail, and an attachment that is no video is its own picture (nil).
func TestAVideosThumbnailIsTheLargestKept(t *testing.T) {
	t.Parallel()
	f := newFakeTelegram(t)
	f.serveUpdates(&updatesOf{pts: 1})
	d := f.cluster.Dispatch(2, "dc2")
	video := func(thumbs ...tg.PhotoSizeClass) *tg.MessageMediaDocument {
		return &tg.MessageMediaDocument{Document: &tg.Document{ID: 9, AccessHash: 90, FileReference: []byte("fresh"), MimeType: "video/mp4",
			Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeVideo{W: 720, H: 1280}}, Thumbs: thumbs}}
	}
	media := map[int]tg.MessageMediaClass{
		5: video(&tg.PhotoStrippedSize{Type: "i", Bytes: []byte{1, 40, 22}}, &tg.PhotoSize{Type: "s", W: 50, H: 90}, &tg.PhotoSize{Type: "m", W: 180, H: 320}),
		6: &tg.MessageMediaDocument{Document: &tg.Document{ID: 10, MimeType: "audio/ogg", Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeAudio{Voice: true}}}},
		7: video(&tg.PhotoStrippedSize{Type: "i", Bytes: []byte{1, 40, 22}}),
	}
	d.HandleFunc(tg.MessagesGetMessagesRequestTypeID, func(s *tgtest.Server, r *tgtest.Request) error {
		var req tg.MessagesGetMessagesRequest
		if err := req.Decode(r.Buf); err != nil {
			return err
		}
		id := req.ID[0].(*tg.InputMessageID).ID
		return sendResult(s, r, &tg.MessagesMessages{Messages: []tg.MessageClass{&tg.Message{
			ID: id, PeerID: &tg.PeerUser{UserID: 7}, Date: 1000, Media: media[id],
		}}, Users: []tg.UserClass{dana}})
	})
	thumb := []byte("a 320 px jpeg")
	var mu sync.Mutex
	var asked string
	d.HandleFunc(tg.UploadGetFileRequestTypeID, func(s *tgtest.Server, r *tgtest.Request) error {
		var req tg.UploadGetFileRequest
		if err := req.Decode(r.Buf); err != nil {
			return err
		}
		if loc, ok := req.Location.(*tg.InputDocumentFileLocation); ok {
			mu.Lock()
			asked = loc.ThumbSize + " by " + string(loc.FileReference)
			mu.Unlock()
		}
		part := thumb[min(int(req.Offset), len(thumb)):min(int(req.Offset)+req.Limit, len(thumb))]
		return sendResult(s, r, &tg.UploadFile{Type: &tg.StorageFileJpeg{}, Bytes: part, Mtime: 1})
	})
	st := openStore(t)
	knowDana(t, st)
	a, _ := loggedInWithStore(t, f, st)
	got, err := a.LoadThumbnail(t.Context(), "telegram:42/7", "telegram:42/7/5")
	if err != nil || !bytes.Equal(got, thumb) {
		t.Fatalf("a video's thumbnail = %q, %v; want %q", got, err, thumb)
	}
	mu.Lock()
	if asked != "m by fresh" {
		t.Errorf("fetched size %q, want m by the fresh reference", asked)
	}
	mu.Unlock()
	if got, err := a.LoadThumbnail(t.Context(), "telegram:42/7", "telegram:42/7/6"); got != nil || err != nil {
		t.Errorf("a voice note = %q, %v; want nil, nil", got, err)
	}
	if _, err := a.LoadThumbnail(t.Context(), "telegram:42/7", "telegram:42/7/7"); !errors.Is(err, domain.ErrNoThumbnail) {
		t.Errorf("a video with only an inlined thumbnail = %v, want ErrNoThumbnail", err)
	}
}
