package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/BurntSushi/toml"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// A standby bridge (planning/design-failover.md, step 6) has a priority, and connects
// only the accounts no bridge of higher priority holds. It hears each other bridge's
// beat; an account it connects is let go once a higher bridge has held it for
// stand_down_after, and taken back once none has for take_over_after. An account on
// standby is connected now and then until caught up, so its network keeps the linked
// device. Standing down is the network being handed the config without the account,
// as a reload removing it would: the session stays, and the rooms.

// standbyFirstWait is how long, from kithd's start, an account whose owner is known
// waits for the beats of the bridges not heard yet before it connects: started
// together, a standby bridge would otherwise take what a higher one holds.
const standbyFirstWait = 10 * time.Second

// standbyVisitFor is how long a standby account's connect may take to catch up before
// it is let go again, and standbyVisitRetry how soon one that did not is tried again.
const (
	standbyVisitFor   = 15 * time.Minute
	standbyVisitRetry = time.Hour
)

// standbyAccount is one of this bridge's accounts as the rule reads it.
type standbyAccount struct {
	Network, Name string
	// On is its rooms' owner, as the other bridges' beats name it; empty while it was
	// never connected here.
	On string
	// CaughtUp is it online and caught up here, as of OnlineAt (its last connect).
	CaughtUp bool
	OnlineAt time.Time
}

func (a standbyAccount) key() string { return NetworkStatus{Network: a.Network, Account: a.Name}.key() }

// standbyPeer is another bridge of the mesh as its beat was last heard.
type standbyPeer struct {
	ID, Name string
	// Open is its Beat stream open; At when its last beat arrived (zero: never);
	// Failed its stream ended or was refused since kithd started.
	Open, Failed bool
	At           time.Time
	Priority     int32
	// Held is each account it serves, by owner, and whether its last beat said it holds it.
	Held map[string]bool
	// Visiting is each account it has on standby but connected now, to stay linked.
	Visiting map[string]bool
}

// standbyVerdict is what the rule makes of one account: connect it or not, whether it
// is on standby, and the bridge holding it then.
type standbyVerdict struct {
	Connect, Standby bool
	HeldBy           string
}

// standbyMark is the rule's own record of one account.
type standbyMark struct {
	// decided is the first choice made; active it connected for good.
	decided, active bool
	// heldSince and freeSince are since when a higher bridge has, or none has, held it.
	heldSince, freeSince time.Time
	// caughtUp is when it was last seen caught up here; visiting is it connected only
	// to stay linked, since tried.
	caughtUp time.Time
	visiting bool
	tried    time.Time
}

// standbyRule decides, account by account, whether this bridge connects it.
type standbyRule struct {
	times setup.Standby
	self  string // this bridge's device ID: equal priorities go to the lower ID
	start time.Time
	marks map[string]*standbyMark
}

func newStandbyRule(times setup.Standby, self string, start time.Time) *standbyRule {
	return &standbyRule{times: times, self: self, start: start, marks: map[string]*standbyMark{}}
}

// step decides every account in own as the peers stand at now.
func (r *standbyRule) step(now time.Time, own []standbyAccount, peers []standbyPeer) map[string]standbyVerdict {
	above := r.above(peers)
	waiting := now.Sub(r.start) < standbyFirstWait &&
		(len(peers) == 0 || slices.ContainsFunc(peers, func(p standbyPeer) bool { return p.At.IsZero() && !p.Failed }))
	out := make(map[string]standbyVerdict, len(own))
	for _, a := range own {
		m := r.marks[a.key()]
		if m == nil {
			m = &standbyMark{}
			r.marks[a.key()] = m
		}
		// Only a connection of this bridge's own counts: a standby account's row can
		// still say online from before it stood down.
		if a.CaughtUp && (m.active || m.visiting && !a.OnlineAt.Before(m.tried)) {
			m.caughtUp = now
		}
		if r.times.Priority == 0 {
			*m = standbyMark{decided: true, active: true, caughtUp: m.caughtUp}
			out[a.key()] = standbyVerdict{Connect: true}
			continue
		}
		holder := r.holder(now, above, a.On)
		switch holder {
		case "":
			m.heldSince = time.Time{}
			m.freeSince = cmp.Or(m.freeSince, now)
		default:
			m.freeSince = time.Time{}
			m.heldSince = cmp.Or(m.heldSince, now)
		}
		switch {
		case !m.decided && a.On == "":
			m.decided, m.active = true, true // connected to learn whose it is
		case !m.decided && !waiting:
			m.decided, m.active = true, holder == ""
		case m.decided && m.active && holder != "" && now.Sub(m.heldSince) >= r.times.StandDownAfter:
			m.active = false
		case m.decided && !m.active && holder == "" && now.Sub(m.freeSince) >= r.times.TakeOverAfter:
			m.active = true
		}
		if m.active {
			m.visiting = false
		} else {
			r.visit(now, a, m)
		}
		out[a.key()] = standbyVerdict{Connect: m.active || m.visiting, Standby: !m.active, HeldBy: holder}
	}
	return out
}

