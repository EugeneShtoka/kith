package daemon

import (
	"reflect"
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/notify"
)

// A notification crosses the wire whole: every field a listener shows it by, the rules
// it picks a sound by among them, in their order.
func TestANoticeCrossesTheWireWhole(t *testing.T) {
	t.Parallel()
	alert := notify.Notification{
		Sender: "Alice", SenderID: "matrix:@alice:x", Room: "Standup", Space: "Work", Body: "hi",
		Protocol: "Matrix", Sent: time.UnixMilli(1_700_000_000_123), Date: "2023-11-14", Time: "22:13",
		Rules: []string{"the boss", "work", "all rooms"}, Silent: true, Replaces: "room",
		Link: "kith:matrix:%21room:x?event=matrix%3A%24e",
	}
	got := protoToNotice(noticeToProto(notice{id: "n1", alert: alert, code: "1234"}))
	want := Notice{ID: "n1", Alert: alert, Code: "1234"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round trip = %+v\nwant %+v", got, want)
	}
}

// kithd keeps a day of notices, at most noticeMax of them, and a replay reaches back by
// noticeSlack for another bridge's clock.
func TestNoticesKeptAreADayAndAtMostTheCap(t *testing.T) {
	t.Parallel()
	n := &Notifications{notices: newHub[notice]()}
	now := time.Now()
	n.recent = []notice{{id: "25h", at: now.Add(-25 * time.Hour)}, {id: "23h", at: now.Add(-23 * time.Hour)}}
	n.notify("x", notify.Notification{}, "", []string{"p"})
	ids := func(vs []notice) []string {
		out := make([]string, 0, len(vs))
		for _, v := range vs {
			out = append(out, v.id)
		}
		return out
	}
	if got := ids(n.since(time.Time{})); !reflect.DeepEqual(got, []string{"23h", "x"}) {
		t.Errorf("kept %v, want the one under a day old and the new one", got)
	}
	x := n.recent[len(n.recent)-1].at
	if got := ids(n.since(x.Add(time.Minute))); !reflect.DeepEqual(got, []string{"x"}) {
		t.Errorf("a minute after it replays %v, want x (within the slack)", got)
	}
	if got := n.since(x.Add(noticeSlack + time.Millisecond)); len(got) != 0 {
		t.Errorf("past the slack replays %v, want none", ids(got))
	}
	for range noticeMax {
		n.notify("y", notify.Notification{}, "", []string{"p"})
	}
	if got := ids(n.since(time.Time{})); len(got) != noticeMax || got[0] != "y" {
		t.Errorf("after %d more, kept %d starting %v, want %d of them only", noticeMax, len(got), got[:1], noticeMax)
	}
}
