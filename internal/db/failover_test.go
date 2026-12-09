package db

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// A client failing over resumes at a second bridge from the time it last heard the
// first, less the grace (daemon.resumeGrace), and folds in what the second replays
// (design-failover.md step 3). Both bridges take one message's history, each in its
// own order at its own times; the client follows the first until just before one of
// its steps, then resumes at the second. Once both have settled, the client's row
// equals one bridge's cache.
//
// The second bridge's times are the earliest the grace covers: each step reaches it
// 30 s before the first had it (or as soon after as its own order allows), and its
// clock is 90 s slow. A later schedule only replays more, and a replay ends on the
// second bridge's row.
func TestASecondBridgeResumedFromATimeSettlesAlike(t *testing.T) {
	t.Parallel()
	const (
		grace = 2 * time.Minute
		lead  = 30 * time.Second
		skew  = -90 * time.Second
	)
	tie1, tie2 := stepEdit1, stepEdit2
	tie1.name, tie2.name = "e1=", "e2="
	tie1.msg.EditedAt, tie1.msg.Timestamp = time.UnixMilli(8000), time.UnixMilli(8000)
	tie2.msg.EditedAt, tie2.msg.Timestamp = time.UnixMilli(8000), time.UnixMilli(8000)

	for _, tc := range []struct {
		name   string
		first  []historyStep
		second []historyStep
	}{
		{"edits", []historyStep{stepOrig, stepEdit1, stepEdit2}, nil},
		{"edits and a redaction", []historyStep{stepOrig, stepEdit1, stepEdit2, stepRedact}, nil},
		{"edits in one millisecond and a redaction", []historyStep{stepOrig, tie1, tie2, stepRedact}, nil},
	} {
		if tc.second == nil {
			tc.second = tc.first
		}
		for _, gap := range []time.Duration{0, time.Second, time.Minute} {
			t.Run(fmt.Sprintf("%s, %v apart", tc.name, gap), func(t *testing.T) {
				t.Parallel()
				ctx := context.Background()
				firsts := stepOrders(tc.first)
				held := make([][][]domain.Message, len(firsts)) // each order's row after each step
				for i, order := range firsts {
					held[i] = historyHeld(t, order)
				}
				var replayed, skipped int
				for _, second := range stepOrders(tc.second) {
					b, last, settled := secondBridge(t, second)
					for i, first := range firsts {
						// When each step reached the first bridge, and the second.
						reachedFirst := map[string]time.Time{}
						for j, s := range first {
							reachedFirst[s.name] = resumeBase.Add(time.Duration(j) * gap)
						}
						reachedSecond := make([]time.Time, len(second))
						for j, s := range second {
							reachedSecond[j] = reachedFirst[s.name].Add(-lead)
							if j > 0 && reachedSecond[j].Before(reachedSecond[j-1]) {
								reachedSecond[j] = reachedSecond[j-1]
							}
						}
						stamp := reachedSecond[last-1].Add(skew)
						if _, err := b.db.ExecContext(ctx, "UPDATE message_change_times SET at_ms = ? WHERE event_id = ?",
							stamp.UnixMilli(), mx+"$m"); err != nil {
							t.Fatal(err)
						}
						for k := range len(first) + 1 {
							heard := resumeBase.Add(time.Duration(k)*gap - time.Millisecond) // just before step k+1
							if k == len(first) {
								heard = resumeBase.Add(time.Duration(k-1) * gap)
							} else if gap == 0 && k > 0 {
								continue // every step at once: heard before all or after all
							}
							client := held[i][k]
							_, after, ok, err := b.ChangeSince(ctx, heard.Add(-grace))
							if err != nil {
								t.Fatal(err)
							}
							if !ok {
								t.Fatalf("[%s / %s] resumed from %v before the oldest change", stepNames(first), stepNames(second), heard)
							}
							_, changes, err := b.ChangesAfter(ctx, after, 10)
							if err != nil {
								t.Fatal(err)
							}
							skipped++
							for _, c := range changes {
								if c.Message.ID == mx+"$m" {
									client = settled
									replayed, skipped = replayed+1, skipped-1
								}
							}
							if !sameRows(client, held[i][len(first)]) && !sameRows(client, settled) {
								t.Errorf("[first %s, heard after %d; second %s, its last change at %v, resumed from %v] the client holds %s,\n"+
									"the first bridge %s, the second %s", stepNames(first), k, stepNames(second),
									stamp.Sub(resumeBase), heard.Add(-grace).Sub(resumeBase),
									rowString(client), rowString(held[i][len(first)]), rowString(settled))
							}
						}
					}
				}
				// Steps all at once are all within the grace: every resume replays.
				if replayed == 0 || (skipped == 0 && gap > 0) {
					t.Errorf("replayed %d resumes and skipped %d: the generator misses a side", replayed, skipped)
				}
			})
		}
	}
}

