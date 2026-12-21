package matrix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/id"

	"github.com/EugeneShtoka/kith/internal/api"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// MatrixSessions lists the account's sessions as the homeserver has them, most
// recently seen first.
func (b *InProc) MatrixSessions(ctx context.Context, on domain.RoomOwner) ([]domain.MatrixSession, error) {
	if err := b.mine(on); err != nil {
		return nil, err
	}
	resp, err := b.client.GetDevicesInfo(ctx)
	if err != nil {
		return nil, fmt.Errorf("matrix: list sessions: %w", err)
	}
	sessions := make([]domain.MatrixSession, 0, len(resp.Devices))
	for _, d := range resp.Devices {
		s := domain.MatrixSession{
			ID:         string(d.DeviceID),
			Name:       d.DisplayName,
			LastSeenIP: d.LastSeenIP,
			Current:    d.DeviceID == b.client.DeviceID,
		}
		if d.LastSeenTS > 0 {
			s.LastSeen = time.UnixMilli(d.LastSeenTS)
		}
		sessions = append(sessions, s)
	}
	slices.SortStableFunc(sessions, func(a, c domain.MatrixSession) int { return c.LastSeen.Compare(a.LastSeen) })
	return sessions, nil
}

// RenameMatrixSession sets session id's display name.
func (b *InProc) RenameMatrixSession(ctx context.Context, on domain.RoomOwner, sessionID, name string) error {
	if err := b.mine(on); err != nil {
		return err
	}
	if err := b.client.SetDeviceInfo(ctx, id.DeviceID(sessionID), &mautrix.ReqDeviceInfo{DisplayName: name}); err != nil {
		return fmt.Errorf("matrix: rename session %s: %w", sessionID, err)
	}
	return nil
}

// SignOutMatrixSessions deletes sessions ids on the homeserver, which revokes their
// access tokens. Deleting kithd's own would end this daemon's login, so it refuses.
func (b *InProc) SignOutMatrixSessions(ctx context.Context, on domain.RoomOwner, ids []string, password string) error {
	if err := b.mine(on); err != nil {
		return err
	}
	if len(ids) == 0 {
		return errors.New("matrix: no session to sign out")
	}
	req := &mautrix.ReqDeleteDevices[any]{Devices: make([]id.DeviceID, 0, len(ids))}
	for _, s := range ids {
		if id.DeviceID(s) == b.client.DeviceID {
			return fmt.Errorf("matrix: %s is the session kith runs on; log out from kith to end it", s)
		}
		req.Devices = append(req.Devices, id.DeviceID(s))
	}
	// MakeFullRequest, not DeleteDevices: the UIA challenge is in the 401's body.
	content, err := b.client.MakeFullRequest(ctx, mautrix.FullRequest{
		Method:      http.MethodPost,
		URL:         b.client.BuildClientURL("v3", "delete_devices"),
		RequestJSON: req,
	})
	var challenge mautrix.HTTPError
	switch {
	case err == nil:
		return nil
	case !errors.As(err, &challenge) || !challenge.IsStatus(http.StatusUnauthorized):
		return fmt.Errorf("matrix: sign sessions out: %w", err)
	}
	// The homeserver asks for user-interactive auth: answer with the password.
	var uia mautrix.RespUserInteractive
	if jerr := json.Unmarshal(content, &uia); jerr != nil {
		return fmt.Errorf("matrix: sign sessions out: read the homeserver's auth request: %w", jerr)
	}
	if !uia.HasSingleStageFlow(mautrix.AuthTypePassword) {
		return errors.New("matrix: this homeserver does not sign sessions out with the account password; use its account page")
	}
	user := matrixString(b.client.UserID)
	req.Auth = &mautrix.ReqUIAuthLogin{
		BaseAuthData: mautrix.BaseAuthData{Type: mautrix.AuthTypePassword, Session: uia.Session},
		Identifier:   mautrix.UserIdentifier{Type: mautrix.IdentifierTypeUser, User: user},
		User:         user,
		Password:     password,
	}
	switch err := b.client.DeleteDevices(ctx, req); {
	case errors.Is(err, mautrix.MForbidden):
		return api.ErrBadPassword
	case err != nil:
		return fmt.Errorf("matrix: sign sessions out: %w", err)
	}
	return nil
}
