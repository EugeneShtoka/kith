package domain

import "time"

// MatrixSession is one session (a Matrix device) logged in to an account, as its
// homeserver lists it. Current is the session kithd itself runs on.
type MatrixSession struct {
	ID         string
	Name       string
	LastSeenIP string
	LastSeen   time.Time // zero: never seen
	Current    bool
}
