//go:build gio

package main

import (
	"sync"
	"time"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/notify"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// The phone's notification shade holds one notification per room with something unread:
// its newest message, and its unread count, which Android sums into the app icon's badge.
// An alert kithd publishes (post) makes or replaces its room's; the rest are posted
// quietly here, and each goes once its room is read, on any device.

// shadeMax is how many rooms are in the shade at once: Android drops what an app posts
// past 50, alerts among them.
// shortcut: the badge leaves out rooms past it; put their count on the last one if missed.
const shadeMax = 40

// note is one room's notification.
type note struct {
	channel, channelName string
	importance           int // Android's NotificationManager.IMPORTANCE_*
	title, body          string
	sent                 time.Time
	number               int // the room's unread count
}

// quietNote is a note that makes no sound.
func quietNote() note {
	return note{channel: "quiet", channelName: "Quiet messages", importance: 2} // IMPORTANCE_LOW
}

// shownNote is a note as posted last, even one since swiped away.
type shownNote struct {
	note
	msg     domain.EventID // the message its alert was for; "" when posted quietly
	counted bool           // its room's count was above 0 since: at 0 again, it has been read
}

// shade is the rooms' notifications posted; its lock is held while posting.
type shade struct {
	sync.Mutex
	shown map[domain.RoomID]*shownNote
	kick  chan struct{}
}

// shadeChanged asks for the shade to be brought up to date; it never waits.
func (u *ui) shadeChanged() {
	select {
	case u.shade.kick <- struct{}{}:
	default: // one is pending, or nothing follows (a desktop)
	}
}

// roomNote is where a room stands for the shade.
type roomNote struct {
	room   domain.RoomID
	count  int            // its unread, 0 while it is read
	readTo domain.EventID // where its read receipt is
	quiet  *note          // its newest message, when the rules let that notify
}

// roomNotes is every room listed, newest first, under mu.
// shortcut: a tracked word does not count here, nor does a temporary mute, and a thread's
// reply shows the room's newest message outside threads; kithd's alerts have all three right.
func (u *ui) roomNotes(now time.Time) []roomNote {
	tpl := setup.Templates(u.device.Notifications)
	out := make([]roomNote, 0, len(u.rooms))
	for i := range u.rooms {
		room := &u.rooms[i]
		n, served := u.unread[room.ID], u.rail.served[room.ID]
		r := roomNote{room: room.ID, readTo: n.ReadEvent}
		count, mentions := n.Count(u.local)
		if !served.Silenced {
			r.count = count
		}
		m, ok := u.phone.latest[room.ID]
		if r.count > 0 && ok && u.noteRules != nil && !u.selves[m.Sender] && u.noteRules.notifies(served, m.Sender, mentions > 0, now) {
			var v daemon.Notice
			a := &v.Alert
			a.Sender, a.SenderID, a.Room, a.Space = sender(m), m.Sender, u.roomName(*room), domain.HomeLabel(served.Home)
			a.Body, a.Protocol, a.Sent = m.NotifyBody(), domain.ProtocolOf(m.Sender).String(), m.Timestamp
			q := quietNote()
			q.title, q.body, q.sent, q.number = a.Render(tpl.Title), a.Render(tpl.Body), m.Timestamp, r.count
			r.quiet = &q
		}
		out = append(out, r)
	}
	return out
}

// shadeChange is one room's notification to post, or to take away (nil).
type shadeChange struct {
	room domain.RoomID
	post *note
}

// alert notes n as posted for room, about msg, or about several ("").
func (s *shade) alert(room domain.RoomID, n note, msg domain.EventID) {
	if s.shown == nil {
		s.shown = map[domain.RoomID]*shownNote{}
	}
	if msg == "" {
		n.sent = time.Time{} // it only counts them: the newest message takes its place
	}
	s.shown[room] = &shownNote{note: n, msg: msg}
}

// plan is what brings the shade to rooms, newest first, noting it as done; up is the
// tags Android shows now. One swiped away stays away until its room has a newer message.
func (s *shade) plan(rooms []roomNote, up map[string]bool) []shadeChange {
	if s.shown == nil {
		s.shown = map[domain.RoomID]*shownNote{}
	}
	var out []shadeChange
	listed := make(map[domain.RoomID]bool, len(rooms))
	for _, r := range rooms {
		listed[r.room] = true
		if s.shown[r.room] == nil && up[string(r.room)] {
			s.shown[r.room] = &shownNote{counted: true} // an earlier run of the app posted it
		}
		if r.count == 0 {
			if was := s.shown[r.room]; was != nil && was.read(r.readTo) {
				delete(s.shown, r.room)
				out = append(out, shadeChange{room: r.room})
			}
			continue
		}
		if next := s.next(r, up[string(r.room)]); next != nil {
			s.shown[r.room].note = *next
			out = append(out, shadeChange{room: r.room, post: next})
		}
	}
	for room, was := range s.shown {
		if !listed[room] && was.counted { // left since
			delete(s.shown, room)
			out = append(out, shadeChange{room: room})
		}
	}
	return out
}

// read is whether a room now at no unread, read up to readTo, was read since n: its
// count may yet be on its way behind the alert.
func (n *shownNote) read(readTo domain.EventID) bool {
	return n.counted || n.msg != "" && n.msg == readTo
}

// next is what to post for r, which has something unread; nil to leave it as it is. up
// is whether its notification shows now.
func (s *shade) next(r roomNote, up bool) *note {
	was := s.shown[r.room]
	if was == nil {
		if r.quiet == nil || len(s.shown) >= shadeMax {
			return nil
		}
		s.shown[r.room] = &shownNote{counted: true}
		return r.quiet
	}
	was.counted = true
	next := was.note
	if r.quiet != nil && r.quiet.sent.After(was.sent) {
		next = *r.quiet
		if up && was.channel != "" { // in place, as loud as it was
			next.channel, next.channelName, next.importance = was.channel, was.channelName, was.importance
		}
		return &next
	}
	if !up || was.channel == "" || was.number == r.count {
		return nil
	}
	next.number = r.count
	return &next
}

// clear is every room's notification to take away, forgotten.
func (s *shade) clear() []shadeChange {
	var out []shadeChange
	for room := range s.shown {
		out = append(out, shadeChange{room: room})
	}
	s.shown = nil
	return out
}

// notifyRules is what a config says of which rooms notify, for a client that shows
// unread rooms itself. kithd decides its alerts on more: tracked words, threads and
// temporary mutes.
type notifyRules struct {
	rules []notify.Rule
	tags  domain.TagSet
}

// notifyRulesOf reads cfg's.
func notifyRulesOf(cfg config.Config) (*notifyRules, error) {
	rules, err := setup.NotificationRules(cfg.Notifications)
	if err != nil {
		return nil, err
	}
	tags, _, err := setup.Tags(cfg)
	if err != nil {
		return nil, err
	}
	return &notifyRules{rules: rules, tags: tags}, nil
}

// notifies is whether another's message in room notifies at now: no tag holding the
// room has notifies = false, and the rules let it through.
func (n *notifyRules) notifies(room domain.ServedRoom, sender string, mentioned bool, now time.Time) bool {
	scope := notify.Scope{Room: setup.Place{Room: room.Facts}, Sender: sender}
	event := notify.Event{Mentioned: mentioned, Direct: room.Facts.Direct}
	return !n.tags.Mutes(room.In) && notify.Resolve(n.rules, scope, now).Decide(event).Notify
}
