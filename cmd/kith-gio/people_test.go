//go:build gio

package main

import (
	"context"
	"image"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"gioui.org/app"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
)

// phonebookKithd stands in for kithd's phonebook: one person (their ID, their DM) and
// their card (none while name is ""), its revision bumped by every write. other, when
// set, is another writer's change made before a write is checked, n counting the writes
// asked; a list or a card asked of held waits until its channel closes. known is the
// name a network gives the person, by which a list finds them while they have no card.
type phonebookKithd struct {
	backendv1connect.UnimplementedBackendServiceHandler
	mu     sync.Mutex
	known  string
	person string
	room   string
	name   string
	rev    int
	fields []*v1.CardField
	other  func(k *phonebookKithd, n int)
	writes []*v1.SetPersonFieldRequest
	held   map[string]chan struct{}
}

func (k *phonebookKithd) cardNow() *v1.PhonebookCard {
	if k.name == "" {
		return &v1.PhonebookCard{}
	}
	out := &v1.PhonebookCard{Card: k.name, Revision: strconv.Itoa(k.rev)}
	for _, f := range k.fields {
		out.Fields = append(out.Fields, &v1.CardField{Key: f.GetKey(), Values: slices.Clone(f.GetValues()), List: f.GetList()})
	}
	return out
}

// set writes key = values into the card, as a writer does.
func (k *phonebookKithd) set(key string, values ...string) {
	i := slices.IndexFunc(k.fields, func(f *v1.CardField) bool { return f.GetKey() == key })
	switch {
	case len(values) == 0 && i >= 0:
		k.fields = slices.Delete(k.fields, i, i+1)
	case i >= 0:
		k.fields[i] = &v1.CardField{Key: key, Values: values}
	case len(values) > 0:
		k.fields = append(k.fields, &v1.CardField{Key: key, Values: values})
	}
	k.rev++
}

func (k *phonebookKithd) wait(on string) {
	k.mu.Lock()
	ch := k.held[on]
	k.mu.Unlock()
	if ch != nil {
		<-ch
	}
}

func (k *phonebookKithd) People(_ context.Context, r *connect.Request[v1.PeopleRequest]) (*connect.Response[v1.PeopleResponse], error) {
	q := r.Msg.GetQuery()
	k.wait("list " + q)
	k.mu.Lock()
	defer k.mu.Unlock()
	var people []*v1.PersonListed
	switch {
	case k.name != "" && strings.Contains(strings.ToLower(k.name), strings.ToLower(q)):
		people = append(people, &v1.PersonListed{Card: k.name})
	case k.name == "" && k.known != "" && strings.Contains(strings.ToLower(k.known), strings.ToLower(q)):
		people = append(people, &v1.PersonListed{Person: k.person, Name: k.known})
	}
	return connect.NewResponse(&v1.PeopleResponse{People: people}), nil
}

func (k *phonebookKithd) PersonCard(_ context.Context, r *connect.Request[v1.PersonCardRequest]) (*connect.Response[v1.PersonCardResponse], error) {
	m := r.Msg
	k.wait("card " + m.GetPerson() + m.GetCard() + m.GetRoomId())
	k.mu.Lock()
	defer k.mu.Unlock()
	switch {
	case m.GetPerson() == k.person && k.person != "", m.GetRoomId() == k.room && k.room != "":
		return connect.NewResponse(&v1.PersonCardResponse{Card: k.cardNow(), Person: k.person, People: []string{k.person}}), nil
	case m.GetCard() == k.name && k.name != "":
		return connect.NewResponse(&v1.PersonCardResponse{Card: k.cardNow(), People: []string{k.person}}), nil
	}
	return nil, connect.NewError(connect.CodeNotFound, nil)
}

