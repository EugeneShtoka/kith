//go:build gio

package main

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// loginKithd stands in for kithd's logins: one network, a script of steps answered in
// turn, a code or QR step's answer held until the phone is used (scanned closed), and
// the bridge's config as configKithd keeps it. moves is how many config writes another
// writer gets in before, each adding its own account.
type loginKithd struct {
	configKithd
	lmu       sync.Mutex
	script    []*v1.LoginStep
	last      *v1.LoginStep
	answers   []map[string]string
	insteads  []string
	canceled  []string
	signedOut []string
	scanned   chan struct{}
	moves     int
	rails     int // rails read: the page has the rail read again once a login ends
}

const loginName = "login-1"

func newLoginKithd(script ...*v1.LoginStep) *loginKithd {
	for _, s := range script {
		if s.GetLogin() == "" && s.GetDone() == "" && !s.GetRestart() {
			s.Login = loginName
		}
	}
	return &loginKithd{script: script, scanned: make(chan struct{})}
}

func (k *loginKithd) LoginNetworks(context.Context, *connect.Request[v1.LoginNetworksRequest]) (*connect.Response[v1.LoginNetworksResponse], error) {
	return connect.NewResponse(&v1.LoginNetworksResponse{Networks: []*v1.LoginNetwork{
		{Network: "instagram", Label: "Instagram", Accounts: []*v1.LoginAccount{{Name: "home", Detail: "@home"}}},
	}}), nil
}

// next is the script's next step; k.lmu held.
func (k *loginKithd) next() *v1.LoginStep {
	if len(k.script) == 0 {
		return &v1.LoginStep{Done: "the script ran out"}
	}
	k.last, k.script = k.script[0], k.script[1:]
	return k.last
}

func (k *loginKithd) BeginLogin(context.Context, *connect.Request[v1.BeginLoginRequest]) (*connect.Response[v1.BeginLoginResponse], error) {
	k.lmu.Lock()
	defer k.lmu.Unlock()
	return connect.NewResponse(&v1.BeginLoginResponse{Step: k.next()}), nil
}

func (k *loginKithd) AnswerLogin(ctx context.Context, r *connect.Request[v1.AnswerLoginRequest]) (*connect.Response[v1.AnswerLoginResponse], error) {
	k.lmu.Lock()
	k.answers = append(k.answers, maps.Clone(r.Msg.GetValues()))
	shown := k.last
	k.lmu.Unlock()
	if shown.GetQr() != "" || shown.GetCode() != "" {
		select {
		case <-k.scanned:
		case <-ctx.Done():
			return nil, connect.NewError(connect.CodeCanceled, ctx.Err())
		}
	}
	k.lmu.Lock()
	defer k.lmu.Unlock()
	return connect.NewResponse(&v1.AnswerLoginResponse{Step: k.next()}), nil
}

func (k *loginKithd) InsteadLogin(_ context.Context, r *connect.Request[v1.InsteadLoginRequest]) (*connect.Response[v1.InsteadLoginResponse], error) {
	k.lmu.Lock()
	defer k.lmu.Unlock()
	k.insteads = append(k.insteads, r.Msg.GetLogin())
	return connect.NewResponse(&v1.InsteadLoginResponse{}), nil
}

func (k *loginKithd) CancelLogin(_ context.Context, r *connect.Request[v1.CancelLoginRequest]) (*connect.Response[v1.CancelLoginResponse], error) {
	k.lmu.Lock()
	defer k.lmu.Unlock()
	k.canceled = append(k.canceled, r.Msg.GetLogin())
	return connect.NewResponse(&v1.CancelLoginResponse{}), nil
}

func (k *loginKithd) SignOut(_ context.Context, r *connect.Request[v1.SignOutRequest]) (*connect.Response[v1.SignOutResponse], error) {
	k.lmu.Lock()
	defer k.lmu.Unlock()
	k.signedOut = append(k.signedOut, r.Msg.GetSpaceId()+" forget="+strconv.FormatBool(r.Msg.GetForget()))
	return connect.NewResponse(&v1.SignOutResponse{}), nil
}

