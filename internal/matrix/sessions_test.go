package matrix

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/api"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// fakeDevices is a homeserver's /devices and /delete_devices, the latter behind
// password UIA when flows is set.
type fakeDevices struct {
	flows    string // the UIA challenge's flows; empty: no UIA asked
	password string

	mu      sync.Mutex
	renamed map[string]string
	deleted []string
	posts   int
}

func (f *fakeDevices) serve(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_matrix/client/v3/devices", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"devices":[
			{"device_id":"OLD","display_name":"old laptop","last_seen_ip":"10.0.0.2","last_seen_ts":1700000000000},
			{"device_id":"NEVER"},
			{"device_id":"KITH","display_name":"kith","last_seen_ts":1800000000000}]}`)
	})
	mux.HandleFunc("PUT /_matrix/client/v3/devices/{id}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			DisplayName string `json:"display_name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("rename body: %v", err)
		}
		f.mu.Lock()
		f.renamed[r.PathValue("id")] = body.DisplayName
		f.mu.Unlock()
		_, _ = io.WriteString(w, `{}`)
	})
	mux.HandleFunc("POST /_matrix/client/v3/delete_devices", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Devices []string `json:"devices"`
			Auth    *struct {
				Type, Session, Password string
				Identifier              struct{ Type, User string }
			} `json:"auth"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("delete body: %v", err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.posts++
		switch {
		case f.flows != "" && body.Auth == nil:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"session":"S1","flows":`+f.flows+`}`)
			return
		case f.flows != "" && (body.Auth.Session != "S1" || body.Auth.Type != "m.login.password" ||
			body.Auth.Identifier.User != me || body.Auth.Password != f.password):
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"errcode":"M_FORBIDDEN","error":"Invalid password","session":"S1","flows":`+f.flows+`}`)
			return
		}
		f.deleted = append(f.deleted, body.Devices...)
		_, _ = io.WriteString(w, `{}`)
	})
	return httptest.NewServer(mux)
}

func sessionsBackend(t *testing.T, f *fakeDevices) (*InProc, domain.RoomOwner) {
	t.Helper()
	f.renamed = map[string]string{}
	srv := f.serve(t)
	t.Cleanup(srv.Close)
	b := backendWith(t, srv, nil)
	b.client.DeviceID = "KITH"
	return b, domain.AccountRooms(domain.ProtocolMatrix, testAccount)
}

// The homeserver's list, newest seen first, kithd's own marked, a never-seen one last.
func TestMatrixSessionsListsTheAccountsDevices(t *testing.T) {
	t.Parallel()
	b, on := sessionsBackend(t, &fakeDevices{})
	got, err := b.MatrixSessions(context.Background(), on)
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.MatrixSession{
		{ID: "KITH", Name: "kith", LastSeen: time.UnixMilli(1800000000000), Current: true},
		{ID: "OLD", Name: "old laptop", LastSeenIP: "10.0.0.2", LastSeen: time.UnixMilli(1700000000000)},
		{ID: "NEVER"},
	}
	if !slices.EqualFunc(got, want, func(a, c domain.MatrixSession) bool {
		return a.ID == c.ID && a.Name == c.Name && a.LastSeenIP == c.LastSeenIP && a.LastSeen.Equal(c.LastSeen) && a.Current == c.Current
	}) {
		t.Errorf("MatrixSessions = %+v, want %+v", got, want)
	}
}

func TestRenameMatrixSessionSetsItsDisplayName(t *testing.T) {
	t.Parallel()
	f := &fakeDevices{}
	b, on := sessionsBackend(t, f)
	if err := b.RenameMatrixSession(context.Background(), on, "OLD", "lost laptop"); err != nil {
		t.Fatal(err)
	}
	if got := f.renamed["OLD"]; got != "lost laptop" {
		t.Errorf("OLD renamed to %q, want %q", got, "lost laptop")
	}
}

// Signing out answers the homeserver's password challenge in its session, and a
// refused password, kithd's own session or a server without password auth deletes
// nothing.
func TestSignOutMatrixSessions(t *testing.T) {
	t.Parallel()
	const password = "pw"
	passwordFlow := `[{"stages":["m.login.sso"]},{"stages":["m.login.password"]}]`
	for name, tc := range map[string]struct {
		flows     string
		ids       []string
		password  string
		wantErr   error // nil: deleted
		wantPosts int
	}{
		"password challenge answered": {passwordFlow, []string{"OLD", "NEVER"}, password, nil, 2},
		"no challenge asked":          {"", []string{"OLD"}, "", nil, 1},
		"wrong password":              {passwordFlow, []string{"OLD"}, "nope", api.ErrBadPassword, 2},
		"kithd's own session":         {passwordFlow, []string{"OLD", "KITH"}, password, errAny, 0},
		"single sign-on only":         {`[{"stages":["m.login.sso"]}]`, []string{"OLD"}, password, errAny, 1},
		"none named":                  {passwordFlow, nil, password, errAny, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := &fakeDevices{flows: tc.flows, password: password}
			b, on := sessionsBackend(t, f)
			err := b.SignOutMatrixSessions(context.Background(), on, tc.ids, tc.password)
			switch {
			case tc.wantErr == nil:
				if err != nil {
					t.Fatalf("SignOutMatrixSessions = %v, want it done", err)
				}
			case errors.Is(tc.wantErr, errAny):
				if err == nil {
					t.Fatal("SignOutMatrixSessions done, want it refused")
				}
			case !errors.Is(err, tc.wantErr):
				t.Fatalf("SignOutMatrixSessions = %v, want %v", err, tc.wantErr)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.posts != tc.wantPosts {
				t.Errorf("delete_devices asked %d times, want %d", f.posts, tc.wantPosts)
			}
			wantDeleted := []string(nil)
			if tc.wantErr == nil {
				wantDeleted = tc.ids
			}
			if !slices.Equal(f.deleted, wantDeleted) {
				t.Errorf("deleted %v, want %v", f.deleted, wantDeleted)
			}
		})
	}
}

// errAny stands for any error.
var errAny = errors.New("any error")
