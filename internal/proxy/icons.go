package proxy

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// iconMethod keys the rail icons' pictures among the store's answers: each kept once for
// every profile (""), under the name its rail row gives it ("file:" and its hash). The
// hash is the picture's own, so one kept is never stale.
const iconMethod = "LoadPicture"

// keepIcons keeps the picture of each icon profiles' kept rails name, and drops those
// none names any more. One the bridge fails to give, or has none of, is asked again the
// next time.
func (s *syncer) keepIcons(ctx context.Context, profiles []string) error {
	var named []string
	for _, p := range profiles {
		b, ok, err := s.store.Answer(ctx, "Rail", p, emptyKey)
		if err != nil {
			return err
		}
		if !ok {
			return nil // which icons it names is not known yet, so none can be dropped
		}
		var rail v1.RailResponse
		if err := proto.Unmarshal(b, &rail); err != nil {
			return fmt.Errorf("Rail: %w", err)
		}
		for _, row := range rail.GetRows() {
			if icon := row.GetIcon(); domain.IsPictureIcon(icon) && !slices.Contains(named, icon) {
				named = append(named, icon)
			}
		}
	}
	kept, err := s.store.Requests(ctx, iconMethod, "")
	if err != nil {
		return err
	}
	var errs []error
	for _, icon := range kept {
		if !slices.Contains(named, icon) {
			errs = append(errs, s.store.DropAnswer(ctx, iconMethod, "", icon))
		}
	}
	for _, icon := range named {
		if slices.Contains(kept, icon) {
			continue
		}
		res, err := s.primary().LoadPicture(ctx, connect.NewRequest(&v1.LoadPictureRequest{Person: icon}))
		if err != nil {
			errs = append(errs, fmt.Errorf("LoadPicture: %w", err))
			continue
		}
		if data := res.Msg.GetData(); len(data) > 0 {
			errs = append(errs, s.store.PutAnswer(ctx, iconMethod, "", icon, data))
		}
	}
	return errors.Join(errs...)
}

// LoadPicture is a rail icon's picture, when the store keeps it; the rooms' and the
// people's are not held.
func (h *held) LoadPicture(ctx context.Context, r *connect.Request[v1.LoadPictureRequest]) (*connect.Response[v1.LoadPictureResponse], error) {
	if r.Msg.GetRoomId() != "" || !domain.IsPictureIcon(r.Msg.GetPerson()) {
		return nil, connect.NewError(connect.CodeUnavailable, errOffline)
	}
	data, ok, err := h.store.Answer(ctx, iconMethod, "", r.Msg.GetPerson())
	if err != nil || !ok {
		return nil, connect.NewError(connect.CodeUnavailable, errors.Join(errOffline, err))
	}
	return connect.NewResponse(&v1.LoadPictureResponse{Data: data}), nil
}
