package daemon

import (
	"context"
	"fmt"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	pc "github.com/EugeneShtoka/kith/internal/api/backend/v1/protoconv"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// MessageLog is the cache's messages as clients read them (db.Cache): its numbering of
// their changes, where it stands and each message changed after a number, as the cache
// holds it now; and the rooms it holds a message in.
type MessageLog interface {
	LastChange(ctx context.Context) (epoch string, last int64, err error)
	ChangesAfter(ctx context.Context, after int64, limit int) (epoch string, changes []domain.MessageChange, err error)
	// ChangeSince is where to resume to read every message changed at or after since;
	// ok is false when the log does not reach back that far.
	ChangeSince(ctx context.Context, since time.Time) (epoch string, after int64, ok bool, err error)
	RoomsOf(ctx context.Context, event domain.EventID) ([]domain.RoomID, error)
}

const (
	// tailBatch is how many changes one read of the cache sends.
	tailBatch = 256
	// tailBehind is how many numbers a resume may be behind before the client is told
	// to read again rather than sent the backlog.
	tailBehind = 5000
	// resumeGrace is how far before the time asked for a resume from another bridge's
	// stream reads: clocks apart, and a message the other bridge took a moment before
	// this one.
	resumeGrace = 2 * time.Minute
)

// Messages streams the cache's changes from since, or from the newest, and then each
// change as it is committed: every room's, or, to a client naming a profile, its
// profile's rooms' (a frame with no message then carries the position past the rest). A
// reader that falls behind lags and catches up; nothing is dropped.
func (s *server) Messages(ctx context.Context, r *req[v1.MessagesRequest], st *connect.ServerStream[v1.MessagesResponse]) error {
	// Where it reads from is taken before the headers go: they tell the client the
	// stream is open, and it reads anything older itself.
	epoch, at, readAgain, err := s.resumeAt(ctx, r.Msg)
	if err != nil {
		return err
	}
	s.Streams.tail.join()
	defer s.Streams.tail.leave()
	// Send headers now: the client bounds its wait for them (answerTimeout), and a stream
	// can be silent for hours.
	if err := st.Send(nil); err != nil {
		return rpcErr(fmt.Errorf("open stream: %w", err))
	}
	// The first frame says where the stream starts, so a client holds a number to
	// resume from even before a message comes.
	if err := send(st, &v1.MessagesResponse{Epoch: epoch, Change: at, ReadAgain: readAgain}); err != nil {
		return err
	}
	for {
		bell, ended := s.Streams.tail.next()
		if ended {
			return nil
		}
		now, changes, err := s.MessageLog.ChangesAfter(ctx, at, tailBatch)
		if err != nil {
			return rpcErr(err)
		}
		if now != epoch {
			// Cleared: the numbers go on, but what the client holds is gone.
			epoch = now
			if err := send(st, &v1.MessagesResponse{Epoch: epoch, Change: at, ReadAgain: true}); err != nil {
				return err
			}
		}
		past, sent := sendChanges(st, epoch, at, s.Names.changes(ctx, changes), s.streamHolds(ctx))
		if sent != nil {
			return sent
		}
		at = past
		if len(changes) == tailBatch {
			continue // more already numbered
		}
		select {
		case <-ctx.Done():
			return nil
		case <-bell:
		}
	}
}

// resumeAt is where a stream asking for since reads from: there; in another epoch, the
// changes since its time less resumeGrace; or, when the cache cannot resume from it (no
// time, older than the cache knows, a number it never gave, too far behind), the
// newest, the client to be told to read again.
func (s *server) resumeAt(ctx context.Context, since *v1.MessagesRequest) (epoch string, at int64, readAgain bool, err error) {
	epoch, last, err := s.MessageLog.LastChange(ctx)
	if err != nil {
		return "", 0, false, rpcErr(err)
	}
	if since.GetSinceEpoch() == "" && since.GetSinceUnixMs() == 0 {
		return epoch, last, false, nil
	}
	from := since.GetSinceChange()
	if since.GetSinceEpoch() == epoch {
		if from <= last && last-from <= tailBehind {
			return epoch, from, false, nil
		}
		return epoch, last, true, nil
	}
	if ms := since.GetSinceUnixMs(); ms != 0 {
		now, after, ok, err := s.MessageLog.ChangeSince(ctx, time.UnixMilli(ms).Add(-resumeGrace))
		if err != nil {
			return "", 0, false, rpcErr(err)
		}
		if ok {
			return now, after, false, nil
		}
	}
	return epoch, last, true, nil
}

// sendChanges sends the changes whose room holds keeps (nil keeps every room's) and
// answers the position past them; a run it left out at the end is sent as a frame with
// no message, as the client resumes from the last position it was sent.
func sendChanges(st *connect.ServerStream[v1.MessagesResponse], epoch string, at int64, changes []domain.MessageChange, holds func(domain.RoomID) bool) (int64, error) {
	leftOut := false
	for i := range changes {
		c := &changes[i]
		at = c.Number
		if leftOut = holds != nil && !holds(c.Message.RoomID); leftOut {
			continue
		}
		if err := send(st, &v1.MessagesResponse{Message: pc.MessageToProto(c.Message), Epoch: epoch, Change: c.Number}); err != nil {
			return at, err
		}
	}
	if leftOut {
		if err := send(st, &v1.MessagesResponse{Epoch: epoch, Change: at}); err != nil {
			return at, err
		}
	}
	return at, nil
}

func send(st *connect.ServerStream[v1.MessagesResponse], frame *v1.MessagesResponse) error {
	if err := st.Send(frame); err != nil {
		return rpcErr(fmt.Errorf("send stream frame: %w", err))
	}
	return nil
}
