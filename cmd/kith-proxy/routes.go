package main

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// bridge is one kithd of the device's [[bridge]] list, as the proxy reaches it.
type bridge struct {
	conf    config.Bridge
	up      daemon.Upstream
	client  backendv1connect.BackendServiceClient
	forward http.Handler
}

func newBridge(conf config.Bridge, up daemon.Upstream, log *slog.Logger) *bridge {
	return &bridge{
		conf: conf, up: up, forward: up.Forward(log),
		client: backendv1connect.NewBackendServiceClient(up.Client, up.Scheme+"://kithd"),
	}
}

// routes is where each account is served from: every bridge's beat, and the chooser's
// verdict on them. A switch ends the clients' streams (turn), which reopen where the
// accounts are now.
type routes struct {
	bridges []*bridge
	log     *slog.Logger

	mu      sync.Mutex
	seen    []seen
	chooser *chooser
	// names is each bridge's accounts as its Status names them (network and account) by
	// their rooms' owner, as its Accounts said last.
	names []map[accountName]string
	turn  chan struct{}
	// resume is, per bridge, the earliest time its Messages stream must be replayed from
	// for an account moved to it; kick ends that stream so it reopens from there.
	resume []time.Time
	kick   []chan struct{}
}

// accountName is an account as Status names it.
type accountName struct{ network, account string }

func newRoutes(bridges []*bridge, times setup.FailoverTimes, log *slog.Logger) *routes {
	r := &routes{
		bridges: bridges, log: log, seen: make([]seen, len(bridges)), chooser: newChooser(times, time.Now()),
		names: make([]map[accountName]string, len(bridges)), turn: make(chan struct{}),
		resume: make([]time.Time, len(bridges)), kick: make([]chan struct{}, len(bridges)),
	}
	for i := range bridges {
		r.kick[i] = make(chan struct{})
	}
	return r
}

// beatEvery is how often the chooser looks again while no beat arrives: a beat going
// stale is noticed within it.
const beatEvery = time.Second

// run follows every bridge's Beat, and has the chooser look again each beatEvery, until
// ctx ends.
func (r *routes) run(ctx context.Context) {
	var wg sync.WaitGroup
	for i := range r.bridges {
		wg.Go(func() { r.follow(ctx, i) })
	}
	t := time.NewTicker(beatEvery)
	defer t.Stop()
	for {
		r.choose(time.Now())
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case <-t.C:
		}
	}
}

// follow keeps bridge i's beat in seen until ctx ends, opening its stream again each
// time it ends.
func (r *routes) follow(ctx context.Context, i int) {
	b := r.bridges[i]
	for ctx.Err() == nil {
		st, err := b.client.Beat(ctx, connect.NewRequest(&v1.BeatRequest{}))
		if err == nil {
			for st.Receive() {
				r.heard(ctx, i, st.Msg().GetStatus(), time.Now())
			}
			err = st.Err()
			_ = st.Close()
		}
		if ctx.Err() != nil {
			return
		}
		r.log.Debug("a bridge's beat ended", "bridge", b.conf.Name, "err", err)
		r.mu.Lock()
		r.seen[i].open, r.seen[i].failed = false, true
		r.mu.Unlock()
		r.choose(time.Now())
		sleep(ctx, retryAfter)
	}
}

// heard records bridge i's beat st, arrived at at.
//
// shortcut: each account is judged held against the beat's arrival on this machine's
// clock, so a bridge whose clock is off by more than a network's alive window is
// misjudged; carry the bridge's own time in the beat if that shows.
func (r *routes) heard(ctx context.Context, i int, st *v1.StatusResponse, at time.Time) {
	r.mu.Lock()
	names := r.names[i]
	r.mu.Unlock()
	if missingName(names, st) {
		names = r.readNames(ctx, i, names)
	}
	owners := map[string]bool{}
	for _, n := range st.GetNetworks() {
		owner, ok := names[accountName{n.GetNetwork(), n.GetAccount()}]
		if !ok {
			continue
		}
		held, _ := statusOf(n).Held(at)
		owners[owner] = held
	}
	r.mu.Lock()
	r.seen[i] = seen{open: true, at: at, priority: st.GetPriority(), owners: owners}
	r.mu.Unlock()
	r.choose(time.Now())
}

func missingName(names map[accountName]string, st *v1.StatusResponse) bool {
	for _, n := range st.GetNetworks() {
		if _, ok := names[accountName{n.GetNetwork(), n.GetAccount()}]; !ok {
			return true
		}
	}
	return false
}

