package proxy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/clientstore"
)

const (
	// previewSide is the longer side of a preview the store keeps, in pixels.
	previewSide = 320
	// maxPreview is the most bytes an answer kept as a preview may be.
	// shortcut: a kithd older than max_side answers the whole picture, which is kept as
	// none, so that picture has no preview until its message changes; kithd and
	// kith-proxy ship together.
	maxPreview = 256 << 10
	// picturesPage is how many pictures a pass asks the store for.
	picturesPage = 50
	// pictureRetry is how long a picture the bridge failed to preview, for a reason
	// other than having none, waits before it is asked again.
	pictureRetry = time.Hour
)

// imageOf names the picture m carries, "" none: a digest of its attachment as the
// bridge describes it, so an edit that replaces the picture names another.
func imageOf(m *v1.Message) string {
	media := m.GetMedia()
	if media.GetType() != "image" || m.GetRedacted() {
		return ""
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(media)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// previews fetches the held pictures' previews, newest first, one at a time, trimming
// the store to the preview bound after each pass, until ctx ends. It waits for the
// store to change when none is left, and a while when the bridge is out of reach.
func (s *syncer) previews(ctx context.Context) {
	failed := map[clientstore.Picture]time.Time{}
	for ctx.Err() == nil {
		changed := s.store.Changed()
		pics, err := s.store.Pictures(ctx, picturesPage+len(failed))
		asked := 0
		for _, p := range pics {
			if err != nil || asked == picturesPage {
				break
			}
			if time.Since(failed[p]) < pictureRetry {
				continue
			}
			asked++
			if err = s.preview(ctx, p); errors.Is(err, errPictureFailed) {
				failed[p], err = time.Now(), nil
			} else if err == nil {
				delete(failed, p)
			}
		}
		if err == nil {
			err = s.store.TrimPreviews(ctx)
		}
		switch {
		case err != nil:
			s.log.Debug("fetching the pictures' previews", "err", err)
			sleep(ctx, retryAfter)
		case asked == 0:
			select {
			case <-ctx.Done():
			case <-changed:
			case <-time.After(pictureRetry):
			}
		}
	}
}

// errPictureFailed is a picture the bridge failed to preview for a reason other than
// having none (its network failed the download): asked again after pictureRetry.
var errPictureFailed = errors.New("kith-proxy: the bridge failed to preview a picture")

// preview fetches p's preview and keeps it, or keeps that the bridge has none. Its
// error is errPictureFailed, the bridge out of reach, or the store failing.
func (s *syncer) preview(ctx context.Context, p clientstore.Picture) error {
	res, err := s.of(p.Room).LoadImage(ctx, connect.NewRequest(&v1.LoadImageRequest{
		RoomId: p.Room, EventId: p.Event, MaxSide: previewSide,
	}))
	var data []byte
	switch connect.CodeOf(err) {
	case connect.CodeUnavailable, connect.CodeDeadlineExceeded, connect.CodeCanceled:
		return fmt.Errorf("LoadImage: %w", err)
	case connect.CodeInvalidArgument, connect.CodeNotFound:
		// No picture kithd reads, or no message: none to keep.
	default:
		if err != nil {
			return fmt.Errorf("%w: %w", errPictureFailed, err)
		}
		if data = res.Msg.GetData(); len(data) > maxPreview {
			data = nil
		}
	}
	return s.store.PutPreview(ctx, p, data)
}