// resumeBase is when the first step reaches the first bridge: far below a real
// clock's milliseconds, so a commit's own stamp stands out from the test's.
var resumeBase = time.UnixMilli(100_000_000)

// served is order as the server sends it: an original after its redaction is stripped.
func served(order []historyStep) []historyStep {
	out := make([]historyStep, len(order))
	redacted := false
	for i := range order {
		s := order[i]
		if redacted && !s.redact && s.redactRev == "" && s.msg.RevisionID == "" {
			s.msg = domain.Message{ID: s.msg.ID, Sender: s.msg.Sender, Timestamp: s.msg.Timestamp,
				Redacted: true, RedactedBy: "matrix:@mod:x"}
		}
		redacted = redacted || s.redact
		out[i] = s
	}
	return out
}

// historyHeld is the row a bridge taking order holds after each of its steps, the
// first entry before any.
func historyHeld(t *testing.T, order []historyStep) [][]domain.Message {
	t.Helper()
	ctx, cache := context.Background(), openTemp(t)
	out := [][]domain.Message{nil}
	steps := served(order)
	for i := range steps {
		if err := replay(ctx, cache, steps[i:i+1], false); err != nil {
			t.Fatal(err)
		}
		row, err := overTheWire(ctx, cache)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
	return out
}

// secondBridge is a bridge that took order, after a message of another room an hour
// before: last is the step (from 1) whose change to the message was its last, which
// the test stamps with that step's time, and settled its row.
func secondBridge(t *testing.T, order []historyStep) (cache *Cache, last int, settled []domain.Message) {
	t.Helper()
	ctx := context.Background()
	cache = openTemp(t)
	mustSave(t, cache, mx+"!f:x", domain.Message{ID: mx + "$f", Sender: "matrix:@a:x", Body: "before", Timestamp: time.UnixMilli(1)})
	stamp := func(at int64) {
		// A commit stamps with the machine's clock, far above the test's times.
		if _, err := cache.db.ExecContext(ctx, "UPDATE message_change_times SET at_ms = ? WHERE at_ms > 1e9", at); err != nil {
			t.Fatal(err)
		}
	}
	stamp(resumeBase.Add(-time.Hour).UnixMilli())
	steps := served(order)
	for j := range steps {
		if err := replay(ctx, cache, steps[j:j+1], false); err != nil {
			t.Fatal(err)
		}
		stamp(int64(j + 1))
	}
	if err := cache.db.QueryRowContext(ctx, "SELECT at_ms FROM message_change_times WHERE event_id = ?", mx+"$m").Scan(&last); err != nil {
		t.Fatalf("[%s] the message has no change time: %v", stepNames(order), err)
	}
	settled, err := overTheWire(ctx, cache)
	if err != nil {
		t.Fatal(err)
	}
	return cache, last, settled
}

// sameRows compares rows as a client shows them.
func sameRows(a, b []domain.Message) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if rowString(a[i:i+1]) != rowString(b[i:i+1]) {
			return false
		}
	}
	return true
}

func rowString(rows []domain.Message) string {
	if len(rows) == 0 {
		return "no row"
	}
	m := rows[0]
	return fmt.Sprintf("body=%q format=%s redacted=%v edited=%v at %v rev %q",
		m.Body, drawn(m.Format), m.Redacted, m.Edited, m.EditedAt.UnixMilli(), m.RevisionID)
}
