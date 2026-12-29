package tui

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/EugeneShtoka/kith/internal/apitest"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// mark is the default thread-row marker.
var mark = config.Threads{}.RowMark()

// withThreadRows opens a room list where Alpha has two unread threads.
func withThreadRows(t *testing.T, display config.DeviceDisplay) Model {
	t.Helper()
	m := sized(t, withRooms(t, starterNew(apitest.Nop{}, config.Display{}, display)))
	return update(t, m, unreadUpdateMsg{u: domain.Unread{
		RoomID: mx + "!a:x", Counted: true, Messages: 3,
		Threads: []domain.ThreadUnread{
			{Root: mx + "$one", Unread: 2, Latest: mx + "$l1", Title: "ship the release notes"},
			{Root: mx + "$two", Unread: 1, Latest: mx + "$l2", Title: "Q3 planning"},
		},
	}})
}

// An unread thread appears beneath its room with its own count.
func TestUnreadThreadsAreListedUnderTheirRoom(t *testing.T) {
	t.Parallel()

	m := withThreadRows(t, config.DeviceDisplay{})
	m.focus = paneRooms
	frame := stripStyles(m.View().Content)
	for _, want := range []string{"Alpha", mark + " ship the release", mark + " Q3 planning"} {
		if !strings.Contains(frame, want) {
			t.Errorf("%q is not in the room list:\n%s", want, frame)
		}
	}
	for _, n := range []int{2, 1} {
		if !strings.Contains(m.View().Content, pill(m, n, false)) {
			t.Errorf("the count %d is not in the room list:\n%s", n, frame)
		}
	}
}

// The thread cap names what it left out.
func TestTheThreadCapSaysWhatItLeftOut(t *testing.T) {
	t.Parallel()

	m := withThreadRows(t, config.DeviceDisplay{Threads: config.Threads{MaxInRoomList: 1}})
	m.focus = paneRooms
	frame := stripStyles(m.View().Content)
	if !strings.Contains(frame, mark+" ship the release") {
		t.Errorf("the first thread should still be listed:\n%s", frame)
	}
	if strings.Contains(frame, "Q3 planning") {
		t.Errorf("the cap did not apply:\n%s", frame)
	}
	if !strings.Contains(frame, "+1 more thread") {
		t.Errorf("the overflow was not said:\n%s", frame)
	}
}

func TestThreadsCanBeKeptOutOfTheRoomList(t *testing.T) {
	t.Parallel()

	m := withThreadRows(t, config.DeviceDisplay{Threads: config.Threads{InRoomList: "never"}})
	m.focus = paneRooms
	if frame := stripStyles(m.View().Content); strings.Contains(frame, mark) {
		t.Errorf("threads are listed under never:\n%s", frame)
	}
}

// The cursor walks rooms, threads and the overflow line as one list.
func TestTheCursorWalksRoomsAndThreadsAsOneList(t *testing.T) {
	t.Parallel()

	m := withThreadRows(t, config.DeviceDisplay{Threads: config.Threads{MaxInRoomList: 1}})
	m.focus = paneRooms
	m, _ = m.selectRoom(m.filteredRooms()[0])
	if got := m.roomCursor(); got != 0 {
		t.Fatalf("cursor = %d, want the room's own row", got)
	}

	m, _ = m.stepRow(1)
	if m.rows.cursor != mx+"$one" {
		t.Fatalf("threadCursor = %q, want the first thread row", m.rows.cursor)
	}
	m, _ = m.stepRow(1)
	if row, _ := m.selectedRow(); m.openRoom != mx+"!a:x" || row.more != 1 {
		t.Fatalf("stepped to open=%q row=%+v, want Alpha's overflow row", m.openRoom, row)
	}
	m, _ = m.stepRow(1)
	if m.openRoom != mx+"!b:x" || m.rows.cursor != "" {
		t.Errorf("stepped to open=%q thread=%q, want Bravo's own row", m.openRoom, m.rows.cursor)
	}
}

