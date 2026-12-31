package daemon_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// noticeServer serves a notifier over cfg, past the catch-up batch, which a test
// reloads and delivers to.
func noticeServer(t *testing.T, cfg config.Config) (*harness, *daemon.Notifications) {
	t.Helper()
	n, err := daemon.NewNotifications(cfg, scopeOnly{nopWithChannels()})
	if err != nil {
		t.Fatal(err)
	}
	n.Synced(mx, time.Now())
	n.Synced(mx, time.Now())
	return serve(t, &fakeBackend{Nop: nopWithChannels()}, func(d *daemon.Daemon) { d.Notifications = n }), n
}

// next is the next notice on notes, or fails.
func next(t *testing.T, notes <-chan daemon.Notice, what string) daemon.Notice {
	t.Helper()
	select {
	case v := <-notes:
		return v
	case <-time.After(settle):
		t.Fatalf("no notification %s", what)
		return daemon.Notice{}
	}
}

// none fails if anything arrives on notes for a while.
func none(t *testing.T, notes <-chan daemon.Notice, what string) {
	t.Helper()
	select {
	case v := <-notes:
		t.Errorf("%s: got %q", what, v.Alert.Body)
	case <-time.After(100 * time.Millisecond):
	}
}

// A profile a reload removes gets nothing on its open stream, rather than another
// profile's notifications; written back, it gets its own again.
func TestARemovedProfilesStreamGetsNothing(t *testing.T) {
	t.Parallel()
	room := domain.RoomID(mx + "!a:x")
	cfg := notifsOn("all")
	cfg.Profiles = []config.Profile{{Name: "first", Include: []string{"*"}}, {Name: "p", Include: []string{string(room)}}}
	h, n := noticeServer(t, cfg)
	client := h.client()
	client.UseProfile("p")
	notes := listen(t, client)

	n.Deliver(t.Context(), msg(room, alice, "while p holds it"))
	if v := next(t, notes, "while p holds the room"); v.Alert.Body != "while p holds it" {
		t.Fatalf("got %q", v.Alert.Body)
	}
	without := cfg
	without.Profiles = cfg.Profiles[:1]
	if err := n.Reload(without); err != nil {
		t.Fatal(err)
	}
	n.Deliver(t.Context(), msg(room, alice, "with p gone"))
	none(t, notes, "p's stream after p was removed")

	if err := n.Reload(cfg); err != nil {
		t.Fatal(err)
	}
	n.Deliver(t.Context(), msg(room, alice, "with p back"))
	if v := next(t, notes, "with p back"); v.Alert.Body != "with p back" {
		t.Errorf("got %q", v.Alert.Body)
	}
}

// A notification arrives as kithd made it: a burst past the room's limit is one silent
// popup replacing itself per room, under an ID of its own; a click on the message's
// opens the message, on the burst's the room.
func TestANotificationArrivesAsKithdMadeIt(t *testing.T) {
	t.Parallel()
	room := domain.RoomID(mx + "!a:x")
	cfg := asStarted(notifsOn("all"))
	cfg.Notifications.MaxPerRoom = 1
	h, n := noticeServer(t, cfg)
	notes := listen(t, h.client())

	n.Deliver(context.Background(), msg(room, alice, "hello"))
	first := next(t, notes, "for the first message")
	again := msg(room, alice, "again")
	again.ID = mx + "$2"
	n.Deliver(context.Background(), again)
	burst := next(t, notes, "for the burst")
	if first.Alert.Body != "hello" || first.Alert.Silent || first.Alert.Replaces != "" || first.Alert.Sent.IsZero() {
		t.Errorf("first = %+v, want the message, with a sound and its time", first.Alert)
	}
	if !burst.Alert.Silent || burst.Alert.Replaces != string(room) || burst.Alert.Body != "1 new message" {
		t.Errorf("burst = %+v, want a silent count replacing the room's popup", burst.Alert)
	}
	if want := domain.KithLink(room, mx+"$1"); first.Alert.Link != want {
		t.Errorf("first links to %q, want the message, %q", first.Alert.Link, want)
	}
	if want := domain.KithLink(room, ""); burst.Alert.Link != want {
		t.Errorf("burst links to %q, want the room, %q", burst.Alert.Link, want)
	}
	if first.ID == "" || first.ID == burst.ID {
		t.Errorf("IDs %q and %q, want two of their own", first.ID, burst.ID)
	}
}

