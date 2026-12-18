package setup

import (
	"fmt"
	"strings"
	"time"

	"github.com/EugeneShtoka/kith/internal/config"
)

// The client's hold times by default (planning/design-failover.md, call 7).
const (
	DefaultStaleAfter    = 90 * time.Second
	DefaultMoveBackAfter = 2 * time.Minute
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