// readNames reads bridge i's accounts again; a failure keeps those known.
func (r *routes) readNames(ctx context.Context, i int, was map[accountName]string) map[accountName]string {
	res, err := r.bridges[i].client.Accounts(ctx, connect.NewRequest(&v1.AccountsRequest{}))
	if err != nil {
		r.log.Debug("reading a bridge's accounts", "bridge", r.bridges[i].conf.Name, "err", err)
		return was
	}
	names := map[accountName]string{}
	for _, a := range res.Msg.GetAccounts() {
		names[accountName{a.GetNetwork(), a.GetName()}] = a.GetOn()
	}
	r.mu.Lock()
	r.names[i] = names
	r.mu.Unlock()
	return names
}

// statusOf is a beat's account as daemon.NetworkStatus.Held reads it.
func statusOf(n *v1.NetworkStatus) daemon.NetworkStatus {
	s := daemon.NetworkStatus{
		Network: n.GetNetwork(), Account: n.GetAccount(), Detail: n.GetDetail(),
		CaughtUp: n.GetCaughtUp(), NotOurs: n.GetNotOurs(), KeysReady: n.GetKeysReady(),
	}
	if n.GetPhase() == v1.NetworkPhase_NETWORK_PHASE_ONLINE {
		s.Phase = daemon.PhaseOnline
	}
	if ts := n.GetOnlineAt(); ts != nil {
		s.At = ts.AsTime()
	}
	if ts := n.GetAliveAt(); ts != nil {
		s.AliveAt = ts.AsTime()
	}
	return s
}

// choose has the chooser look at the bridges as of now; a move ends the clients'
// streams, and has the bridge moved to replay its messages from when the last one was
// heard holding the account.
func (r *routes) choose(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	moves := r.chooser.choose(now, r.seen)
	if len(moves) == 0 {
		return
	}
	for _, m := range moves {
		from := "none"
		if m.from >= 0 {
			from = r.bridges[m.from].conf.Name
		}
		r.log.Info("an account moves to another bridge", "account", m.owner, "from", from, "to", r.bridges[m.to].conf.Name)
		heard := m.heard
		if m.from < 0 {
			// Its first bridge has followed its stream since the start, passing over the
			// account's messages until now.
			heard = r.chooser.start
		}
		if heard.IsZero() {
			continue
		}
		r.againLocked(m.to, heard)
		close(r.kick[m.to])
		r.kick[m.to] = make(chan struct{})
	}
	close(r.turn)
	r.turn = make(chan struct{})
}

// now is a channel closed at the next move.
func (r *routes) now() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.turn
}

// ownerOf is the owner of the account an ID belongs to (a room's, an event's, an
// account's own "on"); "" for an ID of none, a person's.
func ownerOf(id string) string {
	p := domain.ParseID(id)
	if p.Network == "" || p.Account == "" {
		return ""
	}
	return string(domain.AccountRooms(p.Network, p.Account))
}

// at is the bridge the account owner is served from, and whether it has one; an
// account no beat names yet has none.
func (r *routes) at(owner string) (int, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.chooser.active[owner]
	return b, ok
}

// primary is the bridge for what names no account: the first ranked whose beat is
// fresh, else the first.
func (r *routes) primary() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.primaryLocked(time.Now())
}

func (r *routes) primaryLocked(now time.Time) int {
	for _, b := range ranked(r.seen) {
		if r.seen[b].fresh(now, r.chooser.times.StaleAfter) {
			return b
		}
	}
	return 0
}

// bridgeFor is the bridge a call about owner goes to: its account's, else primary.
func (r *routes) bridgeFor(owner string) int {
	if b, ok := r.at(owner); ok && owner != "" {
		return b
	}
	return r.primary()
}

// inUse is the bridges some account is served from, primary first: the bridges the
// answers that list accounts are asked of.
func (r *routes) inUse() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	bridges := []int{r.primaryLocked(time.Now())}
	for _, b := range r.chooser.active {
		if !slices.Contains(bridges, b) {
			bridges = append(bridges, b)
		}
	}
	return bridges
}

// serves reports whether bridge b's word on owner is the one kept: owner served from
// b, or not placed yet and b the primary.
func (r *routes) serves(owner string, b int) bool {
	at, ok := r.at(owner)
	if ok {
		return at == b
	}
	return r.primary() == b
}

// replay is the time bridge b's Messages stream is to resume from, cleared, and a
// channel closed when an account moves to b; zero: from where it stood.
func (r *routes) replay(b int) (time.Time, <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t := r.resume[b]
	r.resume[b] = time.Time{}
	return t, r.kick[b]
}

// again has bridge b's stream resume from t, unless from earlier already.
func (r *routes) again(b int, t time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.againLocked(b, t)
}

func (r *routes) againLocked(b int, t time.Time) {
	if t.IsZero() {
		return
	}
	if was := r.resume[b]; was.IsZero() || t.Before(was) {
		r.resume[b] = t
	}
}

// nameOf is bridge b's account n's owner, as its Accounts said.
func (r *routes) nameOf(b int, n accountName) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	owner, ok := r.names[b][n]
	return owner, ok
}