// Marking a thread read from its row sends only that thread's receipt.
func TestMarkingAThreadReadFromItsRow(t *testing.T) {
	t.Parallel()

	b := &readBackend{}
	m := sized(t, withRooms(t, starterNew(b, config.Display{})))
	m = update(t, m, unreadUpdateMsg{u: domain.Unread{
		RoomID: mx + "!a:x", Counted: true, Messages: 2,
		Threads: []domain.ThreadUnread{{Root: mx + "$one", Unread: 2, Latest: mx + "$l1", Title: "ship it"}},
	}})
	m.focus = paneRooms
	m, _ = m.selectRoom(m.filteredRooms()[0])
	m, _ = m.stepRow(1)

	row, ok := m.selectedRow()
	if !ok || !row.isThread() {
		t.Fatalf("the cursor is not on a thread row: %+v", row)
	}
	m, cmd := m.markThreadRowRead(row)
	deliver(t, m, cmd)

	if len(b.threads) != 1 || b.threads[0] != [2]domain.EventID{mx + "$one", mx + "$l1"} {
		t.Errorf("thread receipts = %v, want $one read to its newest unread reply", b.threads)
	}
	if len(b.main) != 0 {
		t.Errorf("marking a thread read sent the room's receipt too: %v", b.main)
	}
}

// A thread row under the cursor survives going read.
func TestTheSelectedThreadRowSurvivesBeingRead(t *testing.T) {
	t.Parallel()

	m := sized(t, withRooms(t, newModel()))
	m = update(t, m, unreadUpdateMsg{u: domain.Unread{
		RoomID: mx + "!a:x", Counted: true, Messages: 2,
		Threads: []domain.ThreadUnread{{Root: mx + "$root", Unread: 2, Latest: mx + "$r2", Title: "ship it"}},
	}})
	m, _ = m.selectRoom(m.filteredRooms()[0])
	m = update(t, m, timelineMsg{roomID: mx + "!a:x", page: threaded()})
	m, _ = m.stepRow(1)
	if m.rows.cursor != mx+"$root" {
		t.Fatalf("threadCursor = %q, want the thread row", m.rows.cursor)
	}

	m = update(t, m, unreadUpdateMsg{u: domain.Unread{RoomID: mx + "!a:x", Counted: true}})
	row, ok := m.selectedRow()
	if !ok || !row.isThread() || row.thread.Root != mx+"$root" {
		t.Fatalf("the row under the cursor went away: %+v", row)
	}
	if row.thread.Unread != 0 {
		t.Errorf("a read thread's row still carries a badge: %+v", row.thread)
	}
}

// Opening a thread row opens the thread once the room's history lands.
func TestOpeningAThreadRowOpensTheThread(t *testing.T) {
	t.Parallel()

	m := sized(t, withRooms(t, newModel()))
	m = update(t, m, unreadUpdateMsg{u: domain.Unread{
		RoomID: mx + "!a:x", Counted: true, Messages: 2,
		Threads: []domain.ThreadUnread{{Root: mx + "$root", Unread: 2, Latest: mx + "$r2", Title: "ship it"}},
	}})
	m.focus = paneRooms
	m, _ = m.selectRoom(m.filteredRooms()[0])
	m, _ = m.stepRow(1)
	m, _ = m.openSelectedRoom()

	if m.thread.open() {
		t.Fatal("the thread opened before its room's history arrived")
	}
	if m.rows.opening != mx+"$root" {
		t.Fatalf("openingThread = %q, want the row's thread held until the history lands", m.rows.opening)
	}
	// The backfill reads the cache past the network's last page before it settles.
	m, cmd := asModel(m.Update(timelineMsg{roomID: mx + "!a:x", page: threaded()}))
	m = deliver(t, m, cmd)
	if m.thread.root != mx+"$root" {
		t.Errorf("thread root = %q, want the row's thread once the history landed", m.thread.root)
	}
	if m.rows.opening != "" {
		t.Error("the held request was not cleared")
	}
}