func (k *loginKithd) Rail(context.Context, *connect.Request[v1.RailRequest]) (*connect.Response[v1.RailResponse], error) {
	k.lmu.Lock()
	defer k.lmu.Unlock()
	k.rails++
	return connect.NewResponse(&v1.RailResponse{}), nil
}

// UpdateConfig lets another writer in first while moves last: it adds an account of its
// own, so the page's write is over an older revision.
func (k *loginKithd) UpdateConfig(ctx context.Context, r *connect.Request[v1.UpdateConfigRequest]) (*connect.Response[v1.UpdateConfigResponse], error) {
	k.mu.Lock()
	if k.moves > 0 {
		k.moves--
		_ = k.cfg.Write("instagram.account", map[string]string{"name": "theirs" + strconv.Itoa(k.rev)})
		k.rev++
	}
	k.mu.Unlock()
	return k.configKithd.UpdateConfig(ctx, r)
}

// heard is what kithd was told, under its lock.
func (k *loginKithd) heard(read func()) {
	k.lmu.Lock()
	defer k.lmu.Unlock()
	read()
}

// accountNames are the Instagram accounts the bridge's config holds.
func (k *loginKithd) accountNames() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []string
	for _, a := range k.cfg.Instagram.Accounts {
		out = append(out, a.Name)
	}
	return out
}

