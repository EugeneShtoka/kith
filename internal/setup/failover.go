package setup

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/EugeneShtoka/kith/internal/config"
)

// The client's hold times by default (planning/design-failover.md, call 7).
const (
	DefaultStaleAfter    = 90 * time.Second
	DefaultMoveBackAfter = 2 * time.Minute
)

// A standby bridge's by default (planning/design-failover.md, call 7; Google Messages'
// decided 2026-12-18).
const (
	DefaultStandDownAfter               = 2 * time.Minute
	DefaultTakeOverAfter                = 5 * time.Minute
	DefaultStandbyConnectEvery          = 24 * time.Hour
	DefaultStandbyConnectGMessagesEvery = 240 * time.Hour
)

// FailoverTimes is [failover] as kith-proxy reads it, resolved.
type FailoverTimes struct {
	StaleAfter    time.Duration
	MoveBackAfter time.Duration
}

// Failover resolves [failover], refusing a key that is not a positive duration.
func Failover(f config.Failover) (FailoverTimes, error) {
	stale, err := holdTime("failover.stale_after", f.StaleAfter, DefaultStaleAfter)
	if err != nil {
		return FailoverTimes{}, err
	}
	back, err := holdTime("failover.move_back_after", f.MoveBackAfter, DefaultMoveBackAfter)
	if err != nil {
		return FailoverTimes{}, err
	}
	return FailoverTimes{StaleAfter: stale, MoveBackAfter: back}, nil
}

func holdTime(key, spelled string, def time.Duration) (time.Duration, error) {
	spelled = strings.TrimSpace(spelled)
	if spelled == "" {
		return def, nil
	}
	d, err := time.ParseDuration(spelled)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s: %q is not a positive duration (try \"90s\")", key, spelled)
	}
	return d, nil
}

// Standby is [failover] as kithd reads it, resolved: its priority and a standby
// bridge's hold times.
type Standby struct {
	Priority                     int32
	StaleAfter                   time.Duration
	StandDownAfter               time.Duration
	TakeOverAfter                time.Duration
	StandbyConnectEvery          time.Duration
	StandbyConnectGMessagesEvery time.Duration
}

// StandbyOf resolves [failover] for kithd, refusing a negative priority and a key that
// is not a positive duration.
func StandbyOf(f config.BridgeFailover) (Standby, error) {
	if f.Priority < 0 || f.Priority > math.MaxInt32 {
		return Standby{}, fmt.Errorf("failover.priority: %d is not 0 or a positive number", f.Priority)
	}
	times, err := Failover(f.Client())
	if err != nil {
		return Standby{}, err
	}
	s := Standby{Priority: int32(f.Priority), StaleAfter: times.StaleAfter}
	for _, k := range []struct {
		key, spelled string
		def          time.Duration
		into         *time.Duration
	}{
		{"failover.stand_down_after", f.StandDownAfter, DefaultStandDownAfter, &s.StandDownAfter},
		{"failover.take_over_after", f.TakeOverAfter, DefaultTakeOverAfter, &s.TakeOverAfter},
		{"failover.standby_connect_every", f.StandbyConnectEvery, DefaultStandbyConnectEvery, &s.StandbyConnectEvery},
		{"failover.standby_connect_gmessages_every", f.StandbyConnectGMessagesEvery, DefaultStandbyConnectGMessagesEvery, &s.StandbyConnectGMessagesEvery},
	} {
		if *k.into, err = holdTime(k.key, k.spelled, k.def); err != nil {
			return Standby{}, err
		}
	}
	return s, nil
}