// Sending marks the conversation read (focus is on the editor, so the incoming-message mark
// does not fire).
func TestSendingMarksTheConversationRead(t *testing.T) {
	t.Parallel()

	m, _ := attaching(t)
	m = m.setMessages([]domain.Message{
		{ID: mx + "$1", RoomID: mx + "!a:x", Sender: "matrix:@them:x", Body: "one"},
		{ID: mx + "$2", RoomID: mx + "!a:x", Sender: "matrix:@them:x", Body: "two"},
	})
	if m.receipts.marked == mx+"$2" || m.receipts.sending == mx+"$2" {
		t.Fatal("already marked read before sending — the test proves nothing")
	}

	sent, cmd := asModel(m.Update(sentMsg{}))
	if sent.receipts.sending != mx+"$2" {
		t.Errorf("receipt sent for %q after sending, want the newest message %q", sent.receipts.sending, mx+"$2")
	}
	if cmd == nil {
		t.Error("sending issued no read receipt")
	}
}

// Sending in a thread marks only that thread read.
func TestSendingInAThreadMarksOnlyThatThread(t *testing.T) {
	t.Parallel()

	m, _ := attaching(t)
	m = m.setMessages([]domain.Message{
		{ID: mx + "$main", RoomID: mx + "!a:x", Sender: "matrix:@them:x", Body: "on the main timeline"},
		{ID: mx + "$root", RoomID: mx + "!a:x", Sender: "matrix:@them:x", Body: "thread root"},
		{ID: mx + "$reply", RoomID: mx + "!a:x", Sender: "matrix:@them:x", ThreadRoot: mx + "$root", Body: "in the thread"},
	})
	m.thread = threadState{root: mx + "$root"}

	sent, _ := asModel(m.Update(sentMsg{}))
	if sent.receipts.sending != mx+"$reply" {
		t.Errorf("receipt sent for %q, want the thread's newest %q", sent.receipts.sending, mx+"$reply")
	}
}

// A failed send marks nothing.
func TestAFailedSendMarksNothing(t *testing.T) {
	t.Parallel()

	m, _ := attaching(t)
	m = m.setMessages([]domain.Message{{ID: mx + "$1", RoomID: mx + "!a:x", Sender: "matrix:@them:x", Body: "one"}})

	failed, _ := asModel(m.Update(sentMsg{err: context.Canceled}))
	if failed.receipts.marked == mx+"$1" || failed.receipts.sending == mx+"$1" {
		t.Error("a failed send marked the conversation read")
	}
}

// markRecorder records the read gestures the room list sends: rooms read, thread receipts
// (root, event), unread marks, and whether each receipt was private.
type markRecorder struct {
	apitest.Nop
	rooms   []domain.RoomID
	threads [][2]domain.EventID
	marks   []domain.RoomID
	private []bool
}

func (b *markRecorder) MarkRoomsRead(_ context.Context, ids []domain.RoomID, private bool) (domain.ReadResult, error) {
	b.rooms = append(b.rooms, ids...)
	b.private = append(b.private, private)
	return domain.ReadResult{Marked: len(ids)}, nil
}

func (b *markRecorder) MarkThreadRead(_ context.Context, _ domain.RoomID, root, eventID domain.EventID, private bool) error {
	b.threads = append(b.threads, [2]domain.EventID{root, eventID})
	b.private = append(b.private, private)
	return nil
}

func (b *markRecorder) MarkRoomUnread(_ context.Context, room domain.RoomID, _ bool) error {
	b.marks = append(b.marks, room)
	return nil
}

