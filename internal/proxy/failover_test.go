package proxy

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/clientstore"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// The one WhatsApp account every linked bridge runs, and two of its chats.
var (
	waKey   = domain.AccountKey("x")
	waOwner = string(domain.AccountRooms(domain.ProtocolWhatsApp, waKey))
	waRooms = []string{
		domain.NativeID(domain.ProtocolWhatsApp, waKey, "100@g.us"),
		domain.NativeID(domain.ProtocolWhatsApp, waKey, "200@g.us"),
	}
)

// linkedBridge is a fake bridge running the WhatsApp account as a linked device: its
// beat says whether it holds the account, it names the account's rooms' owner, and it
// keeps each send by its txn, as the network does (design-failover.md, step 4).
type linkedBridge struct {
	*fakeBridge
	name string
	r    *reachable

	lmu   sync.Mutex
	stuck bool
	// queued is what the network holds for this bridge while its account is stuck, and
	// gives it once it is connected again.
	queued []*v1.Message
	// sent is each send's txn, in the order it reached this bridge.
	sent []string
	// lose, shared by the bridges, has the next send to any of them kept and its answer
	// lost: that bridge goes out of reach as it would answer.
	lose *atomic.Bool
	// gone is the bridge's machine gone for good: nothing it holds reaches the proxy
	// again.
	gone bool
}

func (l *linkedBridge) status() *v1.StatusResponse {
	l.lmu.Lock()
	defer l.lmu.Unlock()
	return &v1.StatusResponse{Ready: true, Networks: []*v1.NetworkStatus{{
		Network: string(domain.ProtocolWhatsApp), Account: "x", Phase: v1.NetworkPhase_NETWORK_PHASE_ONLINE,
		CaughtUp: !l.stuck, AliveAt: timestamppb.Now(),
	}}}
}