// visit connects a standby account once its network's interval passed since it was
// last caught up here, until it is caught up again or standbyVisitFor passed.
func (r *standbyRule) visit(now time.Time, a standbyAccount, m *standbyMark) {
	if m.caughtUp.IsZero() {
		m.caughtUp = now // never seen: counted from now, not connected at once
	}
	every := r.times.StandbyConnectEvery
	if a.Network == string(domain.ProtocolGMessages) {
		every = r.times.StandbyConnectGMessagesEvery
	}
	switch {
	case m.visiting && (!m.caughtUp.Before(m.tried) || now.Sub(m.tried) >= standbyVisitFor):
		m.visiting = false
	case !m.visiting && now.Sub(m.caughtUp) >= every && (m.tried.IsZero() || now.Sub(m.tried) >= standbyVisitRetry):
		m.visiting, m.tried = true, now
	}
}

// above is the peers heard with a higher priority than this bridge's, or the same and
// a lower ID, highest first (design-failover.md, call 3). A bridge never heard is not
// known to be above.
func (r *standbyRule) above(peers []standbyPeer) []standbyPeer {
	var out []standbyPeer
	for _, p := range peers {
		if !p.At.IsZero() && r.isAbove(p) {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b standbyPeer) int {
		return cmp.Or(cmp.Compare(b.Priority, a.Priority), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// isAbove is whether p ranks above this bridge.
func (r *standbyRule) isAbove(p standbyPeer) bool {
	return p.Priority > r.times.Priority || p.Priority == r.times.Priority && p.ID < r.self
}

// holder is the name of the highest bridge in above holding on at now, its beat fresh;
// "" for none.
func (r *standbyRule) holder(now time.Time, above []standbyPeer, on string) string {
	if on == "" {
		return ""
	}
	for _, p := range above {
		if p.Open && now.Sub(p.At) < r.times.StaleAfter && p.Held[on] {
			return cmp.Or(p.Name, p.ID) // a bridge paired with no name still holds
		}
	}
	return ""
}

// Standby runs the rule for kithd: it hears the other bridges' beats (Follow), hands
// each network the config without its accounts on standby, and tells State which they
// are. Safe for concurrent use.
type Standby struct {
	log   *slog.Logger
	state *State
	// told says the beat changed (Streams.AccountsChanged).
	told func()
	// hand gives the network named its config (network.UseConfig).
	hand func(ctx context.Context, network string, cfg config.Config)
	// takeBack has an account whose network keeps one session (Google Messages) take
	// it back from whoever took it.
	takeBack func(network, account string)
	// accounts is the connected accounts, with their owners (Router.Accounts).
	accounts func(ctx context.Context) ([]domain.Account, error)
	// path keeps each account's owner and when it was last caught up across restarts.
	path string
	// self is this bridge's device ID, "" while its key cannot be had: equal priorities
	// go to the lower ID, so it is asked again until known.
	self func() string

	// applying is held while networks are handed a config, so a reload and a step
	// never interleave.
	applying sync.Mutex
	mu       sync.Mutex
	cfg      config.Config
	rule     *standbyRule
	peers    map[string]*standbyPeer
	// off is the accounts handed to their networks as removed, by key.
	off   map[string]bool
	saved map[string]standbySaved
	// taken is each Google Messages account connected here whose session a bridge below
	// took and this one has not back yet, by key: when it last asked for it.
	taken map[string]time.Time
	wake  chan struct{}
}

// standbySaved is one account's line in the standby file.
type standbySaved struct {
	Network  string    `toml:"network"`
	Name     string    `toml:"name"`
	On       string    `toml:"on"`
	CaughtUp time.Time `toml:"caught_up"`
}

// NewStandby returns kithd's standby, self saying its device ID. hand gives one network
// its config; takeBack has a one-session account take its session back; accounts lists
// the connected accounts; told says the beat changed; path is where it keeps what it
// learned of each account.
func NewStandby(
	log *slog.Logger, state *State, self func() string, path string, told func(),
	hand func(ctx context.Context, network string, cfg config.Config), takeBack func(network, account string),
	accounts func(ctx context.Context) ([]domain.Account, error),
) *Standby {
	s := &Standby{
		log: log, state: state, told: told, hand: hand, takeBack: takeBack, accounts: accounts, path: path, self: self,
		peers: map[string]*standbyPeer{}, off: map[string]bool{}, saved: map[string]standbySaved{}, taken: map[string]time.Time{},
		wake: make(chan struct{}, 1),
	}
	s.saved = s.load()
	return s
}

// UseConfig takes cfg, at start (before the networks start) and on each reload, and
// hands every network cfg without the accounts on standby.
func (s *Standby) UseConfig(ctx context.Context, cfg config.Config) {
	times, err := setup.StandbyOf(cfg.Failover)
	if err != nil {
		s.log.Error("[failover] is refused; no account is on standby", "err", err) // validated before, so not reached
		times = setup.Standby{}
	}
	s.applying.Lock()
	defer s.applying.Unlock()
	s.mu.Lock()
	s.cfg = cfg
	if s.rule == nil {
		s.rule = newStandbyRule(times, "", time.Now())
	}
	s.rule.times = times
	s.mu.Unlock()
	verdicts := s.decide(ctx, time.Now())
	s.mu.Lock()
	s.off = map[string]bool{}
	for key, v := range verdicts {
		if !v.Connect {
			s.off[key] = true
		}
	}
	handed := s.handedLocked()
	s.mu.Unlock()
	for _, n := range cfg.Networks() {
		s.hand(ctx, n.Network(), handed)
	}
	s.show(times.Priority, verdicts)
}

// handedLocked is the config the networks are handed: s.cfg without s.off.
func (s *Standby) handedLocked() config.Config {
	return s.cfg.WithoutAccounts(func(network, name string) bool {
		return s.off[NetworkStatus{Network: network, Account: name}.key()]
	})
}

// Following reports whether this bridge has a priority, so the beats of the others
// are worth hearing.
func (s *Standby) Following() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rule != nil && s.rule.times.Priority > 0
}

// Run steps the rule every few seconds and on each beat or account change, until ctx
// ends.
func (s *Standby) Run(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.wake:
		}
		s.Step(ctx, time.Now())
	}
}

// Changed asks for a step soon: an account's state changed.
func (s *Standby) Changed() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Step decides every account at now and hands each network a change, one account a
// call, so no network reads two at once as a rename.
func (s *Standby) Step(ctx context.Context, now time.Time) {
	s.applying.Lock()
	defer s.applying.Unlock()
	s.mu.Lock()
	ready := s.rule != nil
	s.mu.Unlock()
	if !ready {
		return
	}
	verdicts := s.decide(ctx, now)
	keys := slices.Sorted(maps.Keys(verdicts))
	for _, key := range keys {
		v := verdicts[key]
		s.mu.Lock()
		if s.off[key] == !v.Connect {
			s.mu.Unlock()
			continue
		}
		if v.Connect {
			delete(s.off, key)
		} else {
			s.off[key] = true
		}
		handed, network := s.handedLocked(), networkOf(key)
		s.mu.Unlock()
		s.log.Info("standby", "account", key, "connect", v.Connect, "held_by", v.HeldBy)
		s.hand(ctx, network, handed)
	}
	s.mu.Lock()
	priority := s.rule.times.Priority
	back := s.toTakeBackLocked(ctx, now, verdicts)
	s.mu.Unlock()
	s.show(priority, verdicts)
	for _, key := range back {
		s.log.Info("standby: a lower bridge took the session; taking it back", "account", key)
		s.takeBack(networkOf(key), key[len(networkOf(key))+1:])
	}
}

// takeBackEvery is how often a session a lower bridge took is asked back until it is.
const takeBackEvery = 30 * time.Second

// toTakeBackLocked is each Google Messages account connected here for good whose one web
// session a bridge below took, to stay linked or for good, and which is to be asked back
// now: Google gives it back to no one. It is left to that bridge while it is only
// visiting. A session your browser took, no bridge connecting since, is left.
func (s *Standby) toTakeBackLocked(ctx context.Context, now time.Time, verdicts map[string]standbyVerdict) []string {
	online := map[string]bool{}
	networks := s.state.Networks(ctx, now)
	for i := range networks {
		online[networks[i].key()] = networks[i].Phase == PhaseOnline
	}
	var back []string
	for key, v := range verdicts {
		if networkOf(key) != string(domain.ProtocolGMessages) || !v.Connect || v.Standby {
			delete(s.taken, key)
			continue
		}
		on, visiting, held := s.saved[key].On, false, false
		for _, p := range s.peers {
			if on != "" && p.Open && now.Sub(p.At) < s.rule.times.StaleAfter && !s.rule.isAbove(*p) {
				visiting, held = visiting || p.Visiting[on], held || p.Held[on]
			}
		}
		asked, taken := s.taken[key]
		switch {
		case visiting || held:
			taken = true
			s.taken[key] = asked
		case online[key]:
			taken = false
			delete(s.taken, key)
		}
		if taken && !visiting && !online[key] && now.Sub(asked) >= takeBackEvery {
			s.taken[key] = now
			back = append(back, key)
		}
	}
	slices.Sort(back)
	return back
}

// networkOf is the network a NetworkStatus key names.
func networkOf(key string) string {
	for i := range len(key) {
		if key[i] == 0 {
			return key[:i]
		}
	}
	return key
}

// decide runs the rule over the accounts cfg names as they stand now, and keeps what
// it learned of each.
func (s *Standby) decide(ctx context.Context, now time.Time) map[string]standbyVerdict {
	owners := map[string]string{}
	if connected, err := s.accounts(ctx); err == nil {
		for _, a := range connected {
			owners[NetworkStatus{Network: string(a.Network), Account: a.Name}.key()] = string(a.On)
		}
	}
	rows := map[string]NetworkStatus{}
	networks := s.state.Networks(ctx, now)
	for i := range networks {
		rows[networks[i].key()] = networks[i]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var own []standbyAccount
	for _, n := range s.cfg.Networks() {
		for _, name := range n.AccountNames() {
			a := standbyAccount{Network: n.Network(), Name: name}
			row := rows[a.key()]
			a.On = cmp.Or(owners[a.key()], s.saved[a.key()].On)
			a.CaughtUp, a.OnlineAt = row.Phase == PhaseOnline && row.CaughtUp, row.At
			if saved := s.saved[a.key()].CaughtUp; s.rule.marks[a.key()] == nil && !saved.IsZero() {
				s.rule.marks[a.key()] = &standbyMark{caughtUp: saved}
			}
			own = append(own, a)
		}
	}
	peers := make([]standbyPeer, 0, len(s.peers))
	for _, p := range s.peers {
		peers = append(peers, *p)
	}
	if s.rule.self == "" {
		s.rule.self = s.self()
	}
	verdicts := s.rule.step(now, own, peers)
	s.keepLocked(own)
	return verdicts
}

// keepLocked writes the standby file when an account's owner changed, or its last
// catch-up moved by an hour or more.
func (s *Standby) keepLocked(own []standbyAccount) {
	changed := false
	next := map[string]standbySaved{}
	for _, a := range own {
		was := s.saved[a.key()]
		now := standbySaved{Network: a.Network, Name: a.Name, On: a.On, CaughtUp: was.CaughtUp}
		if m := s.rule.marks[a.key()]; m != nil && m.caughtUp.Sub(was.CaughtUp) >= time.Hour {
			now.CaughtUp = m.caughtUp.UTC().Truncate(time.Second)
		}
		changed = changed || now != was
		next[a.key()] = now
	}
	if !changed && len(next) == len(s.saved) {
		return
	}
	s.saved = next
	if err := s.save(); err != nil {
		s.log.Warn("keep the standby accounts", "err", err)
	}
}

// load reads the standby file, each account's mark seeded from it: none is no file yet.
func (s *Standby) load() map[string]standbySaved {
	var file struct {
		Accounts []standbySaved `toml:"account"`
	}
	out := map[string]standbySaved{}
	if _, err := toml.DecodeFile(s.path, &file); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.log.Warn("read the standby accounts; each counts from now", "path", s.path, "err", err)
		}
		return out
	}
	for _, a := range file.Accounts {
		out[NetworkStatus{Network: a.Network, Account: a.Name}.key()] = a
	}
	return out
}