// m, M and ctrl+m on the room list's rows: a room's row and a thread's, a room unread in
// its threads only, a thread whose newest reply is not known, receipts announced or not, a
// thread the cap leaves unlisted.
func TestTheMarkKeysOnRoomAndThreadRows(t *testing.T) {
	t.Parallel()

	alpha := domain.RoomID(mx + "!a:x")
	one := domain.ThreadUnread{Root: mx + "$one", Unread: 2, Latest: mx + "$l1", Title: "ship it"}
	two := domain.ThreadUnread{Root: mx + "$two", Unread: 1, Latest: mx + "$l2", Title: "Q3 planning"}
	unknown := domain.ThreadUnread{Root: mx + "$old", Unread: 1, Title: "an old one"}
	both := [][2]domain.EventID{{one.Root, one.Latest}, {two.Root, two.Latest}}
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	cases := []struct {
		name     string
		messages int
		threads  []domain.ThreadUnread
		onThread bool
		key      tea.KeyPressMsg
		rooms    []domain.RoomID
		receipts [][2]domain.EventID
		marks    []domain.RoomID
		status   string
	}{
		{name: "M on a room's row", messages: 3, threads: []domain.ThreadUnread{one, two}, key: keyText("M"),
			rooms: []domain.RoomID{alpha}, receipts: both, status: "marked Alpha read"},
		{name: "M on a thread's row", messages: 3, threads: []domain.ThreadUnread{one, two}, onThread: true, key: keyText("M"),
			rooms: []domain.RoomID{alpha}, receipts: both},
		{name: "M on a room unread only in its threads", threads: []domain.ThreadUnread{one}, key: keyText("M"),
			rooms: []domain.RoomID{alpha}, receipts: [][2]domain.EventID{{one.Root, one.Latest}}},
		{name: "M past a thread whose newest reply is unknown", threads: []domain.ThreadUnread{unknown, two}, key: keyText("M"),
			rooms: []domain.RoomID{alpha}, receipts: [][2]domain.EventID{{two.Root, two.Latest}}},
		{name: "M on a room with no unread thread", messages: 3, key: keyText("M"), rooms: []domain.RoomID{alpha}},
		{name: "m on a room's row", messages: 3, threads: []domain.ThreadUnread{one, two}, key: keyText("m"),
			rooms: []domain.RoomID{alpha}},
		{name: "m on a thread's row", messages: 3, threads: []domain.ThreadUnread{one, two}, onThread: true, key: keyText("m"),
			receipts: [][2]domain.EventID{{one.Root, one.Latest}}},
		{name: "ctrl+m on a room's row", messages: 3, threads: []domain.ThreadUnread{one}, key: ctrl('m'),
			marks: []domain.RoomID{alpha}},
		{name: "ctrl+m on a thread's row", messages: 3, threads: []domain.ThreadUnread{one}, onThread: true, key: ctrl('m'),
			status: "cannot be marked unread"},
		{name: "enter on a room's row", messages: 3, threads: []domain.ThreadUnread{one}, key: enter},
	}
	for _, tc := range cases {
		for _, dim := range []struct {
			announce bool
			listed   int
		}{{false, 0}, {true, 0}, {false, 1}} {
			announce := dim.announce
			b := &markRecorder{}
			m := sized(t, withRooms(t, starterNew(b, config.Display{}, config.DeviceDisplay{Threads: config.Threads{MaxInRoomList: dim.listed}})))
			m.receipts.policy.send = announce
			m = update(t, m, unreadUpdateMsg{u: domain.Unread{RoomID: alpha, Counted: true, Messages: tc.messages, Threads: tc.threads}})
			m.focus = paneRooms
			m, _ = m.selectRoom(m.filteredRooms()[0])
			if tc.onThread {
				m, _ = m.stepRow(1)
				if row, ok := m.selectedRow(); !ok || !row.isThread() {
					t.Fatalf("%s: the cursor is not on a thread's row: %+v", tc.name, row)
				}
			}
			m, cmd := press(t, m, tc.key)
			m = deliver(t, m, cmd)
			if !slices.Equal(b.rooms, tc.rooms) || !slices.Equal(b.threads, tc.receipts) || !slices.Equal(b.marks, tc.marks) {
				t.Errorf("%s: rooms read %v, thread receipts %v, marked unread %v; want %v, %v, %v",
					tc.name, b.rooms, b.threads, b.marks, tc.rooms, tc.receipts, tc.marks)
			}
			for _, private := range b.private {
				if private == announce {
					t.Errorf("%s: a receipt private=%v where receipts are announced=%v", tc.name, private, announce)
				}
			}
			if !strings.Contains(m.status(), tc.status) {
				t.Errorf("%s: status %q, want it to say %q", tc.name, m.status(), tc.status)
			}
		}
	}
}

