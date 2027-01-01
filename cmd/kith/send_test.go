package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// sendFake is a daemon with invented rooms, some lookups of which fail.
type sendFake struct {
	profile string
	hidden  map[domain.RoomID]string // rooms only the named profile holds
	fails   string                   // the lookup that fails
	sendErr error

	sent []domain.RoomID
	txns []string
}

var errSendLookup = errors.New("daemon restarting")

func (f *sendFake) failing(what string) error {
	if f.fails == what {
		return errSendLookup
	}
	return nil
}

func (f *sendFake) UseProfile(name string) { f.profile = name }

const (
	sendWork   domain.RoomID = "matrix:4f1c9e2a7b3d5c60/!work:x"
	sendBridge domain.RoomID = "matrix:4f1c9e2a7b3d5c60/!wa:x"
	sendDM     domain.RoomID = "whatsapp:44000000001/1500000002@s.whatsapp.net"
	sendGroup  domain.RoomID = "whatsapp:44000000001/120363000000000001@g.us"
	sendTwin   domain.RoomID = "telegram:42/7"
	sendOther  domain.RoomID = "telegram:42/8"
)

func (f *sendFake) Rooms(context.Context) ([]domain.Room, error) {
	rooms := []domain.Room{
		{ID: sendWork, Name: "Standup"},
		{ID: sendBridge, Name: "Family"},
		{ID: sendDM, Name: "Dana", IsDirect: true},
		{ID: sendGroup, Name: "Choir"},
		{ID: sendTwin, Name: "choir"},
		{ID: sendOther, Name: "Choir practice"},
	}
	return slices.DeleteFunc(rooms, func(r domain.Room) bool {
		only, ok := f.hidden[r.ID]
		return ok && only != f.profile
	}), f.failing("rooms")
}

func (f *sendFake) Spaces(context.Context) ([]domain.Space, error) {
	if err := f.failing("spaces"); err != nil {
		return nil, err
	}
	return []domain.Space{
		{ID: "matrix:4f1c9e2a7b3d5c60/!s1:x", Name: "Work", Children: []domain.RoomID{sendWork}},
		{ID: "matrix:4f1c9e2a7b3d5c60/!s2:x", Name: "Chats", Bridge: domain.ProtocolWhatsApp, Children: []domain.RoomID{sendBridge}},
	}, nil
}

func (f *sendFake) TagVerdicts(context.Context) ([]domain.TagVerdict, error) {
	if err := f.failing("verdicts"); err != nil {
		return nil, err
	}
	return []domain.TagVerdict{
		{Room: sendGroup, Tag: "Spam", Rule: domain.MoveAlways},
		{Room: sendDM, Tag: "Spam", Rule: domain.MoveDirect, Released: true},
	}, nil
}

func (f *sendFake) Send(_ context.Context, room domain.RoomID, draft domain.Draft) (domain.EventID, error) {
	f.sent, f.txns = append(f.sent, room), append(f.txns, draft.TxnID)
	return "", f.sendErr
}

// sendConfig lists entries in [send] rooms; an assistant may write everywhere, which must
// not let a script.
func sendConfig(entries ...string) config.Config {
	return config.Config{
		Profiles: []config.Profile{{Name: "Home", Include: []string{"*"}}, {Name: "Office", Include: []string{"*"}}},
		Tags:     []config.Tag{{Name: "Spam"}, {Name: "Picked", Picked: []string{string(sendTwin)}}},
		Display:  config.Display{Names: []config.DisplayName{{Target: string(sendDM), Name: "Cleaner"}}},
		Agent:    config.Agent{Write: config.AgentWrite{Send: []string{"dm", "group"}}},
		Send:     config.Send{Rooms: entries},
	}
}

func scriptSend(t *testing.T, f *sendFake, cfg config.Config, want, id string) error {
	t.Helper()
	return sendFromScript(context.Background(), f, cfg, sendIDs{filepath.Join(t.TempDir(), "ids.json")}, want, id, "hello", io.Discard)
}

