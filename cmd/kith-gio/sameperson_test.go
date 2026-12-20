//go:build gio

package main

import (
	"context"
	"image"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/config"
)

// The pictures offered: each account's own, each of the person's accounts' for all (the
// account's own last, once), and the picture saved for them.
func TestThePicturesAPersonMayHave(t *testing.T) {
	values := func(cs []pictureChoice) []string {
		var out []string
		for _, c := range cs {
			out = append(out, c.value)
		}
		return out
	}
	if got := values(pictureChoices(nil, "@a:x")); !slices.Equal(got, []string{"", "@a:x"}) {
		t.Errorf("a new person: %q", got)
	}
	dana := &config.Identity{Alias: "Dana", IDs: []string{"@a:x", "@d:x"}, Picture: "file:abc"}
	if got := values(pictureChoices(dana, "@a:x")); !slices.Equal(got, []string{"", "@d:x", "@a:x", "file:abc"}) {
		t.Errorf("one of Dana's: %q", got)
	}
	dana.Picture = "@d:x"
	if got := values(pictureChoices(dana, "@t:x")); !slices.Equal(got, []string{"", "@a:x", "@d:x", "@t:x"}) {
		t.Errorf("Dana, one account's picture for all: %q", got)
	}
}

// identityKithd stands in for kithd's [[display.identity]]: the people, and each written.
type identityKithd struct {
	backendv1connect.UnimplementedBackendServiceHandler
	mu      sync.Mutex
	people  []*v1.Identity
	written []*v1.SetIdentityRequest
}

func (k *identityKithd) Identities(context.Context, *connect.Request[v1.IdentitiesRequest]) (*connect.Response[v1.IdentitiesResponse], error) {
	return connect.NewResponse(&v1.IdentitiesResponse{Identities: k.people}), nil
}

func (k *identityKithd) SetIdentity(_ context.Context, r *connect.Request[v1.SetIdentityRequest]) (*connect.Response[v1.SetIdentityResponse], error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.written = append(k.written, r.Msg)
	return connect.NewResponse(&v1.SetIdentityResponse{}), nil
}

// drawSame lays the card out once, as a frame does.
func drawSame(t *testing.T, u *ui) {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	var r input.Router
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(800, 900)), Source: r.Source()}
	if u.sameAs != nil {
		u.layoutSame(t.Context(), gtx)
	}
}

// openSame opens the card for account and waits until your people are read.
func openSame(t *testing.T, u *ui, account, name string) *sameAs {
	t.Helper()
	u.mu.Lock()
	u.samePerson(t.Context(), account, name)
	s := u.sameAs
	u.mu.Unlock()
	settled(t, u, "your people read", func() bool { return s.read })
	drawSame(t, u)
	return s
}

// clickSame clicks btn and draws the frame that takes it.
func clickSame(t *testing.T, u *ui, btn *widget.Clickable) {
	t.Helper()
	u.mu.Lock()
	btn.Click()
	u.mu.Unlock()
	drawSame(t, u)
}

// One of your people picked brings their color and picture, and Save writes them with
// the account; an account already theirs opens on them; a new person needs a name.
func TestSamePersonAsWritesTheirColorAndPicture(t *testing.T) {
	k := &identityKithd{people: []*v1.Identity{
		{Alias: "Dana", Ids: []string{"@dana:x"}, Color: "#ff0000", Picture: "file:abc"},
		{Alias: "Sam", Ids: []string{"@sam:x"}},
	}}
	u := kithdUI(t, k)
	u.pal = themeOf(config.Config{}, config.Device{})

	s := openSame(t, u, "@dana:tg", "Dana T")
	if s.alias != "" {
		t.Fatalf("a stranger opens on %q, want a new person", s.alias)
	}
	clickSame(t, u, &s.whoBtns[1])
	u.mu.Lock()
	if !s.colored.Value || s.color.Text() != "#ff0000" || s.picture != "file:abc" {
		t.Errorf("Dana picked: color %v %q, picture %q", s.colored.Value, s.color.Text(), s.picture)
	}
	u.mu.Unlock()
	clickSame(t, u, &s.picBtns[1]) // "@dana:x's, for all", the account's own after it
	clickSame(t, u, &s.save)
	settled(t, u, "the card closed", func() bool { return u.sameAs == nil })
	k.mu.Lock()
	got := k.written[0]
	k.mu.Unlock()
	if got.GetId() != "@dana:tg" || got.GetAlias() != "Dana" || got.GetColor() != "#ff0000" || got.GetPicture() != "@dana:x" {
		t.Errorf("written %v", got)
	}

	s = openSame(t, u, "@sam:x", "Sam")
	if s.alias != "Sam" || s.colored.Value || s.picture != "" {
		t.Errorf("Sam's own account opens on %q, colored %v, picture %q", s.alias, s.colored.Value, s.picture)
	}
	clickSame(t, u, &s.whoBtns[0])
	u.mu.Lock()
	s.named.SetText(" ")
	u.mu.Unlock()
	clickSame(t, u, &s.save)
	u.mu.Lock()
	defer u.mu.Unlock()
	if s.note != "Give them a name." || u.sameAs != s {
		t.Errorf("a new person unnamed: %q, card open %v", s.note, u.sameAs == s)
	}
}
