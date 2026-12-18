package config

import "cmp"

// Failover is [failover]: how long failover between bridges waits before each move
// (planning/design-failover.md, call 7), as durations ("90s", "2m"); unset is the
// default. A device's own overrides config.toml's key by key.
type Failover struct {
	// StaleAfter is how long a bridge may say nothing before kith-proxy takes its
	// accounts elsewhere; a dropped connection moves them at once.
	StaleAfter string `toml:"stale_after"`
	// MoveBackAfter is how long a higher bridge must hold an account before kith-proxy
	// moves it back there.
	MoveBackAfter string `toml:"move_back_after"`
}

// BridgeFailover is config.toml's [failover]: the client's hold times every device
// shares, and a standby bridge's, which only kithd reads.
type BridgeFailover struct {
	// StaleAfter and MoveBackAfter are Failover's, every device's (Client).
	StaleAfter    string `toml:"stale_after"`
	MoveBackAfter string `toml:"move_back_after"`
	// Priority is this bridge's standby priority (design-failover.md, call 3), higher
	// first; 0 is none: never on standby. A key of this machine's (Local), read by kithd.
	Priority int `toml:"priority"`
	// StandDownAfter is how long a higher bridge must hold an account before a standby
	// bridge lets its own connection go.
	StandDownAfter string `toml:"stand_down_after"`
	// TakeOverAfter is how long a standby bridge waits with no higher bridge holding an
	// account before it connects it.
	TakeOverAfter string `toml:"take_over_after"`
	// StandbyConnectEvery is how often a standby bridge connects an account it stands by
	// for until caught up, so the network keeps its linked device.
	StandbyConnectEvery string `toml:"standby_connect_every"`
	// StandbyConnectGMessagesEvery is StandbyConnectEvery for Google Messages, whose
	// connect takes the one web session from the bridge using it.
	StandbyConnectGMessagesEvery string `toml:"standby_connect_gmessages_every"`
}

// Client is the keys every device's kith-proxy reads.
func (f BridgeFailover) Client() Failover {
	return Failover{StaleAfter: f.StaleAfter, MoveBackAfter: f.MoveBackAfter}
}

// Over is f with each key it leaves unset taken from shared: a device's over the bridge's.
func (f Failover) Over(shared Failover) Failover {
	return Failover{
		StaleAfter:    cmp.Or(f.StaleAfter, shared.StaleAfter),
		MoveBackAfter: cmp.Or(f.MoveBackAfter, shared.MoveBackAfter),
	}
}