func (k *phonebookKithd) SetPersonField(_ context.Context, r *connect.Request[v1.SetPersonFieldRequest]) (*connect.Response[v1.SetPersonFieldResponse], error) {
	m := r.Msg
	k.mu.Lock()
	defer k.mu.Unlock()
	k.writes = append(k.writes, m)
	if k.other != nil {
		k.other(k, len(k.writes))
	}
	if m.GetPerson() != k.person && (m.GetCard() != k.name || k.name == "") {
		return nil, connect.NewError(connect.CodeNotFound, nil)
	}
	if k.name == "" {
		k.name = m.GetName()
	} else if m.GetRevision() != strconv.Itoa(k.rev) {
		return nil, connect.NewError(connect.CodeAborted, nil)
	}
	k.set(m.GetKey(), m.GetValues()...)
	return connect.NewResponse(&v1.SetPersonFieldResponse{Card: k.cardNow()}), nil
}

func (k *phonebookKithd) PersonKeys(context.Context, *connect.Request[v1.PersonKeysRequest]) (*connect.Response[v1.PersonKeysResponse], error) {
	return connect.NewResponse(&v1.PersonKeysResponse{Keys: []string{"birthday", "pets", "role"}}), nil
}

// phonebookUI is a window on k.
func phonebookUI(t *testing.T, k *phonebookKithd) *ui {
	t.Helper()
	return kithdUI(t, k)
}

// kithdUI is a window on the kithd k stands in for.
func kithdUI(t *testing.T, k backendv1connect.BackendServiceHandler) *ui {
	t.Helper()
	path := filepath.Join(t.TempDir(), "s")
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle(backendv1connect.NewBackendServiceHandler(k))
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: time.Minute}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return &ui{w: new(app.Window), backend: daemon.NewRemote(path), th: material.NewTheme()}
}

// settled waits until done holds, under the window's lock.
func settled(t *testing.T, u *ui, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		u.mu.Lock()
		ok := done()
		u.mu.Unlock()
		if ok {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

// stays checks that held holds for a while: a late answer, dropped, changes nothing.
func stays(t *testing.T, u *ui, what string, held func() bool) {
	t.Helper()
	for deadline := time.Now().Add(300 * time.Millisecond); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		u.mu.Lock()
		ok := held()
		u.mu.Unlock()
		if !ok {
			t.Fatalf("no longer: %s", what)
		}
	}
}

// shownField is key's values on the card shown, joined.
func shownField(u *ui, key string) string {
	return strings.Join(valuesOf(u.person.read.GetCard(), key), ", ")
}

// writeShown opens the person's card, edits key to text and saves it, then waits until
// the card takes the answer.
func writeShown(t *testing.T, u *ui, k *phonebookKithd, key, text string) {
	t.Helper()
	u.mu.Lock()
	u.openPerson(t.Context(), &v1.PersonCardRequest{Person: k.person}, "Dana")
	c := u.person
	u.mu.Unlock()
	settled(t, u, "the card read", func() bool { return c.read != nil })
	u.mu.Lock()
	c.edit(key)
	c.editing.field.SetText(text)
	u.saveField(t.Context(), c)
	u.mu.Unlock()
	settled(t, u, "the write answered", func() bool { return !c.busy })
}

// A field is written over the card as shown. Another writer's change since, to another
// key, is kept and the field written onto it; one to the same key, or a card renamed, is
// kept and nothing is written; a writer who never stops makes the card give up.
func TestAFieldIsWrittenOverTheCardAsShownAndKeepsAnotherWriters(t *testing.T) {
	type want struct {
		writes int
		role   string
		pets   string
		name   string
		note   string
	}
	for _, tc := range []struct {
		label string
		other func(k *phonebookKithd, n int)
		want  want
	}{
		{"alone", nil, want{1, "lawyer", "cat", "Dana", ""}},
		{"another key changed meanwhile", func(k *phonebookKithd, n int) {
			if n == 1 {
				k.set("pets", "dog")
			}
		}, want{2, "lawyer", "dog", "Dana", ""}},
		{"the same key changed meanwhile", func(k *phonebookKithd, n int) {
			if n == 1 {
				k.set("role", "judge")
			}
		}, want{1, "judge", "cat", "Dana", "changed elsewhere"}},
		{"the card renamed meanwhile", func(k *phonebookKithd, n int) {
			if n == 1 {
				k.name, k.rev = "Dana Levi", k.rev+1
			}
		}, want{1, "clerk", "cat", "Dana Levi", "changed elsewhere"}},
		{"another writer never stops", func(k *phonebookKithd, _ int) {
			k.set("pets", "dog")
		}, want{writeTries, "clerk", "dog", "Dana", "Not written"}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			k := &phonebookKithd{person: "@dana:x", name: "Dana", fields: []*v1.CardField{
				{Key: "role", Values: []string{"clerk"}}, {Key: "pets", Values: []string{"cat"}},
			}}
			k.other = tc.other
			u := phonebookUI(t, k)
			writeShown(t, u, k, "role", "lawyer")
			u.mu.Lock()
			defer u.mu.Unlock()
			k.mu.Lock()
			defer k.mu.Unlock()
			got := want{len(k.writes), strings.Join(valuesOf(k.cardNow(), "role"), ","), strings.Join(valuesOf(k.cardNow(), "pets"), ","), k.name, tc.want.note}
			if got != tc.want || !strings.Contains(u.person.note, tc.want.note) {
				t.Fatalf("kithd holds %+v, the card says %q; want %+v", got, u.person.note, tc.want)
			}
			if tc.want.note == "Not written" {
				return // the card stays as shown, the field open to try again
			}
			if u.person.editing != nil || shownField(u, "role") != got.role || shownField(u, "pets") != got.pets {
				t.Fatalf("the card shows role %q pets %q (field open %v), kithd holds %+v", shownField(u, "role"), shownField(u, "pets"), u.person.editing != nil, got)
			}
		})
	}
}

