package proxy

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
)

// deliver is m arriving in its room on the bridge, as a message of the stream.
func (f *fakeBridge) deliver(m *v1.Message) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids++
	m.Timestamp = timestamppb.New(time.UnixMilli(int64(1_700_000_000_000 + f.ids*1000)))
	f.msgs[m.GetRoomId()] = append(f.msgs[m.GetRoomId()], m)
	f.changes = append(f.changes, m)
	f.changedAt = append(f.changedAt, time.Now())
	f.ring()
}

// A held search answers as kithd's does where the store can: a hit carries its
// attachment's name, its mentions and its sender's names; a redacted message is not
// found; a tracked search keeps only what the word rule matches, naming the word; no
// terms and no filter is nothing. Starred messages, which the store does not know,
// are unavailable.
func TestAHeldSearchAnswersAsKithds(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	report := &v1.Message{
		Id: "$report", RoomId: "!a", Sender: "@carol:x", SenderName: "Carol", SenderKnownAs: "Carol K",
		SenderShownAs: "Carol", Body: "the quarterly report", Mentioned: true,
		Mentions: []*v1.Mention{{UserId: "@me:x", Name: "me"}}, Media: &v1.Media{Type: "file", Name: "report.pdf"},
	}
	w.f.deliver(proto.Clone(report).(*v1.Message))
	w.f.deliver(&v1.Message{Id: "$gone", RoomId: "!a", Sender: "@carol:x", Body: "secret plan", Redacted: true})
	w.f.deliver(&v1.Message{Id: "$deploying", RoomId: "!b", Sender: "@carol:x", Body: "deploying the fix"})
	eventually(t, settle, "the store settled", func() error { return heldSame(t.Context(), w) })
	search := func(q *v1.SearchMessagesRequest) ([]*v1.SearchHit, error) {
		q.AllRooms, q.Limit = true, searchLimit
		res, err := w.view.SearchMessages(t.Context(), inProfile(q, "Home"))
		if err != nil {
			return nil, err
		}
		return res.Msg.GetHits(), nil
	}

	hits, err := search(&v1.SearchMessagesRequest{Query: "quarterly"})
	want := &v1.SearchHit{
		RoomId: "!a", EventId: "$report", Sender: "@carol:x", SenderName: "Carol", SenderKnownAs: "Carol K",
		SenderShownAs: "Carol", Timestamp: hits0(hits).GetTimestamp(), Snippet: "the \x01quarterly\x02 report",
		FileName: "report.pdf", Mentions: report.GetMentions(),
	}
	if err != nil || len(hits) != 1 || !proto.Equal(hits[0], want) {
		t.Errorf("searching quarterly = %v, %v; want %v", hits, err, want)
	}
	if hits, err := search(&v1.SearchMessagesRequest{Query: "secret"}); err != nil || len(hits) != 0 {
		t.Errorf("searching a redacted message = %v, %v; want none", hits, err)
	}
	if hits, err := search(&v1.SearchMessagesRequest{HasFile: true}); err != nil || len(hits) != 1 || hits[0].GetEventId() != "$report" {
		t.Errorf("searching attachments = %v, %v; want the report", hits, err)
	}
	if hits, err := search(&v1.SearchMessagesRequest{Mentioned: true}); err != nil || len(hits) != 1 || hits[0].GetEventId() != "$report" {
		t.Errorf("searching mentions = %v, %v; want the report", hits, err)
	}
	if hits, err := search(&v1.SearchMessagesRequest{Tracked: true, Words: []string{"*deploy*"}}); err != nil ||
		len(hits) != 1 || hits[0].GetWord() != "*deploy*" {
		t.Errorf("tracking *deploy* = %v, %v; want the fix, naming the word", hits, err)
	}
	// "deploy" alone is the whole word: the store's LIKE finds "deploying", the word
	// rule drops it.
	if hits, err := search(&v1.SearchMessagesRequest{Tracked: true, Words: []string{"deploy"}}); err != nil || len(hits) != 0 {
		t.Errorf("tracking deploy = %v, %v; want none", hits, err)
	}
	if hits, err := search(&v1.SearchMessagesRequest{}); err != nil || len(hits) != 0 {
		t.Errorf("searching nothing = %v, %v; want none", hits, err)
	}
	if _, err := search(&v1.SearchMessagesRequest{Starred: true}); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Errorf("searching starred = %v, want unavailable", err)
	}
}

func hits0(hits []*v1.SearchHit) *v1.SearchHit {
	if len(hits) == 0 {
		return nil
	}
	return hits[0]
}