// Every entry kind admits exactly the rooms it names, an empty list none; a refusal is
// "not authorized". With any lookup failing, nothing is sent whatever is listed.
func TestAScriptSendsOnlyWhereListed(t *testing.T) {
	t.Parallel()
	all := []domain.RoomID{sendWork, sendBridge, sendDM, sendGroup, sendTwin, sendOther}
	for _, tc := range []struct {
		entries []string
		rooms   []domain.RoomID
	}{
		{nil, nil},
		{[]string{"", "  "}, nil},
		{[]string{string(sendDM)}, []domain.RoomID{sendDM}},
		{[]string{"room:cleaner"}, []domain.RoomID{sendDM}},
		{[]string{"room:Dana"}, nil}, // shown as Cleaner
		{[]string{"space:Work"}, []domain.RoomID{sendWork}},
		{[]string{"place:Chats"}, []domain.RoomID{sendBridge}},
		{[]string{"tag:Spam"}, []domain.RoomID{sendGroup}},
		{[]string{"tag:Picked"}, []domain.RoomID{sendTwin}},
		{[]string{"tag:Gone"}, nil},
		{[]string{"protocol:matrix"}, []domain.RoomID{sendWork}},
		{[]string{"protocol:whatsapp"}, []domain.RoomID{sendBridge, sendDM, sendGroup}},
		{[]string{"dm"}, []domain.RoomID{sendDM}},
		{[]string{"group", "dm"}, all},
	} {
		for _, room := range all {
			for _, fails := range []string{"", "rooms", "spaces", "verdicts"} {
				f := &sendFake{fails: fails}
				err := scriptSend(t, f, sendConfig(tc.entries...), string(room), "")
				allowed := slices.Contains(tc.rooms, room)
				switch {
				case fails != "":
					if !errors.Is(err, errSendLookup) || len(f.sent) != 0 {
						t.Errorf("%q, %s failing: %s: err %v, sent %v", tc.entries, fails, room, err, f.sent)
					}
				case allowed:
					if err != nil || !slices.Equal(f.sent, []domain.RoomID{room}) {
						t.Errorf("%q: %s: err %v, sent %v; want it sent", tc.entries, room, err, f.sent)
					}
				default:
					want := "not authorized: " + string(room) + " is not in [send] rooms"
					if err == nil || err.Error() != want || exitCode(err) != exitNotAuthorized || len(f.sent) != 0 {
						t.Errorf("%q: %s: err %v, sent %v; want %q", tc.entries, room, err, f.sent, want)
					}
				}
			}
		}
	}
}

// A room is named by its ID or its whole shown name, in any profile; a name two rooms
// share is refused with both, though only one is listed, and part of a name is no name.
func TestTheRoomIsNeverGuessed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		want   string
		hidden map[domain.RoomID]string
		sent   domain.RoomID
		says   []string
	}{
		{want: "STANDUP", sent: sendWork},
		{want: " Cleaner ", sent: sendDM},
		{want: "Dana", says: []string{"no room"}},
		{want: "Choir pract", says: []string{"no room"}},
		{want: "Standup", hidden: map[domain.RoomID]string{sendWork: "Office"}, sent: sendWork},
		{want: "Choir", says: []string{string(sendGroup), string(sendTwin)}},
		{want: "Choir", hidden: map[domain.RoomID]string{sendTwin: "Office"}, says: []string{string(sendGroup), string(sendTwin)}},
	} {
		f := &sendFake{hidden: tc.hidden}
		err := scriptSend(t, f, sendConfig(string(sendWork), string(sendDM), string(sendGroup)), tc.want, "")
		if tc.sent != "" {
			if err != nil || !slices.Equal(f.sent, []domain.RoomID{tc.sent}) {
				t.Errorf("%q: err %v, sent %v", tc.want, err, f.sent)
			}
			continue
		}
		if err == nil || len(f.sent) != 0 || exitCode(err) != 1 {
			t.Errorf("%q: err %v, sent %v; want it refused", tc.want, err, f.sent)
			continue
		}
		for _, part := range tc.says {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("%q: %q does not say %q", tc.want, err, part)
			}
		}
	}
}

// Over every sequence of four tries, each failing or going out: tries go with one TxnID
// until one goes out, and none after it reaches the network.
func TestAnIDGoesOutOnce(t *testing.T) {
	t.Parallel()
	for outcomes := range 1 << 4 {
		f, cfg := &sendFake{}, sendConfig("dm", "group")
		ids := sendIDs{filepath.Join(t.TempDir(), "ids.json")}
		tries, out := 0, false
		for try := range 4 {
			f.sendErr = nil
			if outcomes>>try&1 == 0 {
				f.sendErr = errSendLookup
			}
			if !out {
				tries++
			}
			err := sendFromScript(context.Background(), f, cfg, ids, "Cleaner", "monday", "hello", io.Discard)
			if wantErr := !out && f.sendErr != nil; (err != nil) != wantErr {
				t.Errorf("outcomes %04b, try %d: err %v", outcomes, try, err)
			}
			out = out || f.sendErr == nil
		}
		if len(f.txns) != tries || f.txns[0] == "" || len(slices.Compact(slices.Clone(f.txns))) != 1 {
			t.Errorf("outcomes %04b: sent with %q, want %d tries of one TxnID", outcomes, f.txns, tries)
		}
	}
}

