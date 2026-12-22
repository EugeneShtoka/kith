//go:build gio

package main

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"connectrpc.com/connect"
	"gioui.org/app"
	"gioui.org/widget"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	pc "github.com/EugeneShtoka/kith/internal/api/backend/v1/protoconv"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// A link kithd hands the window opens the chat it names among the profile's rooms, at
// its message; one naming none says so; one before the rooms are read waits for them.
func TestAHandedLinkOpensItsChat(t *testing.T) {
	const general domain.RoomID = "matrix:4f1c9e2a7b3d5c60/!general:example.org"
	newWindow := func() *ui {
		return &ui{
			w: new(app.Window), backend: daemon.NewRemote(filepath.Join(t.TempDir(), "none")),
			drafts: newDrafts(), mentions: map[*widget.Editor][]domain.Mention{},
			presents: make(chan domain.RoomID, 1),
		}
	}
	ctx := context.Background()

	u := newWindow()
	u.followLink(ctx, "matrix:roomid/general:example.org")
	if u.link != "matrix:roomid/general:example.org" || u.current != "" {
		t.Fatalf("before the rooms: kept %q, opened %q", u.link, u.current)
	}

	u = newWindow()
	u.rooms = []domain.Room{{ID: "matrix:4f1c9e2a7b3d5c60/!other:example.org"}, {ID: general}}
	u.followLink(ctx, "matrix:roomid/general:example.org/e/ev1")
	u.mu.Lock()
	if u.current != general || u.timeline.jump != domain.TypedEventID(general, "$ev1") || <-u.presents != general {
		t.Errorf("opened %q at %q", u.current, u.timeline.jump)
	}
	u.mu.Unlock()

	u.followLink(ctx, "matrix:roomid/elsewhere:example.org")
	u.mu.Lock()
	if u.current != general || u.note != "That link names no chat in this profile" {
		t.Errorf("a link to no chat here: in %q, said %q", u.current, u.note)
	}
	u.mu.Unlock()
}

// accountsKithd names the connected accounts.
type accountsKithd struct {
	backendv1connect.UnimplementedBackendServiceHandler
	accounts []domain.Account
}

func (k *accountsKithd) Accounts(context.Context, *connect.Request[v1.AccountsRequest]) (*connect.Response[v1.AccountsResponse], error) {
	return connect.NewResponse(&v1.AccountsResponse{Accounts: pc.AccountsToProto(k.accounts)}), nil
}

// A link to a chat two accounts are in opens it as the network's default account, else
// asks which, and opens it as the one picked.
func TestAHandedLinkInSeveralAccountsAsksWhich(t *testing.T) {
	const ann, bob domain.RoomID = "matrix:4f1c9e2a7b3d5c60/!general:example.org", "matrix:0a1b2c3d4e5f6071/!general:example.org"
	accounts := []domain.Account{
		{Network: domain.ProtocolMatrix, On: domain.OwnerOf(ann), Name: "@ann:example.org"},
		{Network: domain.ProtocolMatrix, On: domain.OwnerOf(bob), Name: "@bob:example.org"},
	}
	window := func(accounts []domain.Account) *ui {
		u := kithdUI(t, &accountsKithd{accounts: accounts})
		u.drafts, u.mentions, u.presents = newDrafts(), map[*widget.Editor][]domain.Mention{}, make(chan domain.RoomID, 1)
		u.rooms = []domain.Room{{ID: ann}, {ID: bob}}
		return u
	}
	const link = "matrix:roomid/general:example.org"

	u := window(accounts)
	u.followLink(t.Context(), link)
	u.mu.Lock()
	l := u.linking
	if l == nil || u.current != "" || l.title != "Matrix: which account?" || !slices.Equal(l.links, []string{"@ann:example.org", "@bob:example.org"}) {
		t.Fatalf("opened %q, asked %+v", u.current, l)
	}
	l.take(l.links[1])
	u.mu.Unlock()
	settled(t, u, "bob's chat open", func() bool { return u.current == bob })

	accounts[1].Default = true
	u = window(accounts)
	u.followLink(t.Context(), link)
	if u.linking != nil || u.current != bob {
		t.Errorf("with bob's the default: opened %q, asked %v", u.current, u.linking != nil)
	}
}