// A thread holding a draft is listed beneath its room, marked, and opens from its row: the
// room's ✎ alone does not say where the draft is.
func TestADraftedThreadIsListedUnderItsRoom(t *testing.T) {
	t.Parallel()

	m, b := drafting(t)
	b.load = []domain.StoredDraft{{
		RoomID: mx + "!b:x", ThreadRoot: mx + "$root", Body: "in the thread", Author: "claude-code", Updated: time.Now(),
	}}
	next, cmd := asModel(m.Update(changedMsg{change: domain.ChangeDrafts}))
	m = deliver(t, next, cmd)
	m.focus = paneRooms

	frame := stripStyles(m.View().Content)
	if !strings.Contains(frame, mark+" an older thread "+draftMark) {
		t.Fatalf("the drafted thread is not listed, marked, under its room:\n%s", frame)
	}

	m, _ = m.selectRoom(m.filteredRooms()[1])
	m, _ = m.stepRow(1)
	if m.rows.cursor != mx+"$root" {
		t.Fatalf("cursor thread = %q, want the drafted thread's row", m.rows.cursor)
	}
	m, _ = m.openSelectedRoom()
	if m.rows.opening != mx+"$root" {
		t.Errorf("opening = %q, want the drafted thread", m.rows.opening)
	}
}

// Under never, a drafted thread gets no row either: the room's ✎ still marks it.
func TestADraftedThreadIsNotListedUnderNever(t *testing.T) {
	t.Parallel()

	m, b := drafting(t)
	m.prefs.device.Threads.InRoomList = config.ThreadsNever
	b.load = []domain.StoredDraft{{RoomID: mx + "!b:x", ThreadRoot: mx + "$root", Body: "in the thread", Updated: time.Now()}}
	next, cmd := asModel(m.Update(changedMsg{change: domain.ChangeDrafts}))
	m = deliver(t, next, cmd)
	m.focus = paneRooms

	if frame := stripStyles(m.View().Content); strings.Contains(frame, mark) {
		t.Errorf("a thread row is listed under never:\n%s", frame)
	}
}

// The Drafts group lists the places drafted in, whatever in_room_list says: a thread, named
// with its room, and the room itself only for a draft of its own; enter opens the thread.
func TestTheDraftsGroupListsThreadsRatherThanTheirRoom(t *testing.T) {
	t.Parallel()

	m, b := drafting(t)
	m.prefs.device.Threads.InRoomList = config.ThreadsNever
	b.load = []domain.StoredDraft{
		{RoomID: mx + "!a:x", Body: "in the room", Updated: time.Now()},
		{RoomID: mx + "!a:x", ThreadRoot: mx + "$one", Body: "first words", Updated: time.Now()},
		{RoomID: mx + "!b:x", ThreadRoot: mx + "$two", Body: "second words", Updated: time.Now()},
		{RoomID: mx + "!b:x", ThreadRoot: mx + "$three", Body: "third words", Updated: time.Now()},
	}
	next, cmd := asModel(m.Update(changedMsg{change: domain.ChangeDrafts}))
	m = deliver(t, next, cmd)
	m.rail.cursor = indexOfGroup(m.rail.groups, draftsGroupKey)

	var got []string
	for _, r := range m.roomRows() {
		got = append(got, string(r.room.ID)+" "+string(r.thread.Root))
	}
	want := []string{mx + "!a:x ", mx + "!a:x " + mx + "$one", mx + "!b:x " + mx + "$three", mx + "!b:x " + mx + "$two"}
	if !slices.Equal(got, want) {
		t.Fatalf("rows %q, want %q", got, want)
	}
	m.focus = paneRooms
	if frame := stripStyles(m.View().Content); !strings.Contains(frame, "Bravo › third") {
		t.Errorf("the thread's row does not name its room and draft:\n%s", frame)
	}
	m, _ = m.selectRoom(m.filteredRooms()[1])
	if m, _ = m.openSelectedRoom(); m.rows.opening != mx+"$three" {
		t.Errorf("opening = %q, want Bravo's first drafted thread", m.rows.opening)
	}
}
