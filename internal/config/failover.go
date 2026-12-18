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

// Over is f with each key it leaves unset taken from shared: a device's over the bridge's.
func (f Failover) Over(shared Failover) Failover {
	return Failover{
		StaleAfter:    cmp.Or(f.StaleAfter, shared.StaleAfter),
		MoveBackAfter: cmp.Or(f.MoveBackAfter, shared.MoveBackAfter),
	}
}