// Another id, or another room, is another message.
func TestAnIDIsPerRoom(t *testing.T) {
	t.Parallel()
	f, ids := &sendFake{}, sendIDs{filepath.Join(t.TempDir(), "ids.json")}
	for _, to := range []struct{ room, id string }{{"Cleaner", "a"}, {"Cleaner", "b"}, {"Standup", "a"}, {"Cleaner", "a"}} {
		if err := sendFromScript(context.Background(), f, sendConfig("dm", "group"), ids, to.room, to.id, "hello", io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	if want := []domain.RoomID{sendDM, sendDM, sendWork}; !slices.Equal(f.sent, want) {
		t.Errorf("sent %v, want %v", f.sent, want)
	}
}

// Runs at the same moment with one id send once between them, and with different ids
// lose none of each other's records.
func TestIDsHoldAcrossConcurrentRuns(t *testing.T) {
	t.Parallel()
	ids := sendIDs{filepath.Join(t.TempDir(), "state", "ids.json")}
	var mu sync.Mutex
	sent := map[string]int{}
	round := func() {
		var wg sync.WaitGroup
		for i := range 16 {
			id := string(rune('a' + i%4))
			wg.Go(func() {
				_, err := ids.once(context.Background(), sendDM, id, func(string) error {
					mu.Lock()
					defer mu.Unlock()
					sent[id]++
					return nil
				})
				if err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
	}
	round()
	round()
	for _, id := range []string{"a", "b", "c", "d"} {
		if sent[id] != 1 {
			t.Errorf("id %s went out %d times", id, sent[id])
		}
	}
}

// A record that cannot be read, written or waited for sends nothing; one that cannot be
// written after the send is reported as a message that went out.
func TestAnIDThatCannotBeRecordedIsNotSent(t *testing.T) {
	t.Parallel()
	never := func(string) error { t.Error("sent"); return nil }
	dir := t.TempDir()

	corrupt := sendIDs{filepath.Join(dir, "corrupt.json")}
	if err := os.WriteFile(corrupt.path, []byte(`[{"room":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := corrupt.once(context.Background(), sendDM, "a", never); err == nil {
		t.Error("a corrupt record was read as empty")
	}
	if _, err := (sendIDs{filepath.Join(corrupt.path, "ids.json")}).once(context.Background(), sendDM, "a", never); err == nil {
		t.Error("a record with no directory was accepted")
	}

	held := sendIDs{filepath.Join(dir, "held.json")}
	_, err := held.once(context.Background(), sendDM, "a", func(string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 3*sendIDRetry)
		defer cancel()
		if _, err := held.once(ctx, sendDM, "a", never); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("a second run while the first sends: %v", err)
		}
		// A directory in the record's place: the rename over it fails.
		return errors.Join(os.Remove(held.path), os.MkdirAll(filepath.Join(held.path, "x"), 0o700))
	})
	if !errors.Is(err, errNotRecorded) {
		t.Errorf("an unrecorded send: %v, want errNotRecorded", err)
	}
}

// An id is forgotten once unused for sendIDSpan, and not before.
func TestAnIDIsForgottenInTime(t *testing.T) {
	t.Parallel()
	for age, want := range map[time.Duration]bool{sendIDSpan - time.Hour: true, sendIDSpan + time.Hour: false} {
		ids := sendIDs{filepath.Join(t.TempDir(), "ids.json")}
		if err := ids.write([]sendID{{Room: sendDM, ID: "a", Txn: "t", At: time.Now().Add(-age), Sent: true}}); err != nil {
			t.Fatal(err)
		}
		if again, err := ids.once(context.Background(), sendDM, "a", func(string) error { return nil }); err != nil || again != want {
			t.Errorf("used %s ago: again %v, err %v; want %v", age, again, err, want)
		}
	}
}

func TestTextToSend(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args        []string
		stdin, want string
	}{
		{[]string{"hi"}, "ignored", "hi"},
		{nil, "  two\nlines\r\n\n", "  two\nlines"},
		{nil, "\n", ""},
		{[]string{" "}, "ignored", ""},
	} {
		got, err := textToSend(tc.args, strings.NewReader(tc.stdin))
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%q, stdin %q: %q, %v; want %q", tc.args, tc.stdin, got, err, tc.want)
		}
	}
}

// Bad arguments are refused before the daemon is reached.
func TestSendArguments(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"hi"}, {"--room", " ", "hi"}, {"--room", "Cleaner", "two", "words"}, {"--room", "Cleaner", "--id", "", "hi"}} {
		if err := runSend(args); err == nil || exitCode(err) != 1 {
			t.Errorf("%q: %v, want it refused", args, err)
		}
	}
}