// A DM's card is asked by its room; once read, the window names the person by their ID,
// so a field written makes the card kithd holds of them (named as the window calls them).
func TestADMsCardIsWrittenByThePerson(t *testing.T) {
	k := &phonebookKithd{person: "@dana:x", room: "!dm:x"}
	u := phonebookUI(t, k)
	u.mu.Lock()
	u.openPerson(t.Context(), &v1.PersonCardRequest{RoomId: k.room}, "Dana")
	c := u.person
	u.mu.Unlock()
	settled(t, u, "the card read", func() bool { return c.read != nil })
	u.mu.Lock()
	c.edit("role")
	c.editing.field.SetText("lawyer, judge")
	u.saveField(t.Context(), c)
	u.mu.Unlock()
	settled(t, u, "the write answered", func() bool { return !c.busy })
	k.mu.Lock()
	defer k.mu.Unlock()
	if c.note != "" || k.name != "Dana" || !slices.Equal(valuesOf(k.cardNow(), "role"), []string{"lawyer", "judge"}) {
		t.Fatalf("note %q, kithd's card %q holds %v", c.note, k.name, valuesOf(k.cardNow(), "role"))
	}
}

// Only the last list typed and the card open take kithd's answers: an earlier answer,
// come late, is dropped.
func TestALateAnswerIsDropped(t *testing.T) {
	k := &phonebookKithd{person: "@dana:x", name: "Dana", held: map[string]chan struct{}{
		"list ": make(chan struct{}), "card @dana:x": make(chan struct{}),
	}}
	u := phonebookUI(t, k)
	u.mu.Lock()
	u.openPeople(t.Context())
	l := u.people
	l.query.SetText("zed")
	u.findPeople(t.Context(), l)
	u.mu.Unlock()
	settled(t, u, "the narrowed list", func() bool { return l.read })
	close(k.held["list "])
	stays(t, u, `the list for "zed" shows no one`, func() bool { return len(l.people) == 0 })
	u.mu.Lock()
	u.openPerson(t.Context(), &v1.PersonCardRequest{Person: k.person}, "Dana")
	first := u.person
	u.openPerson(t.Context(), &v1.PersonCardRequest{Card: k.name}, "Dana")
	second := u.person
	u.mu.Unlock()
	settled(t, u, "the second card read", func() bool { return second.read != nil })
	close(k.held["card @dana:x"])
	stays(t, u, "the card open is the one opened last", func() bool {
		return u.person == second && first.read == nil && second.who.GetCard() == k.name
	})
}

