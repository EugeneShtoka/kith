package domain

import (
	"strconv"
	"testing"
	"time"
)

// A txn's time is its message's only while fresh: a queued send, one held through an
// outage, a client clock far off, or a txn from before the time was in it (the window
// minted kith-<uuid>, whose first group can be all digits) goes at the time it is sent.
func TestATxnsTimeIsTakenOnlyWhileFresh(t *testing.T) {
	t.Parallel()
	now := time.UnixMilli(1_765_000_000_000)
	at := func(d time.Duration) string {
		return "kith-" + strconv.FormatInt(now.Add(d).UnixMilli(), 10) + "-0a1b2c"
	}
	for _, c := range []struct {
		txn  string
		want bool
	}{
		{at(0), true},
		{at(-txnFresh), true},
		{at(txnFresh), true},
		{at(-txnFresh - time.Millisecond), false},
		{at(txnFresh + time.Millisecond), false},
		{"kith-12345678-9abc-4def-8123-456789abcdef", false},
		{"kith-0a1b2c3d4e5f60718293a4b5", false},
		{"kith-" + strconv.FormatInt(now.UnixMilli(), 10), false},
		{"other-" + strconv.FormatInt(now.UnixMilli(), 10) + "-x", false},
		{"", false},
	} {
		if _, ok := TxnTime(c.txn, now); ok != c.want {
			t.Errorf("TxnTime(%q) ok = %v, want %v", c.txn, ok, c.want)
		}
	}
	if got, _ := TxnTime(at(-time.Second), now); !got.Equal(now.Add(-time.Second)) {
		t.Errorf("TxnTime = %v, want %v", got, now.Add(-time.Second))
	}
	minted := NewTxnID()
	if _, ok := TxnTime(minted, time.Now()); !ok {
		t.Errorf("a fresh %q has no time", minted)
	}
}

// Every bridge derives one Meta ID from one txn: its time above, its own bits below.
func TestATxnIsOneMetaIDOnEveryBridge(t *testing.T) {
	t.Parallel()
	now := time.Now()
	one, two := NewTxnID(), NewTxnID()
	a, okA := TxnEpochID(one, now)
	b, _ := TxnEpochID(one, now.Add(time.Minute)) // another bridge, a minute on
	c, _ := TxnEpochID(two, now)
	if !okA || a != b {
		t.Errorf("one txn gave %d and %d", a, b)
	}
	if a == c {
		t.Error("two txns gave one ID")
	}
	if tm, _ := TxnTime(one, now); a>>22 != tm.UnixMilli() {
		t.Errorf("%d does not carry the txn's time %v", a, tm)
	}
	if _, ok := TxnEpochID("kith-0a1b2c3d4e5f60718293a4b5", now); ok {
		t.Error("a txn without a time gave an ID")
	}
}