// save writes s.saved, replacing the file whole.
func (s *Standby) save() error {
	var file struct {
		Accounts []standbySaved `toml:"account"`
	}
	for _, key := range slices.Sorted(maps.Keys(s.saved)) {
		file.Accounts = append(file.Accounts, s.saved[key])
	}
	body, err := toml.Marshal(file)
	if err != nil {
		return fmt.Errorf("daemon: encode the standby accounts: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("daemon: the standby accounts' folder: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return fmt.Errorf("daemon: write the standby accounts: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return fmt.Errorf("daemon: write the standby accounts: %w", err)
	}
	return nil
}

// show tells State the priority and the accounts on standby, and the clients if that
// changed what the beat says.
func (s *Standby) show(priority int32, verdicts map[string]standbyVerdict) {
	var rows []NetworkStatus
	for key, v := range verdicts {
		if v.Standby {
			n := NetworkStatus{Network: networkOf(key), Account: key[len(networkOf(key))+1:], HeldBy: v.HeldBy}
			if !v.Connect {
				n.Phase = PhaseConnecting // let go: its row may say online from before
			}
			rows = append(rows, n)
		}
	}
	if s.state.UseStandby(priority, rows) && s.told != nil {
		s.told()
	}
}

// Follow hears the beat of the bridge id (called name in the roster) through client
// while ctx lasts and this bridge has a priority; the accounts it names are read from
// its Accounts.
func (s *Standby) Follow(ctx context.Context, id, name string, client backendv1connect.BackendServiceClient) {
	defer s.forget(id)
	for ctx.Err() == nil {
		if !s.Following() {
			if !sleepUntil(ctx, meshRecheck) {
				return
			}
			continue
		}
		st, err := client.Beat(ctx, connect.NewRequest(&v1.BeatRequest{}))
		if err == nil {
			owners := map[accountName]string{}
			for st.Receive() {
				owners = s.heard(ctx, id, name, client, owners, st.Msg().GetStatus(), time.Now())
			}
			err = st.Err()
			_ = st.Close()
		}
		if ctx.Err() != nil {
			return
		}
		s.log.Debug("a bridge's beat ended", "bridge", name, "err", err)
		s.mu.Lock()
		p := s.peers[id]
		if p == nil {
			p = &standbyPeer{ID: id, Name: name}
			s.peers[id] = p
		}
		p.Open, p.Failed = false, true
		s.mu.Unlock()
		s.Changed()
		if !sleepUntil(ctx, 5*time.Second) {
			return
		}
	}
}

// accountName is an account as a beat names it.
type accountName struct{ network, account string }

// heard records bridge id's beat st, arrived at at, reading its accounts' owners again
// when it names one not known; it returns the owners known.
func (s *Standby) heard(
	ctx context.Context, id, name string, client backendv1connect.BackendServiceClient,
	owners map[accountName]string, st *v1.StatusResponse, at time.Time,
) map[accountName]string {
	if slices.ContainsFunc(st.GetNetworks(), func(n *v1.NetworkStatus) bool {
		_, ok := owners[accountName{n.GetNetwork(), n.GetAccount()}]
		return !ok
	}) {
		if res, err := client.Accounts(ctx, connect.NewRequest(&v1.AccountsRequest{})); err == nil {
			owners = map[accountName]string{}
			for _, a := range res.Msg.GetAccounts() {
				owners[accountName{a.GetNetwork(), a.GetName()}] = a.GetOn()
			}
		}
	}
	held, visiting := map[string]bool{}, map[string]bool{}
	for _, n := range st.GetNetworks() {
		if owner, ok := owners[accountName{n.GetNetwork(), n.GetAccount()}]; ok {
			row := BeatStatus(n)
			held[owner], _ = row.Held(at)
			visiting[owner] = row.Standby && row.Phase == PhaseOnline
		}
	}
	s.mu.Lock()
	s.peers[id] = &standbyPeer{ID: id, Name: name, Open: true, At: at, Priority: st.GetPriority(), Held: held, Visiting: visiting}
	s.mu.Unlock()
	s.Changed()
	return owners
}

// forget drops a bridge no longer in the roster.
func (s *Standby) forget(id string) {
	s.mu.Lock()
	delete(s.peers, id)
	s.mu.Unlock()
	s.Changed()
}

// BeatStatus is a beat's account as NetworkStatus.Held reads it.
func BeatStatus(n *v1.NetworkStatus) NetworkStatus {
	s := NetworkStatus{
		Network: n.GetNetwork(), Account: n.GetAccount(), Detail: n.GetDetail(),
		CaughtUp: n.GetCaughtUp(), NotOurs: n.GetNotOurs(), KeysReady: n.GetKeysReady(),
		Standby: n.GetStandby(), HeldBy: n.GetHeldBy(),
	}
	if n.GetPhase() == v1.NetworkPhase_NETWORK_PHASE_ONLINE {
		s.Phase = PhaseOnline
	}
	if ts := n.GetOnlineAt(); ts != nil {
		s.At = ts.AsTime()
	}
	if ts := n.GetAliveAt(); ts != nil {
		s.AliveAt = ts.AsTime()
	}
	return s
}