// drawPeople lays the People list and the card out once, as a frame does.
func drawPeople(t *testing.T, u *ui) {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	var r input.Router
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(800, 800)), Source: r.Source()}
	if u.people != nil {
		u.layoutPeople(t.Context(), gtx)
	}
	if u.person != nil {
		u.layoutPerson(t.Context(), gtx)
	}
}

// click clicks btn, under the window's lock, and draws the frame that takes it.
func click(t *testing.T, u *ui, btn func() *widget.Clickable) {
	t.Helper()
	u.mu.Lock()
	btn().Click()
	u.mu.Unlock()
	drawPeople(t, u)
}

// The People list's row opens the card; a field's row opens it for writing, Save writes
// it; Add a field offers the keys the cards use that this one does not.
func TestThePeopleListOpensACardWhoseFieldsAreWrittenInPlace(t *testing.T) {
	k := &phonebookKithd{person: "@dana:x", name: "Dana", fields: []*v1.CardField{{Key: "role", Values: []string{"clerk"}}}}
	u := phonebookUI(t, k)
	u.pal = themeOf(config.Config{}, config.Device{})
	u.mu.Lock()
	u.openPeople(t.Context())
	l := u.people
	u.mu.Unlock()
	settled(t, u, "the list read", func() bool { return l.read })
	drawPeople(t, u)
	click(t, u, func() *widget.Clickable { return &l.btns[0] })
	settled(t, u, "the card read", func() bool { return u.person != nil && u.person.read != nil })
	drawPeople(t, u)
	c := u.person
	click(t, u, func() *widget.Clickable { return &c.btns[0] })
	u.mu.Lock()
	if c.editing == nil || c.editing.key != "role" || c.editing.field.Text() != "clerk" {
		u.mu.Unlock()
		t.Fatal("a click on role did not open it for writing with its value")
	}
	c.editing.field.SetText("lawyer")
	u.mu.Unlock()
	click(t, u, func() *widget.Clickable { return &c.editing.save })
	settled(t, u, "the field written", func() bool { return c.editing == nil && !c.busy })
	if got := shownField(u, "role"); got != "lawyer" {
		t.Fatalf("the card shows role %q", got)
	}
	drawPeople(t, u)
	click(t, u, func() *widget.Clickable { return &c.add })
	settled(t, u, "the keys read", func() bool { return c.adding != nil && c.adding.keys != nil })
	u.mu.Lock()
	defer u.mu.Unlock()
	if !slices.Equal(c.adding.keys, []string{"birthday", "pets"}) {
		t.Fatalf("Add a field offers %v", c.adding.keys)
	}
}

// A person People lists with no card yet opens by their ID, under the name the list gave.
func TestThePeopleListOpensAPersonWithNoCardYet(t *testing.T) {
	k := &phonebookKithd{person: "telegram:7", known: "Linda A"}
	u := phonebookUI(t, k)
	u.pal = themeOf(config.Config{}, config.Device{})
	u.mu.Lock()
	u.openPeople(t.Context())
	l := u.people
	l.query.SetText("linda")
	u.findPeople(t.Context(), l)
	u.mu.Unlock()
	settled(t, u, "the list read", func() bool { return l.read && len(l.people) == 1 })
	drawPeople(t, u)
	click(t, u, func() *widget.Clickable { return &l.btns[0] })
	settled(t, u, "the card read", func() bool { return u.person != nil && (u.person.read != nil || u.person.note != "") })
	u.mu.Lock()
	defer u.mu.Unlock()
	if c := u.person; c.note != "" || c.who.GetPerson() != "telegram:7" || c.name != "Linda A" {
		t.Fatalf("opened %v as %q (%s)", c.who, c.name, c.note)
	}
}