// loginUI is a window on k with the settings page open and the networks read.
func loginUI(t *testing.T, k *loginKithd) *ui {
	t.Helper()
	u := kithdUI(t, k)
	u.pal = themeOf(config.Config{}, config.Device{})
	u.devicePath = filepath.Join(t.TempDir(), "device.toml")
	if err := os.WriteFile(u.devicePath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	u.openSettings()
	u.mu.Unlock()
	u.readNetworks(t.Context())
	if !u.accounts.read {
		t.Fatal(u.accounts.note)
	}
	return u
}

// begin starts a login of account ("" a new one) on the one network.
func begin(t *testing.T, u *ui, account string) *loginRun {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	u.beginLogin(t.Context(), u.accounts.networks[0], account)
	return u.accounts.run
}

// typeAndSend fills the step's fields in order and sends them, as Continue does.
func typeAndSend(t *testing.T, u *ui, r *loginRun, values ...string) {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	for i, v := range values {
		r.fields[i].SetText(v)
	}
	u.submitLogin(r)
}

func askStep(note string, fields ...*v1.LoginField) *v1.LoginStep {
	return &v1.LoginStep{Note: note, Ask: fields}
}

// A login is led a step at a time from the page: the fields asked (a suggestion filled
// in, a secret shown as dots once sent), the new account written into the bridge's
// config, the QR code drawn with its other way, and the end said; the window keeps no
// answer.
func TestALoginIsLedAStepAtATime(t *testing.T) {
	k := newLoginKithd(
		askStep("", &v1.LoginField{Key: "user", Label: "User", Value: "me"}, &v1.LoginField{Key: "pass", Label: "Password", Secret: true}),
		&v1.LoginStep{Configure: &v1.LoginRecord{Table: "instagram.account", Values: map[string]string{"name": "work"}}, Account: "work"},
		&v1.LoginStep{Qr: "https://example.invalid/pair", Instead: "Use a code", Note: "Scan it with the phone."},
		&v1.LoginStep{Done: "Signed in to Instagram work."},
	)
	u := loginUI(t, k)
	drawSettings(t, u)
	u.mu.Lock()
	u.accounts.pick[0][1].Click() // New account
	u.mu.Unlock()
	drawSettings(t, u)
	var r *loginRun
	settled(t, u, "the fields asked", func() bool { r = u.accounts.run; return r != nil && len(r.ask) == 2 })
	drawSettings(t, u)
	u.mu.Lock()
	suggested, masked := r.fields[0].Text(), r.fields[1].Mask
	u.mu.Unlock()
	if suggested != "me" || masked != '•' {
		t.Fatalf("the user field holds %q, the password masked %q", suggested, masked)
	}
	typeAndSend(t, u, r, "alice", "s3cret")
	settled(t, u, "the QR code shown", func() bool { return r.qr != nil })
	drawSettings(t, u)
	u.mu.Lock()
	answered, title, fields := slices.Clone(r.answered), loginTitle(r), len(r.fields)
	u.mu.Unlock()
	want := []answeredField{{"user", "User", "alice"}, {"pass", "Password", hiddenAnswer}}
	if !slices.Equal(answered, want) || title != "Instagram work" || fields != 0 {
		t.Fatalf("answered %v, titled %q, %d fields left", answered, title, fields)
	}
	k.heard(func() {
		if len(k.answers) < 1 || k.answers[0]["user"] != "alice" || k.answers[0]["pass"] != "s3cret" {
			t.Fatalf("kithd was answered %v", k.answers)
		}
	})
	if got := k.accountNames(); !slices.Equal(got, []string{"work"}) {
		t.Fatalf("the config holds accounts %v", got)
	}
	u.mu.Lock()
	r.other.Click()
	u.mu.Unlock()
	drawSettings(t, u)
	settled(t, u, "the other way taken", func() bool {
		var n int
		k.heard(func() { n = len(k.insteads) })
		return n == 1
	})
	close(k.scanned)
	settled(t, u, "the end said", func() bool { return u.accounts.run == nil })
	drawSettings(t, u)
	if u.accounts.note != "Signed in to Instagram work." {
		t.Fatalf("the page says %q", u.accounts.note)
	}
	settled(t, u, "the rail read again", func() bool {
		var n int
		k.heard(func() { n = k.rails })
		return n == 1
	})
}

// A required field left empty is asked again with nothing sent; a field kithd asks again
// (refused) drops its earlier answer and says why.
func TestARefusedFieldIsAskedAgain(t *testing.T) {
	user, code := &v1.LoginField{Key: "user", Label: "User"}, &v1.LoginField{Key: "code", Label: "Code"}
	k := newLoginKithd(askStep("", user, code), askStep("That code is wrong.", code), &v1.LoginStep{Done: "Signed in."})
	u := loginUI(t, k)
	r := begin(t, u, "home")
	settled(t, u, "the fields asked", func() bool { return len(r.ask) == 2 })
	typeAndSend(t, u, r, "alice", "")
	u.mu.Lock()
	note, busy := r.note, r.busy
	u.mu.Unlock()
	k.heard(func() {
		if note != "Code is needed" || busy || len(k.answers) != 0 {
			t.Fatalf("the page says %q (busy %v), kithd was answered %v", note, busy, k.answers)
		}
	})
	typeAndSend(t, u, r, "alice", "111")
	settled(t, u, "the code asked again", func() bool { return len(r.ask) == 1 })
	u.mu.Lock()
	answered, note := slices.Clone(r.answered), r.note
	u.mu.Unlock()
	if !slices.Equal(answered, []answeredField{{"user", "User", "alice"}}) || note != "That code is wrong." {
		t.Fatalf("answered %v, the page says %q", answered, note)
	}
	typeAndSend(t, u, r, "222")
	settled(t, u, "signed in", func() bool { return u.accounts.run == nil && u.accounts.note == "Signed in." })
}

// A login canceled while kithd waits for the phone, or while the page waits for an
// answer, is ended in kithd too, and stays ended: nothing kithd answers after brings it
// back, and another can begin.
func TestACanceledLoginEndsInKithdAndStaysEnded(t *testing.T) {
	for _, first := range []*v1.LoginStep{
		{Code: "123-456", Note: "Type it on the phone."},
		askStep("", &v1.LoginField{Key: "user", Label: "User"}),
	} {
		t.Run(first.String(), func(t *testing.T) {
			k := newLoginKithd(first, &v1.LoginStep{Done: "Signed in."})
			u := loginUI(t, k)
			r := begin(t, u, "home")
			settled(t, u, "the step shown", func() bool { return r.code != "" || len(r.ask) > 0 })
			drawSettings(t, u)
			u.mu.Lock()
			r.stop.Click()
			u.mu.Unlock()
			drawSettings(t, u)
			settled(t, u, "kithd told", func() bool {
				var canceled []string
				k.heard(func() { canceled = slices.Clone(k.canceled) })
				return slices.Equal(canceled, []string{loginName})
			})
			close(k.scanned)
			stays(t, u, "ended", func() bool { return u.accounts.run == nil && u.accounts.note == "Sign-in canceled." })
			k.heard(func() { k.script = []*v1.LoginStep{{Done: "Signed in again."}} })
			begin(t, u, "home")
			settled(t, u, "another begun and ended", func() bool { return u.accounts.note == "Signed in again." })
		})
	}
}

// A login whose network needs kithd restarted ends saying so, as the TUI attached to a
// bridge does.
func TestARestartIsSaid(t *testing.T) {
	k := newLoginKithd(&v1.LoginStep{Restart: true, Done: "set up"})
	u := loginUI(t, k)
	begin(t, u, "")
	settled(t, u, "ended", func() bool { return u.accounts.run == nil })
	if want := "Could not sign in to Instagram: set up: restart kithd, then sign in again."; u.accounts.note != want {
		t.Fatalf("the page says %q", u.accounts.note)
	}
}

// The new account is written onto the bridge's config as another writer left it: both
// accounts are kept. Lost to another writer changeTries times, the login gives up and
// says why.
func TestANewAccountKeepsAnotherWritersConfig(t *testing.T) {
	for _, tc := range []struct {
		moves  int
		want   []string
		writes int
		failed bool
	}{
		{0, []string{"work"}, 1, false},
		{1, []string{"theirs0", "work"}, 2, false},
		{changeTries - 1, []string{"theirs0", "theirs1", "theirs2", "work"}, changeTries, false},
		{changeTries, []string{"theirs0", "theirs1", "theirs2", "theirs3"}, changeTries, true},
	} {
		t.Run(strconv.Itoa(tc.moves), func(t *testing.T) {
			k := newLoginKithd(
				&v1.LoginStep{Configure: &v1.LoginRecord{Table: "instagram.account", Values: map[string]string{"name": "work"}}},
				&v1.LoginStep{Done: "Signed in."},
			)
			k.moves = tc.moves
			u := loginUI(t, k)
			begin(t, u, "")
			settled(t, u, "ended", func() bool { return u.accounts.run == nil })
			if got := k.accountNames(); !slices.Equal(got, tc.want) {
				t.Fatalf("the config holds accounts %v", got)
			}
			k.mu.Lock()
			writes := k.writes
			k.mu.Unlock()
			failed := strings.HasPrefix(u.accounts.note, "Could not sign in to Instagram: writing the bridge's config")
			if writes != tc.writes || failed != tc.failed {
				t.Fatalf("%d writes; the page says %q", writes, u.accounts.note)
			}
		})
	}
}

// Sign out asks first; signed out, the account's session ends in kithd, its rooms
// forgotten only when asked, and the rail is read again without it.
func TestSignOutAsksFirst(t *testing.T) {
	k := newLoginKithd()
	u := loginUI(t, k)
	u.mu.Lock()
	u.rail.rows = []domain.RailRow{
		{Key: "tag:work", Label: "work"},
		{Key: "home", Label: "Instagram home", Space: "space!home", Owner: "instagram:home", Rooms: []domain.RoomID{"a", "b", "a"}},
	}
	u.mu.Unlock()
	drawSettings(t, u)
	click := func(btn func(a *accountsView)) {
		u.mu.Lock()
		btn(&u.accounts)
		u.mu.Unlock()
		drawSettings(t, u)
	}
	click(func(a *accountsView) { a.outs[0].Click() })
	k.heard(func() {
		if u.accounts.asking != "space!home" || len(k.signedOut) != 0 {
			t.Fatalf("asking %q, signed out %v", u.accounts.asking, k.signedOut)
		}
	})
	click(func(a *accountsView) { a.keep.Click() })
	click(func(a *accountsView) { a.outs[0].Click() })
	click(func(a *accountsView) { a.forget.Value = true; a.out.Click() })
	settled(t, u, "signed out", func() bool { return u.accounts.note == "Signed out of Instagram home." })
	k.heard(func() {
		if !slices.Equal(k.signedOut, []string{"space!home forget=true"}) {
			t.Fatalf("kithd signed out %v", k.signedOut)
		}
	})
	settled(t, u, "the rail read again", func() bool { return len(u.signedIn()) == 0 })
}
