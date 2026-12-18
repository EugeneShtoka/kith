package matrix

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/id"

	"github.com/EugeneShtoka/kith/internal/domain"
)

const onceRoom = domain.RoomID(mx + "!once:x")

// timelineServer is one room's homeserver: it dedupes a send's txn per access token
// (per device, as Synapse does), serves the newest events on /messages, and can lose
// the answer to the next send after keeping its event.
type timelineServer struct {
	mu     sync.Mutex
	events []json.RawMessage // oldest first
	txns   map[string]string // token + txn → event ID
	lose   bool
}

func (s *timelineServer) add(t *testing.T, sender string, content map[string]any) string {
	evID := fmt.Sprintf("$%d:x", len(s.events))
	body, err := json.Marshal(map[string]any{
		"type": "m.room.message", "sender": sender, "event_id": evID, "origin_server_ts": len(s.events),
		"room_id": matrixString(testIDs.nativeRoom(onceRoom)), "content": content,
	})
	if err != nil {
		t.Error(err)
	}
	s.events = append(s.events, body)
	return evID
}

func (s *timelineServer) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		s.mu.Lock()
		defer s.mu.Unlock()
		switch path := r.URL.Path; {
		case strings.Contains(path, "/state/m.room.encryption"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errcode":"M_NOT_FOUND","error":"not encrypted"}`))
		case strings.HasSuffix(path, "/upload"):
			_, _ = w.Write([]byte(`{"content_uri":"mxc://x/plan"}`))
		case strings.HasSuffix(path, "/messages"):
			var chunk []json.RawMessage
			for i := len(s.events) - 1; i >= 0 && len(chunk) < 50; i-- {
				chunk = append(chunk, s.events[i])
			}
			out, _ := json.Marshal(map[string]any{"start": "s", "end": "e", "chunk": chunk})
			_, _ = w.Write(out)
		case strings.Contains(path, "/send/m.room.message/"):
			key := r.Header.Get("Authorization") + path[strings.LastIndex(path, "/"):]
			evID, seen := s.txns[key]
			if !seen {
				var content map[string]any
				body, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(body, &content)
				evID = s.add(t, "@me:x", content)
				s.txns[key] = evID
			}
			if s.lose {
				s.lose = false
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"errcode":"M_UNKNOWN","error":"the answer was lost"}`))
				return
			}
			_, _ = fmt.Fprintf(w, `{"event_id":%q}`, evID)
		default:
			http.Error(w, "unexpected path: "+path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// carrying counts the events holding txn in their content.
func (s *timelineServer) carrying(txn string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, raw := range s.events {
		var evt struct {
			Content map[string]any `json:"content"`
		}
		_ = json.Unmarshal(raw, &evt)
		if evt.Content[txnKey] == txn {
			n++
		}
	}
	return n
}

// bridgeOn is a bridge of @me:x on its own device (its own access token).
func bridgeOn(t *testing.T, srv *httptest.Server, token string) *InProc {
	t.Helper()
	client, err := mautrix.NewClient(srv.URL, id.UserID("@me:x"), token)
	if err != nil {
		t.Fatal(err)
	}
	b := newBackend(testCache(t))
	b.client = client
	return b
}

// attempt is one bridge trying the send; lost keeps the event but loses its answer.
type attempt struct {
	bridge int
	lost   bool
}

// One send, a message or a file, tried at either of two bridges of one account, in every
// order of up to three tries, each answer kept or lost, with other people's messages (one
// of them carrying the txn) and an own message of another send between the tries, lands
// once in the room, as long as the first try is still among the room's latest
// txnLookback events.
func TestASendLandsOnceWhicheverBridgeSendsIt(t *testing.T) {
	t.Parallel()
	var kinds []attempt
	for bridge := range 2 {
		kinds = append(kinds, attempt{bridge, false}, attempt{bridge, true})
	}
	var walks [][]attempt
	var walk func([]attempt)
	walk = func(sofar []attempt) {
		if len(sofar) > 0 {
			walks = append(walks, sofar)
		}
		if len(sofar) == 3 {
			return
		}
		for _, k := range kinds {
			walk(append(append([]attempt(nil), sofar...), k))
		}
	}
	walk(nil)
	file := filepath.Join(t.TempDir(), "plan.txt")
	if err := os.WriteFile(file, []byte("the plan"), 0o600); err != nil {
		t.Fatal(err)
	}
	send := map[string]func(*InProc, string) (domain.EventID, error){
		"message": func(b *InProc, txn string) (domain.EventID, error) {
			return b.Send(context.Background(), onceRoom, domain.Draft{Body: "the plan", TxnID: txn})
		},
		"file": func(b *InProc, txn string) (domain.EventID, error) {
			return b.SendFile(context.Background(), onceRoom, file, "plan.txt", "", txn)
		},
	}
	for kind, send := range send {
		for _, far := range []bool{false, true} {
			for _, steps := range walks {
				// far fills the gaps until the first try is the oldest of the latest events.
				between := 0
				if gaps := len(steps) - 1; far && gaps > 0 {
					between = (txnLookback-1)/gaps - 2
				}
				name := fmt.Sprintf("%s %v far %v", kind, steps, far)
				s := &timelineServer{txns: map[string]string{}}
				srv := s.serve(t)
				bridges := []*InProc{bridgeOn(t, srv, "device-a"), bridgeOn(t, srv, "device-b")}
				txn := domain.NewTxnID()
				var named []domain.EventID // what each answered try named
				for i, step := range steps {
					s.mu.Lock()
					if i > 0 {
						for range between {
							s.add(t, "@dana:x", map[string]any{"msgtype": "m.text", "body": "meanwhile"})
						}
						s.add(t, "@me:x", map[string]any{"msgtype": "m.text", "body": "another", txnKey: domain.NewTxnID()})
					}
					s.add(t, "@dana:x", map[string]any{"msgtype": "m.text", "body": "quoting", txnKey: txn})
					s.lose = step.lost
					s.mu.Unlock()
					sent, err := send(bridges[step.bridge], txn)
					if err == nil {
						named = append(named, sent)
					}
					s.mu.Lock()
					s.lose = false // a try that found the send already there asked nothing
					s.mu.Unlock()
					if !step.lost && err != nil {
						t.Errorf("%s: try %d = %v", name, i, err)
					}
				}
				// The stranger's quotes carry the txn too; ours is the one more.
				if got := s.carrying(txn) - len(steps); got != 1 {
					t.Errorf("%s: the send landed %d times", name, got)
				}
				// Every try answered, the one that found it there too, names the event that landed.
				var landed domain.EventID
				for _, ev := range s.txns {
					landed = testIDs.eventOf(ev)
				}
				for i, sent := range named {
					if sent != landed {
						t.Errorf("%s: answered try %d named %q, want %q", name, i, sent, landed)
					}
				}
			}
		}
	}
}
