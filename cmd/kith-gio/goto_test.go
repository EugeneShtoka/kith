//go:build gio

package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"gioui.org/app"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/widget"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// goToKithd knows Dana everywhere, with whom you have the room !dm, and Eli, with whom
// you have none; Fay wrote in the place's rooms and Gil is in the open room, beside you.
// What it says of everywhere and of a person waits for held, when set.
type goToKithd struct {
	backendv1connect.UnimplementedBackendServiceHandler
	held chan struct{}
}

func (k goToKithd) wait() {
	if k.held != nil {
		<-k.held
	}
}

func (k goToKithd) People(_ context.Context, r *connect.Request[v1.PeopleRequest]) (*connect.Response[v1.PeopleResponse], error) {
	k.wait()
	out := &v1.PeopleResponse{}
	for _, name := range []string{"Dana", "Eli"} {
		if strings.Contains(strings.ToLower(name), strings.ToLower(r.Msg.GetQuery())) {
			out.People = append(out.People, &v1.PersonListed{Card: name})
		}
	}
	return connect.NewResponse(out), nil
}

func (k goToKithd) PersonCard(_ context.Context, r *connect.Request[v1.PersonCardRequest]) (*connect.Response[v1.PersonCardResponse], error) {
	k.wait()
	out := &v1.PersonCardResponse{Card: &v1.PhonebookCard{Card: r.Msg.GetCard()}}
	if r.Msg.GetCard() == "Dana" {
		out.Conversation = "!dm"
	}
	return connect.NewResponse(out), nil
}

func (goToKithd) SearchSenders(_ context.Context, r *connect.Request[v1.SearchSendersRequest]) (*connect.Response[v1.SearchSendersResponse], error) {
	out := &v1.SearchSendersResponse{}
	if !r.Msg.GetAllRooms() && slices.Equal(r.Msg.GetRoomIds(), []string{"!open"}) {
		out.Members = []*v1.Member{{UserId: "@fay:x", DisplayName: "Fay"}}
	}
	return connect.NewResponse(out), nil
}

func (goToKithd) Members(_ context.Context, r *connect.Request[v1.MembersRequest]) (*connect.Response[v1.MembersResponse], error) {
	out := &v1.MembersResponse{}
	if r.Msg.GetRoomId() == "!open" {
		out.Members = []*v1.Member{{UserId: "@me:x", DisplayName: "Me"}, {UserId: "@gil:x", DisplayName: "Gil"}}
	}
	return connect.NewResponse(out), nil
}

// goToUI is a desktop window on k with !open open and Go to up; press types a
// key, and rows is what the card lists.
func goToUI(t *testing.T, k goToKithd) (u *ui, r *input.Router, frame func(), press func(key.Name, ...key.Modifiers), rows func() []string) {
	t.Helper()
	dev := config.Device{}
	dev.Keys.FillDefaults()
	u = newUI(new(app.Window), kithdUI(t, k).backend, true, themeOf(config.Config{}, dev), dev, "")
	u.selves["@me:x"], u.current = true, "!open"
	u.takeRooms(u.beginRoomRead(), []domain.Room{{ID: "!dm", Name: "Dana's chat"}, {ID: "!open", Name: "Office"}})
	u.rail = rail{rows: []domain.RailRow{{Key: "work", Label: "Work"}}, holds: []map[domain.RoomID]bool{{"!open": true}}, btns: make([]widget.Clickable, 1)}
	u.goTo()
	r, frame = windowOf(t, u)
	press = func(name key.Name, mods ...key.Modifiers) {
		t.Helper()
		e := key.Event{Name: name, State: key.Press}
		for _, m := range mods {
			e.Modifiers |= m
		}
		r.Queue(e)
		frame()
		frame()
	}
	rows = func() []string {
		var out []string
		for _, row := range u.goToRows(u.going) {
			out = append(out, row.label)
		}
		return out
	}
	frame()
	frame()
	return u, r, frame, press, rows
}