// A listener stalled through a burst (a slow desktop, a post-suspend catch-up) still
// gets every notification of it once it reads again.
func TestASlowListenerMissesNothingOfABurst(t *testing.T) {
	t.Parallel()
	h, n := noticeServer(t, asStarted(notifsOn("all")))
	notes, opened, stalled := make(chan daemon.Notice, 1024), make(chan struct{}), make(chan struct{})
	go func() {
		_ = h.client().Notifications(t.Context(), func() { close(opened) }, func(v daemon.Notice) {
			<-stalled
			notes <- v
		})
	}()
	<-opened
	const burst = 300
	for i := range burst {
		n.Deliver(t.Context(), msg(domain.RoomID(fmt.Sprintf("%s!r%d:x", mx, i)), alice, "hi"))
	}
	close(stalled)
	for got := range burst {
		select {
		case <-notes:
		case <-time.After(settle):
			t.Fatalf("got %d of a burst of %d", got, burst)
		}
	}
}

// A listener whose streams end and open again is given each notice once, in order,
// wherever the connection drops between them.
func TestAResumedListenerHearsEachNoticeOnce(t *testing.T) {
	t.Parallel()
	const notices = 4
	for drops := range 1 << (notices + 1) { // bit i: away while notice i is published
		h, n := noticeServer(t, asStarted(notifsOn("all")))
		publish := func(body string) {
			m := msg(domain.RoomID(mx+"!"+body+":x"), alice, body)
			m.ID = domain.EventID(mx + "$" + body)
			n.Deliver(t.Context(), m)
		}
		var heard daemon.Heard
		notes := make(chan daemon.Notice, 64)
		client := h.client()
		listen := func() (leave func()) {
			ctx, cancel := context.WithCancel(t.Context())
			opened, ended := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(ended)
				_ = client.ResumeNotifications(ctx, &heard, func() { close(opened) }, func(v daemon.Notice) { notes <- v })
			}()
			<-opened
			return func() { cancel(); <-ended }
		}
		leave := listen()
		var want, got []string
		for i := range notices {
			body := fmt.Sprintf("n%d", i)
			want = append(want, body)
			if drops&(1<<i) != 0 {
				leave()
				publish(body)
				leave = listen()
			} else {
				publish(body)
			}
			if drops&(1<<notices) == 0 { // read as it comes, else all at the end
				got = append(got, next(t, notes, body).Alert.Body)
			}
		}
		for len(got) < notices {
			got = append(got, next(t, notes, "the rest").Alert.Body)
		}
		leave()
		for len(notes) > 0 {
			got = append(got, (<-notes).Alert.Body)
		}
		if !slices.Equal(got, want) {
			t.Errorf("drops %05b: heard %v, want %v", drops, got, want)
		}
	}
}

// A stream that never reaches kithd is not reported as open, so a listener keeps
// backing off while kithd is down.
func TestAStreamToNoKithdNeverOpens(t *testing.T) {
	r := daemon.NewRemote(t.TempDir() + "/kithd.sock")
	opened := false
	err := r.Notifications(context.Background(), func() { opened = true }, func(daemon.Notice) {})
	if err == nil {
		t.Error("no kithd: Notifications returned nil")
	}
	if opened {
		t.Error("no kithd: the stream was reported open")
	}
}

// Two bridges raising one message give its notices one ID each, so a listener on both
// shows it once; its code and the message are two notices, and one about no message
// is each bridge's own.
func TestOneMessageGivesOneIDOnEveryBridge(t *testing.T) {
	t.Parallel()
	ids := func() (message, code, backup string) {
		n, rec := capturingDaemon(t)
		n.Deliver(context.Background(), codeMsg(smsRoom, "Your code is 482910"))
		n.BackupsSay("backed up")
		for _, p := range rec.published() {
			switch {
			case p.Code != "":
				code = p.ID
			case p.Alert.Room == "kith backup":
				backup = p.ID
			default:
				message = p.ID
			}
		}
		return message, code, backup
	}
	message, code, backup := ids()
	message2, code2, backup2 := ids()
	if message == "" || code == "" || message == code {
		t.Fatalf("message %q, code %q: want one ID each", message, code)
	}
	if message2 != message || code2 != code {
		t.Errorf("second bridge gave %q and %q, want the first's %q and %q", message2, code2, message, code)
	}
	if backup == backup2 || backup == message || backup == code {
		t.Errorf("backups %q and %q, want each bridge's own", backup, backup2)
	}
}
