package signal

import (
	"strconv"
	"testing"
	"time"
)

// One txn goes at its own time (Signal's message ID) on every bridge, and a retry here
// keeps the time it first went at even once the txn is too old to derive from.
func TestATxnGoesAtOneSentTimeOnEveryBridge(t *testing.T) {
	t.Parallel()
	here, elsewhere := New(nil, nil, nil, Paths{}, nil, nil), New(nil, nil, nil, Paths{}, nil, nil)
	minted := time.Now().Add(-2 * time.Second).UnixMilli()
	txn := "kith-" + strconv.FormatInt(minted, 10) + "-0a1b"
	if a, b := here.sentAt(txn), elsewhere.sentAt(txn); a != uint64(minted) || b != a {
		t.Errorf("one txn minted at %d went at %d here and %d on another bridge", minted, a, b)
	}
	stale := "kith-1000-0a1b"
	first := here.sentAt(stale)
	if first == 1000 {
		t.Error("a stale txn was dated in the past")
	}
	time.Sleep(2 * time.Millisecond) // a retry comes later
	if again := here.sentAt(stale); again != first {
		t.Errorf("a retry of a stale txn went at %d, the first try at %d", again, first)
	}
}
