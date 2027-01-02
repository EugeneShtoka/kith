//go:build gio

package main

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// changesOf writes changes as "room=count on channel: body" or "room gone".
func changesOf(changes []shadeChange) []string {
	var out []string
	for _, c := range changes {
		if c.post == nil {
			out = append(out, string(c.room)+" gone")
			continue
		}
		out = append(out, fmt.Sprintf("%s=%d on %s: %s", c.room, c.post.number, c.post.channel, c.post.body))
	}
	return out
}

func roomWith(count int, body string, at int64, readTo domain.EventID) roomNote {
	q := quietNote()
	q.body, q.sent, q.number = body, time.Unix(at, 0), count
	r := roomNote{room: "!a", count: count, readTo: readTo}
	if body != "" {
		r.quiet = &q
	}
	return r
}

func alerted(at int64) *shownNote {
	return &shownNote{msg: "$m", note: note{channel: "messages", body: "alert", sent: time.Unix(at, 0), number: 1}}
}

// One room's notification through each step of its life: what Android shows, and what
// the room is now.
func TestTheShadeFollowsARoom(t *testing.T) {
	up, gone := map[string]bool{"!a": true}, map[string]bool{}
	for _, c := range []struct {
		name string
		was  *shownNote
		up   map[string]bool
		now  roomNote
		want []string
	}{
		{"unread gets one, quietly", nil, gone, roomWith(3, "hi", 5, ""), []string{"!a=3 on quiet: hi"}},
		{"its message not one the rules notify", nil, gone, roomWith(3, "", 5, ""), nil},
		{"read has none", nil, gone, roomWith(0, "", 5, ""), nil},
		{"an alert keeps its words and sound, and takes the count", alerted(5), up, roomWith(4, "hi", 5, ""), []string{"!a=4 on messages: alert"}},
		{"nothing changed", alerted(5), up, roomWith(1, "hi", 5, ""), nil},
		{"a newer message stays on the alert's channel", alerted(5), up, roomWith(2, "more", 6, ""), []string{"!a=2 on messages: more"}},
		{"swiped away stays away", alerted(5), gone, roomWith(4, "hi", 5, ""), nil},
		{"until a newer message", alerted(5), gone, roomWith(2, "more", 6, ""), []string{"!a=2 on quiet: more"}},
		{"an alert ahead of its count stays", alerted(5), up, roomWith(0, "", 5, "$old"), nil},
		{"an alert read at once goes", alerted(5), up, roomWith(0, "", 5, "$m"), []string{"!a gone"}},
		{"an earlier run's goes once read", nil, up, roomWith(0, "", 5, ""), []string{"!a gone"}},
		{"an earlier run's is taken over", nil, up, roomWith(2, "hi", 5, ""), []string{"!a=2 on quiet: hi"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := shade{shown: map[domain.RoomID]*shownNote{}}
			if c.was != nil {
				s.shown["!a"] = c.was
			}
			if got := changesOf(s.plan([]roomNote{c.now}, c.up)); !slices.Equal(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
			after := map[string]bool{"!a": c.up["!a"] && s.shown["!a"] != nil}
			if again := s.plan([]roomNote{c.now}, after); len(again) != 0 {
				t.Errorf("the same rooms again changed %q", changesOf(again))
			}
		})
	}
}

// Messages, their alerts, the counts and reads reach the phone in any order, the shade
// redrawn at any point between them: in the end it shows the newest message with the
// room's count, or nothing once all is read.
func TestTheShadeSettlesInAnyOrder(t *testing.T) {
	type state struct {
		count  int
		readTo domain.EventID
	}
	const ops = "marcd" // message, its alert, read elsewhere, a count arrives, drawn
	const steps = 7
	var run func(seq string)
	run = func(seq string) {
		if len(seq) < steps {
			for _, op := range ops {
				run(seq + string(op))
			}
			return
		}
		s := shade{}
		var up *note // what Android shows
		var sent, alertedTo, readTo int
		var seen state
		var counts []state
		id := func(n int) domain.EventID { return domain.EventID(fmt.Sprint("$", n)) }
		at := func(n int) note {
			q := quietNote()
			q.body, q.sent = fmt.Sprint(n), time.Unix(int64(n), 0)
			return q
		}
		step := func(op rune) {
			switch op {
			case 'm':
				sent++
				counts = append(counts, state{sent - readTo, id(readTo)})
			case 'a':
				if alertedTo < sent {
					alertedTo = sent
					n := at(sent)
					n.channel, n.number = "messages", max(1, seen.count)
					s.alert("!a", n, id(sent))
					up = &n
				}
			case 'r':
				readTo = sent
				counts = append(counts, state{0, id(readTo)})
			case 'c':
				if len(counts) > 0 {
					seen, counts = counts[0], counts[1:]
				}
			case 'd':
				r := roomNote{room: "!a", count: seen.count, readTo: seen.readTo}
				if seen.count > 0 {
					q := at(sent)
					q.number = seen.count
					r.quiet = &q
				}
				for _, c := range s.plan([]roomNote{r}, map[string]bool{"!a": up != nil}) {
					up = c.post
				}
			}
		}
		for _, op := range seq {
			step(op)
		}
		step('a')
		for len(counts) > 0 {
			step('c')
			step('d')
		}
		step('d')
		switch {
		case sent == readTo && up != nil:
			t.Fatalf("%s: read, and %q still shows", seq, up.body)
		case sent > readTo && (up == nil || up.body != fmt.Sprint(sent) || up.number != sent-readTo):
			t.Fatalf("%s: shows %+v, want message %d and %d unread", seq, up, sent, sent-readTo)
		}
	}
	run("")
}

// An alert whose room was counted unread since goes at 0, whichever message it was read at.
func TestTheShadeDropsAnAlertReadPastItsMessage(t *testing.T) {
	s, up := shade{}, map[string]bool{"!a": true}
	s.alert("!a", alerted(5).note, "$m")
	s.plan([]roomNote{roomWith(1, "", 5, "")}, up)
	if got := changesOf(s.plan([]roomNote{roomWith(0, "", 5, "$later")}, up)); !slices.Equal(got, []string{"!a gone"}) {
		t.Errorf("got %q, want it gone", got)
	}
}

// A room counted once is read at 0, and one left goes too; the shade holds shadeMax.
func TestTheShadeLetsRoomsGo(t *testing.T) {
	s := shade{}
	var rooms []roomNote
	for i := range shadeMax + 5 {
		r := roomWith(1, "hi", 5, "")
		r.room = domain.RoomID(fmt.Sprintf("!%d", i))
		rooms = append(rooms, r)
	}
	if got := len(s.plan(rooms, nil)); got != shadeMax {
		t.Fatalf("%d posted, want %d", got, shadeMax)
	}
	rooms[0].count = 0
	got := changesOf(s.plan(rooms[:shadeMax-1], nil)) // the last one left
	want := []string{"!0 gone", fmt.Sprintf("!%d gone", shadeMax-1)}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := len(s.clear()); got != shadeMax-2 || s.shown != nil {
		t.Errorf("%d cleared, want %d and none kept", got, shadeMax-2)
	}
}

// Which unread rooms get a quiet notification: those the rules let notify, in no tag
// that is silent.
func TestWhichRoomsTheShadeShows(t *testing.T) {
	muted := config.Config{Notifications: config.Notifications{Rules: []config.Rule{
		{Show: "all"}, {Match: "telegram:1/muted", Show: "none"}, {Sender: "@bot:x", Show: "none"},
	}}}
	notes, err := setup.NotifyRulesOf(muted)
	if err != nil {
		t.Fatal(err)
	}
	u := &ui{
		noteRules: notes, local: true,
		unread: map[domain.RoomID]domain.Unread{}, rail: rail{served: map[domain.RoomID]domain.ServedRoom{}},
		phone: phone{latest: map[domain.RoomID]domain.Message{}},
	}
	for _, id := range []domain.RoomID{"telegram:1/shown", "telegram:1/muted", "telegram:1/bot", "telegram:1/silent"} {
		u.rooms = append(u.rooms, domain.Room{ID: id, Name: "Room"})
		u.unread[id] = domain.Unread{RoomID: id, Messages: 2, Counted: true}
		u.rail.served[id] = domain.ServedRoom{Facts: domain.RoomFacts{ID: string(id)}, Silenced: id == "telegram:1/silent"}
		m := domain.Message{ID: "$1", RoomID: id, Sender: "@ann:x", SenderName: "Ann", Body: "hello", Timestamp: time.Unix(5, 0)}
		if id == "telegram:1/bot" {
			m.Sender = "@bot:x"
		}
		u.phone.latest[id] = m
	}
	var shown []string
	for _, r := range u.roomNotes(time.Unix(9, 0)) {
		if r.quiet != nil {
			shown = append(shown, fmt.Sprintf("%s %d %s: %s", r.room, r.count, r.quiet.title, r.quiet.body))
		}
	}
	if want := []string{"telegram:1/shown 2 Room · Ann: hello"}; !slices.Equal(shown, want) {
		t.Errorf("shown %q, want %q", shown, want)
	}
}
