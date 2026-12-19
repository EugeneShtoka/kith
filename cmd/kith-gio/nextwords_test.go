//go:build gio

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	"gioui.org/app"
	"gioui.org/widget"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/protoconv"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// modelBackend is a stand-in kithd that answers ModelTask for the drafts in replies; any
// other ask waits for the test's end. Every ask is recorded.
type modelBackend struct {
	backendv1connect.UnimplementedBackendServiceHandler
	asked   chan domain.ModelRequest
	replies map[string]modelReply
}

type modelReply struct {
	res domain.ModelResult
	err error
}

func (b *modelBackend) ModelTask(ctx context.Context, r *connect.Request[v1.ModelTaskRequest]) (*connect.Response[v1.ModelTaskResponse], error) {
	req := protoconv.ProtoToModelRequest(r.Msg)
	b.asked <- req
	reply, ok := b.replies[req.Draft]
	if !ok {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if reply.err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, reply.err)
	}
	return connect.NewResponse(protoconv.ModelResultToProto(reply.res)), nil
}

// serve is b on a unix socket, as kithd.
func (b *modelBackend) serve(t *testing.T) *daemon.Remote {
	path := filepath.Join(t.TempDir(), "s")
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle(backendv1connect.NewBackendServiceHandler(b))
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: time.Minute}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return daemon.NewRemote(path)
}

// nextWordsUI is a window on room r whose messages say "see you soon" three times and
// "see you later" once.
func nextWordsUI(backend *daemon.Remote) *ui {
	msgs := []domain.Message{
		{ID: "$1", Sender: "a", Body: "see you soon"},
		{ID: "$2", Sender: "b", Body: "see you soon"},
		{ID: "$4", Sender: "b", Body: "see you soon"},
		{ID: "$3", Sender: "a", Body: "see you later"},
	}
	u := &ui{w: new(app.Window), spells: map[*widget.Editor]*spelling{}, selves: map[string]bool{}, current: "r"}
	u.timeline.room, u.timeline.msgs = "r", msgs
	u.backend = backend
	return u
}

// Until the model answers a draft the room's own words fill the row, and the one that
// clearly leads is the ghost; once it answers, its options come first with one of the
// room's, and its first is the ghost. Under three words, or mid-word, nothing is asked.
func TestTheNextWordsAreTheModelsThenTheRooms(t *testing.T) {
	u := nextWordsUI(nil)
	s := u.spellingOf(&u.composer)
	draft := "well see you "
	o := u.offerAt(draft, len([]rune(draft)), s)
	if fmt.Sprint(o.options) != "[soon later see]" || o.ghost != "soon " || o.model {
		t.Fatalf("before the model: options %v ghost %q model %v; want [soon later see], the room's soon", o.options, o.ghost, o.model)
	}
	s.model.text = draft
	s.model.answer = &domain.ModelResult{Text: " tomorrow then", Options: []string{"tomorrow then", "Soon", "there"}, Model: "qwen"}
	o = u.offerAt(draft, len([]rune(draft)), s)
	if fmt.Sprint(o.options) != "[tomorrow then Soon there]" || o.ghost != "tomorrow then" || !o.model {
		t.Errorf("after the model: options %v ghost %q; want its three (soon once) and its ghost", o.options, o.ghost)
	}
	if o := u.offerAt("well see you there ", 19, s); o.model {
		t.Errorf("an answer about another draft is offered: %+v", o)
	}
	if got := draftForModel("see you ", 8); got != "" {
		t.Errorf("two words asked about: %q", got)
	}
	if got := draftForModel("well see you", 12); got != "" {
		t.Errorf("mid-word asked about: %q", got)
	}
	if got := draftForModel("well see you ", 5); got != "" {
		t.Errorf("caret inside asked about: %q", got)
	}
}