func (l *linkedBridge) Beat(ctx context.Context, _ *connect.Request[v1.BeatRequest], st *connect.ServerStream[v1.BeatResponse]) error {
	for {
		if l.silent.Load() {
			<-ctx.Done()
			return nil
		}
		if err := st.Send(&v1.BeatResponse{Status: l.status()}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (l *linkedBridge) Status(context.Context, *connect.Request[v1.StatusRequest]) (*connect.Response[v1.StatusResponse], error) {
	return connect.NewResponse(l.status()), nil
}

func (l *linkedBridge) Accounts(context.Context, *connect.Request[v1.AccountsRequest]) (*connect.Response[v1.AccountsResponse], error) {
	return connect.NewResponse(&v1.AccountsResponse{Accounts: []*v1.Account{{
		Network: string(domain.ProtocolWhatsApp), On: waOwner, Name: "x",
	}}}), nil
}

func (l *linkedBridge) Send(_ context.Context, r *connect.Request[v1.SendRequest]) (*connect.Response[v1.SendResponse], error) {
	txn := r.Msg.GetDraft().GetTxnId()
	l.lmu.Lock()
	l.sent = append(l.sent, txn)
	l.lmu.Unlock()
	if l.lose.CompareAndSwap(true, false) {
		// Gone as it would answer: the connection cut, no answer on it.
		l.r.setDown(true)
		panic(http.ErrAbortHandler)
	}
	return connect.NewResponse(&v1.SendResponse{EventId: "sent-" + txn}), nil
}

func (l *linkedBridge) setStuck(stuck bool) {
	l.lmu.Lock()
	l.stuck = stuck
	queued := l.queued
	if !stuck {
		l.queued = nil
	}
	l.lmu.Unlock()
	if !stuck {
		for _, m := range queued {
			l.take(m)
		}
	}
}

// deliver is the network giving this bridge message id in room: at once while its
// account is connected, else once it is again. A bridge out of a client's reach is
// still connected to the network.
func (l *linkedBridge) deliver(room, id, body string) {
	m := &v1.Message{Id: id, RoomId: room, Sender: "wa:someone", Body: body, Timestamp: timestamppb.Now()}
	l.lmu.Lock()
	if l.stuck {
		l.queued = append(l.queued, m)
		l.lmu.Unlock()
		return
	}
	l.lmu.Unlock()
	l.take(m)
}

// take is m in this bridge's cache.
func (l *linkedBridge) take(m *v1.Message) {
	f := l.fakeBridge
	room := m.GetRoomId()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs[room] = append(f.msgs[room], m)
	f.changes = append(f.changes, m)
	f.changedAt = append(f.changedAt, time.Now())
	f.unread[room]++
	f.unreadV++
	f.ring()
}

// linkedWorld is two bridges linked to one WhatsApp account, the proxy over both, and
// what the network delivered and the client sent.
type linkedWorld struct {
	bridges []*linkedBridge
	store   *clientstore.Store
	client  backendv1connect.BackendServiceClient
	sp      *servedProxy
	lose    *atomic.Bool

	mu        sync.Mutex
	said      []string // the bodies the network delivered
	ids       int
	sends     int // client sends answered as sent
	failed    int // client sends answered with a failure, the client's to try again
	sentTxn   map[string]bool
	sendEvent map[string]bool
}

// testTimes are hold times short enough to pass in a test.
var testTimes = setup.FailoverTimes{StaleAfter: time.Second, MoveBackAfter: 2 * time.Second}

func newLinkedWorld(t *testing.T) *linkedWorld {
	t.Helper()
	w := &linkedWorld{sentTxn: map[string]bool{}, sendEvent: map[string]bool{}, lose: new(atomic.Bool)}
	log := slog.New(slog.DiscardHandler)
	var bridges []*bridge
	for _, name := range []string{"a", "b"} {
		f := newFakeBridge(map[string][]string{"Home": slices.Clone(waRooms)}, "Home")
		l := &linkedBridge{fakeBridge: f, name: name, lose: w.lose}
		_, h := backendv1connect.NewBackendServiceHandler(l)
		l.r = serveHandler(t, h)
		w.bridges = append(w.bridges, l)
		bridges = append(bridges, newBridge(config.Bridge{Name: name, ID: name}, l.r.upstream(), log))
	}
	path := filepath.Join(t.TempDir(), "proxy.db")
	w.store = openTestStore(t, path, newKey(t))
	rt := newRoutes(bridges, testTimes, log)
	w.sp = serveProxy(t, newProxy(t.Context(), rt, w.store, path, log), w.store)
	w.client = w.sp.client()
	t.Cleanup(func() { w.sp.stop(); _ = w.store.Close() })
	return w
}

// say is the network delivering a message to every bridge linked to the account.
func (w *linkedWorld) say(room string) {
	w.mu.Lock()
	w.ids++
	id, body := fmt.Sprintf("wa-%d", w.ids), fmt.Sprintf("message %d", w.ids)
	w.said = append(w.said, body)
	w.mu.Unlock()
	for _, l := range w.bridges {
		l.deliver(room, id, body)
	}
}

// send is the client sending through the proxy, as kith does, without a txn.
func (w *linkedWorld) send(t *testing.T) {
	t.Helper()
	res, err := w.client.Send(t.Context(), connect.NewRequest(&v1.SendRequest{RoomId: waRooms[0], Draft: &v1.Draft{Body: "hi"}}))
	w.mu.Lock()
	defer w.mu.Unlock()
	if err != nil {
		w.failed++
		return
	}
	w.sends++
	w.sendEvent[res.Msg.GetEventId()] = true
}

// settled is nil once every room is filled, every message delivered is in the store,
// and every send the client was told went out reached a bridge under one txn, never
// two. A room still to fill is not settled: its page would bring what a stream missed.
func (w *linkedWorld) settled(ctx context.Context) error {
	if rooms, err := w.store.Unfilled(ctx); err != nil || len(rooms) > 0 {
		return fmt.Errorf("rooms still to fill: %v %w", rooms, err)
	}
	w.mu.Lock()
	said, sends := slices.Clone(w.said), w.sends
	events := len(w.sendEvent)
	w.mu.Unlock()
	var bodies []string
	for _, room := range waRooms {
		rows, err := w.store.Timeline(ctx, room, timelineLimit)
		if err != nil {
			return err
		}
		for _, b := range rows {
			var m v1.Message
			if err := proto.Unmarshal(b, &m); err != nil {
				return err
			}
			bodies = append(bodies, m.GetBody())
		}
	}
	for _, body := range said {
		if !slices.Contains(bodies, body) {
			return fmt.Errorf("%q, delivered, is not in the store (it holds %v)", body, bodies)
		}
	}
	txns := map[string]bool{}
	for _, l := range w.bridges {
		l.lmu.Lock()
		for _, txn := range l.sent {
			if txn == "" {
				l.lmu.Unlock()
				return fmt.Errorf("bridge %s was sent a message without a txn", l.name)
			}
			txns[txn] = true
		}
		l.lmu.Unlock()
	}
	if events != sends {
		return fmt.Errorf("%d sends answered as sent gave %d messages", sends, events)
	}
	if len(txns) < sends || len(txns) > sends+w.failedNow() {
		return fmt.Errorf("%d sends answered as sent (%d failed) reached the bridges as %d txns", sends, w.failedNow(), len(txns))
	}
	return nil
}

func (w *linkedWorld) failedNow() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.failed
}

// up brings every bridge not gone back, reachable and holding the account.
func (w *linkedWorld) up() {
	for _, l := range w.bridges {
		if l.gone {
			continue
		}
		l.setStuck(false)
		l.r.setDown(false)
	}
}

// linkedEvents is what the generator orders: each bridge going out of reach and back,
// its account stuck and holding again, messages delivered, sends, and a send whose
// answer is lost after it went out.
var linkedEvents = []struct {
	name string
	do   func(t *testing.T, w *linkedWorld)
}{
	{"a goes out of reach", func(_ *testing.T, w *linkedWorld) { w.bridges[0].r.setDown(true) }},
	{"a comes back", func(_ *testing.T, w *linkedWorld) {
		if !w.bridges[0].gone {
			w.bridges[0].r.setDown(false)
		}
	}},
	{"a is gone for good", func(_ *testing.T, w *linkedWorld) {
		w.bridges[0].gone = true
		w.bridges[0].r.setDown(true)
	}},
	{"a goes silent for good, its connections open", func(_ *testing.T, w *linkedWorld) {
		w.bridges[0].gone = true
		w.bridges[0].silent.Store(true)
	}},
	{"b goes out of reach", func(_ *testing.T, w *linkedWorld) { w.bridges[1].r.setDown(true) }},
	{"WhatsApp is stuck at a", func(_ *testing.T, w *linkedWorld) { w.bridges[0].setStuck(true) }},
	{"WhatsApp holds at a again", func(_ *testing.T, w *linkedWorld) { w.bridges[0].setStuck(false) }},
	{"a message", func(_ *testing.T, w *linkedWorld) { w.say(waRooms[0]) }},
	{"a message in the other chat", func(_ *testing.T, w *linkedWorld) { w.say(waRooms[1]) }},
	{"a send", func(t *testing.T, w *linkedWorld) { w.send(t) }},
	{"a send whose answer is lost", func(t *testing.T, w *linkedWorld) {
		reachable := 0
		for _, l := range w.bridges {
			if !l.r.down.Load() {
				reachable++
			}
		}
		failed := w.failedNow()
		w.lose.Store(true)
		w.send(t)
		w.lose.Store(false)
		if reachable == len(w.bridges) && w.failedNow() > failed {
			t.Error("a send whose answer was lost failed, though the other bridge was there to take it")
		}
	}},
	{"a moment passes", func(_ *testing.T, _ *linkedWorld) { time.Sleep(testTimes.StaleAfter + 500*time.Millisecond) }},
}

// Concurrent, merging two bridges' copies: from a settled start, every ordered pair
// of events (a bridge out of reach and back, the account stuck at one and holding
// again, messages, sends and a send whose answer is lost), each followed by a message,
// and every bridge back once done: once settled, every message the network delivered
// to a bridge is in the store, and every send the client was told went out reached the
// bridges under one txn, none without.
func TestAFailoverLosesNoMessageAndSendsOnce(t *testing.T) {
	t.Parallel()
	for _, first := range linkedEvents {
		for _, second := range linkedEvents {
			t.Run(first.name+", then "+second.name, func(t *testing.T) {
				t.Parallel()
				w := newLinkedWorld(t)
				w.say(waRooms[0])
				eventually(t, settle, "the store settled at the start", func() error { return w.settled(t.Context()) })
				first.do(t, w)
				w.say(waRooms[0])
				second.do(t, w)
				w.say(waRooms[1])
				w.up()
				eventually(t, settle, "the store settled after the events", func() error { return w.settled(t.Context()) })
			})
		}
	}
}

// Merges two writers: with the account served from b, the answers that list rooms
// come from b, and Status names b for it.
func TestAnAccountIsAnsweredFromItsBridge(t *testing.T) {
	t.Parallel()
	w := newLinkedWorld(t)
	w.bridges[0].setStuck(true)
	w.say(waRooms[0])
	eventually(t, settle, "the account on b", func() error {
		res, err := w.client.Status(t.Context(), connect.NewRequest(&v1.StatusRequest{}))
		if err != nil {
			return err
		}
		if n := res.Msg.GetNetworks(); len(n) != 1 || n[0].GetBridge() != "b" || !n[0].GetCaughtUp() {
			return fmt.Errorf("Status's accounts = %v, want WhatsApp from b alone", n)
		}
		return nil
	})
	res, err := w.client.CachedUnread(t.Context(), inProfile(&v1.CachedUnreadRequest{}, "Home"))
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range res.Msg.GetUnread() {
		if u.GetRoomId() == waRooms[0] && u.GetNotifications() != 1 {
			t.Errorf("%s's unread = %d, want b's 1 (a, stuck, never got it)", u.GetRoomId(), u.GetNotifications())
		}
	}
	if n := len(res.Msg.GetUnread()); n != len(waRooms) {
		t.Errorf("CachedUnread listed %d rooms, want each of the account's once: %v", n, res.Msg.GetUnread())
	}
}

// serveHandler serves h, cut on down as serveFake's is.
func serveHandler(t *testing.T, h http.Handler) *reachable {
	t.Helper()
	r := &reachable{srv: httptest.NewServer(h)}
	t.Cleanup(r.srv.Close)
	return r
}

// serveProxy serves p on a socket of its own and runs it, as serveProxyOf does.
func serveProxy(t *testing.T, p *proxy, store *clientstore.Store) *servedProxy {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "proxy.sock")
	ln, err := daemon.Listen(t.Context(), socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: p.handler(), ReadHeaderTimeout: time.Minute}
	go func() { _ = srv.Serve(ln) }()
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan struct{})
	go func() { defer close(ran); p.run(ctx) }()
	sp := &servedProxy{p: p, store: store, socket: socket}
	var once sync.Once
	sp.stop = func() { once.Do(func() { cancel(); <-ran; _ = srv.Close() }) }
	t.Cleanup(sp.stop)
	return sp
}