// Down moves from the field into the people found, and Enter goes to the one under the
// cursor: to your conversation, or to the card of one you have none with.
func TestGoToAPersonFoundByTyping(t *testing.T) {
	for _, tc := range []struct {
		typed string
		down  int
		at    string
		room  domain.RoomID
		card  string
	}{
		{"dana", 1, "Dana", "!dm", ""}, // under the room her name finds
		{"eli", 0, "Eli", "!open", "Eli"},
	} {
		t.Run(tc.typed, func(t *testing.T) {
			u, r, frame, press, rows := goToUI(t, goToKithd{})
			r.Queue(key.EditEvent{Text: tc.typed})
			frame()
			settled(t, u, "the person found", func() bool { return slices.Contains(rows(), tc.at) })
			for range tc.down {
				press(key.NameDownArrow)
			}
			if got := rows()[u.going.at]; got != tc.at {
				t.Fatalf("the cursor is on %q, want %q", got, tc.at)
			}
			press(key.NameReturn)
			settled(t, u, "gone there", func() bool { return u.going == nil })
			u.mu.Lock()
			defer u.mu.Unlock()
			card := ""
			if u.person != nil {
				card = u.person.who.GetCard()
			}
			if u.current != tc.room || card != tc.card {
				t.Errorf("room %q, card %q; want %q, %q", u.current, card, tc.room, tc.card)
			}
		})
	}
}

// Ctrl+S in Go to moves its scope on, and its people are the scope's: those who wrote in
// the place, then the open room's members but you, then none until one is typed.
func TestCtrlSMovesGoToThroughItsScopes(t *testing.T) {
	u, r, _, press, rows := goToUI(t, goToKithd{})
	for _, want := range [][]string{
		scopeRow:  {"Office", "Fay"},
		scopeRoom: {"Gil"},
	}[scopeRow:] {
		press("S", key.ModCtrl)
		settled(t, u, strings.Join(want, ", ")+" listed", func() bool { return slices.Equal(rows(), want) })
	}
	press("S", key.ModCtrl)
	if want := []string{"Dana's chat", "Office", "Work"}; !slices.Equal(rows(), want) || !r.Source().Focused(&u.going.query) {
		t.Errorf("back everywhere it lists %q, want %q, the field focused", rows(), want)
	}
	press(key.NameEscape)
	if u.going != nil {
		t.Error("Esc left it open")
	}
}

// Ctrl+S in the search field moves its scope on, past This room while none is open.
func TestCtrlSMovesTheSearchScope(t *testing.T) {
	u, _, frame, press, _ := goToUI(t, goToKithd{})
	u.going, u.focus = nil, &u.search
	frame()
	var got []searchScope
	for range 3 {
		press("S", key.ModCtrl)
		got = append(got, u.searchScope)
	}
	u.current = ""
	for range 2 {
		press("S", key.ModCtrl)
		got = append(got, u.searchScope)
	}
	if want := []searchScope{scopeRow, scopeRoom, scopeAll, scopeRow, scopeAll}; !slices.Equal(got, want) {
		t.Errorf("scopes %v, want %v", got, want)
	}
}

// People found for a scope left since are not listed in the one shown now.
func TestGoToDropsAnotherScopesPeople(t *testing.T) {
	k := goToKithd{held: make(chan struct{})}
	u, r, frame, press, rows := goToUI(t, k)
	r.Queue(key.EditEvent{Text: "a"}) // Dana's, everywhere, and Fay's here
	frame()
	press("S", key.ModCtrl)
	here := func() bool { return slices.Equal(rows(), []string{"Fay"}) }
	settled(t, u, "the place's people", here)
	close(k.held)
	stays(t, u, "the place's people alone", here)
}

// Closed, or typed into, before kithd says where your conversation with the person picked
// is, Go to goes nowhere.
func TestGoToAPersonLeftGoesNowhere(t *testing.T) {
	for name, leave := range map[string]func(r *input.Router, frame func(), press func(key.Name, ...key.Modifiers)){
		"closed": func(_ *input.Router, _ func(), press func(key.Name, ...key.Modifiers)) { press(key.NameEscape) },
		"typed into": func(r *input.Router, frame func(), _ func(key.Name, ...key.Modifiers)) {
			r.Queue(key.EditEvent{Text: "x"})
			frame()
		},
	} {
		t.Run(name, func(t *testing.T) {
			k := goToKithd{held: make(chan struct{})}
			u, r, frame, press, _ := goToUI(t, k)
			u.mu.Lock()
			u.goToPerson(t.Context(), u.going, &v1.PersonListed{Card: "Dana"})
			u.mu.Unlock()
			leave(r, frame, press)
			close(k.held)
			stays(t, u, "the room open", func() bool { return u.current == "!open" && u.person == nil })
		})
	}
}
