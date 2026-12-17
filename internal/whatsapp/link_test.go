package whatsapp

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/domain"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

// links records the status callbacks.
type links struct {
	mu  sync.Mutex
	got []string // "name link detail"
}

func (l *links) add(s domain.AccountStatus) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.got = append(l.got, s.Account+" "+[]string{"?", "unlinked", "connecting", "connected"}[s.Phase]+" "+s.Detail)
}

func (l *links) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.got...)
}

func TestLinkedIsTheAccountsWithADevice(t *testing.T) {
	t.Parallel()
	home, work := Account{Name: "home", Digits: ownDigits}, Account{Name: "work", Digits: "1500000001"}
	a, _, store := offline(t, home, work)
	linkedClient(t, store, ownDigits)
	got, err := a.SavedSessions(context.Background())
	if err != nil || !slices.Equal(got, []string{home.Name}) {
		t.Errorf("SavedSessions = (%v, %v), want home alone", got, err)
	}
}

// An account reports each link change (unlinked, connected, reconnecting, unlinked by
// the phone, removed); a replaced client reports nothing.
func TestAnAccountReportsItsLink(t *testing.T) {
	t.Parallel()
	account := Account{Name: "home", Digits: ownDigits}
	a, _, store := offline(t, account)
	l := &links{}
	a.OnStatus(l.add)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Start(ctx) }()
	defer func() { cancel(); <-done }()
	for deadline := time.Now().Add(5 * time.Second); len(l.all()) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("Start reported nothing")
		}
	}
	if got := l.all()[0]; !strings.HasPrefix(got, "home unlinked ") || !strings.Contains(got, "kith login whatsapp home") {
		t.Errorf("at Start = %q, want unlinked with how to link it", got)
	}

	client := linkedClient(t, store, ownDigits)
	a.mu.Lock()
	a.clients[ownDigits] = client
	a.mu.Unlock()
	a.handle(account, client, &events.Connected{})
	a.handle(account, client, &events.Disconnected{})
	stale := linkedClient(t, store, ownDigits)
	a.handle(account, stale, &events.Disconnected{})
	a.handle(account, client, &events.LoggedOut{})
	a.useAccounts(ctx, []Account{{Name: "work", Digits: "1500000001"}})

	got := l.all()[1:]
	want := []string{"home connected", "home connecting", "home unlinked", "home unlinked", "work unlinked"}
	if len(got) != len(want) {
		t.Fatalf("reports = %q, want %q", got, want)
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("report %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// A renamed account (same number) drops the old name's client and reports under the
// new name, without a restart.
func TestARenamedAccountReportsItsNewName(t *testing.T) {
	t.Parallel()
	a, _, store := offline(t, Account{Name: "bg", Digits: ownDigits})
	l := &links{}
	a.OnStatus(l.add)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Start(ctx) }()
	defer func() { cancel(); <-done }()
	for deadline := time.Now().Add(5 * time.Second); len(l.all()) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("Start reported nothing")
		}
	}
	old := whatsmeow.NewClient(store.container.NewDevice(), newLogger(slog.New(slog.DiscardHandler), "test"))
	a.mu.Lock()
	a.clients[ownDigits] = old
	a.mu.Unlock()

	a.useAccounts(ctx, []Account{{Name: "BG", Digits: ownDigits}})

	got := l.all()[1:]
	if len(got) != 2 || !strings.HasPrefix(got[0], "bg unlinked no longer in the config") ||
		!strings.HasPrefix(got[1], "BG unlinked ") || !strings.Contains(got[1], "kith login whatsapp BG") {
		t.Errorf("reports = %q, want bg gone and BG reported", got)
	}
	a.mu.Lock()
	kept := a.clients[ownDigits] == old
	a.mu.Unlock()
	if kept {
		t.Error("the old name's client still runs")
	}
}
