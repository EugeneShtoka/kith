package daemon

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/notify"
)

// Notice is one notification kithd published, under an ID shared by every profile it
// was published to. Code is a verification code it announces, to copy.
type Notice struct {
	ID    string
	Alert notify.Notification
	Code  string
}

// NotificationStream streams the notifications published to the request's profile. The
// profile is read per notification, so a reload that renames or removes it reaches an
// open stream. It queues as much as the notifier itself does: a desktop slow to show
// a burst must not lose any of it.
func (s *server) NotificationStream(ctx context.Context, r *req[v1.NotificationStreamRequest], st *connect.ServerStream[v1.NotificationStreamResponse]) error {
	var replay func() []notice
	if since := r.Msg.GetSinceUnixMs(); since > 0 {
		replay = func() []notice { return s.Notifications.since(time.UnixMilli(since)) }
	}
	return serveStreamFrom(ctx, s.Notifications.notices, notifierBuffer, st, replay, func(v notice) *v1.NotificationStreamResponse {
		if !slices.Contains(v.topics, profileID(s.requestProfile(ctx))) {
			return nil
		}
		return &v1.NotificationStreamResponse{Notification: noticeToProto(v)}
	})
}

func noticeToProto(v notice) *v1.Notification {
	a := v.alert
	var sent int64
	if !a.Sent.IsZero() {
		sent = a.Sent.UnixMilli()
	}
	return &v1.Notification{
		Id: v.id, Sender: a.Sender, SenderId: a.SenderID, Room: a.Room, Space: a.Space,
		Body: a.Body, Protocol: a.Protocol, SentMs: sent, Date: a.Date, Time: a.Time,
		Rules: a.Rules, Silent: a.Silent, Replaces: a.Replaces, Code: v.code, Link: a.Link,
		PublishedMs: v.at.UnixMilli(),
	}
}

func protoToNotice(p *v1.Notification) Notice {
	var sent time.Time
	if p.GetSentMs() != 0 {
		sent = time.UnixMilli(p.GetSentMs())
	}
	return Notice{ID: p.GetId(), Alert: notify.Notification{
		Sender: p.GetSender(), SenderID: p.GetSenderId(), Room: p.GetRoom(), Space: p.GetSpace(),
		Body: p.GetBody(), Protocol: p.GetProtocol(), Sent: sent, Date: p.GetDate(), Time: p.GetTime(),
		Rules: p.GetRules(), Silent: p.GetSilent(), Replaces: p.GetReplaces(), Link: p.GetLink(),
	}, Code: p.GetCode()}
}

// Notifications listens to the notifications published to this client's profile
// (UseProfile), calling opened once the daemon has subscribed it and show for each,
// until the stream ends or ctx does. It always returns an error saying which.
func (r *Remote) Notifications(ctx context.Context, opened func(), show func(Notice)) error {
	return r.notifications(ctx, 0, opened, func(n *v1.Notification) { show(protoToNotice(n)) })
}

// Heard is what one listener was given, over every stream it opened. The zero value has
// heard nothing.
type Heard struct {
	last int64            // published_ms of the newest given, or when the first stream opened
	ids  map[string]int64 // published_ms by ID, of those a replay from last may repeat
}

// heardKeep is how far behind last an ID is kept: past the slack a replay reaches back by.
const heardKeep = 2 * noticeSlack

// fresh notes n as given; false when it was before.
func (h *Heard) fresh(n *v1.Notification) bool {
	if _, had := h.ids[n.GetId()]; had {
		return false
	}
	if h.ids == nil {
		h.ids = map[string]int64{}
	}
	h.last = max(h.last, n.GetPublishedMs())
	h.ids[n.GetId()] = n.GetPublishedMs()
	maps.DeleteFunc(h.ids, func(_ string, at int64) bool { return at < h.last-heardKeep.Milliseconds() })
	return true
}

// ResumeNotifications is Notifications for a listener whose connection comes and goes:
// a stream after the first starts with what was published since h last heard, and show
// gets each notification once.
func (r *Remote) ResumeNotifications(ctx context.Context, h *Heard, opened func(), show func(Notice)) error {
	return r.notifications(ctx, h.last, func() {
		if h.last == 0 {
			h.last = time.Now().UnixMilli()
		}
		opened()
	}, func(n *v1.Notification) {
		if h.fresh(n) {
			show(protoToNotice(n))
		}
	})
}

func (r *Remote) notifications(ctx context.Context, since int64, opened func(), show func(*v1.Notification)) error {
	st, err := r.c.NotificationStream(ctx, connect.NewRequest(&v1.NotificationStreamRequest{SinceUnixMs: since}))
	if err != nil {
		return callErr("subscribe to notifications", err)
	}
	defer func() { _ = st.Close() }()
	// The daemon answers once it has subscribed the stream; a call that never reached
	// it (kithd down) has no headers and is not open, nor is one a waiting daemon refused.
	if h := st.ResponseHeader(); h.Get("Content-Type") != "" && h.Get(sentinelHeader) == "" {
		opened()
	}
	for st.Receive() {
		if n := st.Msg().GetNotification(); n != nil {
			show(n)
		}
	}
	if err := st.Err(); err != nil {
		return callErr("notification stream", err)
	}
	return callErr("notification stream", errors.New("the daemon ended it"))
}