// Right takes the model's first word, Tab all of it; choose_N takes the N-th next word
// with a space, or mid-word the N-th finished word.
func TestTakingTheNextWords(t *testing.T) {
	u := nextWordsUI(nil)
	ed := &widget.Editor{}
	at := func(text string) {
		ed.SetText(text)
		n := len([]rune(text))
		ed.SetCaret(n, n)
	}
	o := nextOffer{ghost: "tomorrow then", model: true, options: []string{"tomorrow then", "soon", "there."}}
	for _, tc := range []struct {
		do   func()
		want string
	}{
		{func() { u.takeGhost(ed, o, false) }, "see you all tomorrow "},
		{func() { u.takeGhost(ed, o, true) }, "see you all tomorrow then "},
		{func() { u.chooseNext(ed, o, 1) }, "see you all soon "},
		{func() { u.chooseNext(ed, o, 2) }, "see you all there."},
		{func() { u.chooseNext(ed, o, 4) }, "see you all "},
	} {
		at("see you all ")
		tc.do()
		if got := ed.Text(); got != tc.want {
			t.Errorf("%q, want %q", got, tc.want)
		}
		if caret, _ := ed.Selection(); caret != len([]rune(tc.want)) {
			t.Errorf("caret %d in %q, want the end", caret, tc.want)
		}
	}
	at("Привет hel")
	u.chooseNext(ed, nextOffer{words: []domain.WordCandidate{{Word: "hello"}, {Word: "helmet"}}}, 1)
	if got := ed.Text(); got != "Привет helmet " {
		t.Errorf("mid-word: %q", got)
	}
}

// The model is asked once per draft (a held space is the same ask); an answer that comes
// back after the draft moved on is dropped; a failure and a refusal show on the marker,
// and the model that answered is named. A declined model is never asked.
func TestTheModelIsAskedOncePerDraftAndALateAnswerDropped(t *testing.T) {
	const first = "well see you " // a draft at a word's end
	b := &modelBackend{asked: make(chan domain.ModelRequest, 8), replies: map[string]modelReply{
		first:    {res: domain.ModelResult{Text: "soon", Model: "qwen"}},
		"ok":     {res: domain.ModelResult{Text: "soon", Options: []string{"soon"}, Model: "qwen"}},
		"fail":   {err: errors.New("no model")},
		"refuse": {res: domain.ModelResult{Refusal: domain.ModelRefusedOff}},
	}}
	u := nextWordsUI(b.serve(t))
	s := u.spellingOf(&u.composer)
	ctx := t.Context()
	follow := func(text string) {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.followModel(ctx, s, text, len([]rune(text)), "$root", false)
	}

	follow(first)
	asked := s.model.gen
	follow("well see you  ")
	req := <-b.asked
	if req.Draft != first || req.ReplyTo != "$root" || req.RoomID != "r" || req.Task != domain.ModelComplete {
		t.Fatalf("asked %+v", req)
	}
	if s.model.gen != asked {
		t.Errorf("a held space asked again")
	}
	follow("well see you t") // moved on, then a new ask
	follow("well see you there ")
	u.askModel(ctx, s, asked, req)
	if s.model.answer != nil || s.model.name != "" {
		t.Fatalf("the answer about an old draft was filed: %+v", s.model)
	}
	for _, tc := range []struct{ draft, want string }{{"ok", "qwen"}, {"fail", "failing"}, {"refuse", "not ready"}} {
		u.askModel(ctx, s, s.model.gen, domain.ModelRequest{Draft: tc.draft})
		if got := u.marker(s); got != tc.want {
			t.Errorf("%s: marker %q, want %q", tc.draft, got, tc.want)
		}
	}
	u.completeConf.Model.Declined = true
	if got := u.marker(s); got != "" {
		t.Errorf("declined: marker %q", got)
	}
	gen := s.model.gen
	follow("still see you now ")
	if s.model.text != "" || s.model.gen != gen+1 {
		t.Errorf("a declined model was asked: %+v", s.model)
	}
}
