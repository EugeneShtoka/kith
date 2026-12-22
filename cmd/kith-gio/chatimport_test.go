//go:build gio

package main

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// importKithd stands in for kithd's chat import: the upload kept, the export offering two
// chats, its names matched to a chat's members, and what an import was asked for kept.
// held, when set, holds each match until closed; failSenders and failApply fail those.
type importKithd struct {
	backendv1connect.UnimplementedBackendServiceHandler
	mu          sync.Mutex
	uploaded    []byte
	zones       []string
	matched     []string
	applied     map[string]string
	appliedTo   string
	held        chan struct{}
	failSenders error
	failApply   error
}

func (k *importKithd) StartUpload(context.Context, *connect.Request[v1.StartUploadRequest]) (*connect.Response[v1.StartUploadResponse], error) {
	return connect.NewResponse(&v1.StartUploadResponse{UploadId: "up-1"}), nil
}

func (k *importKithd) PutUpload(_ context.Context, r *connect.Request[v1.PutUploadRequest]) (*connect.Response[v1.PutUploadResponse], error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.uploaded = append(k.uploaded, r.Msg.GetData()...)
	return connect.NewResponse(&v1.PutUploadResponse{}), nil
}

func (k *importKithd) PreviewChatImport(_ context.Context, r *connect.Request[v1.PreviewChatImportRequest]) (*connect.Response[v1.PreviewChatImportResponse], error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.zones = append(k.zones, r.Msg.GetZone())
	return connect.NewResponse(&v1.PreviewChatImportResponse{Title: "WhatsApp Chat with Ann.txt", Messages: 120, FirstMs: 1, LastMs: 2,
		Rooms: []*v1.ExportRoom{{RoomId: "!ann", Found: 3, Named: true, Adds: 100}, {RoomId: "!family", Adds: 120}}}), nil
}

func member(id, name string) *v1.Member { return &v1.Member{UserId: id, DisplayName: name} }

func (k *importKithd) ChatImportSenders(ctx context.Context, r *connect.Request[v1.ChatImportSendersRequest]) (*connect.Response[v1.ChatImportSendersResponse], error) {
	k.mu.Lock()
	k.matched = append(k.matched, r.Msg.GetRoomId())
	held, fail := k.held, k.failSenders
	k.mu.Unlock()
	if held != nil {
		select {
		case <-held:
		case <-ctx.Done():
		}
	}
	if fail != nil {
		return nil, fail
	}
	ann, bob1, bob2, carol := member("@ann", "Ann"), member("@bob1", "Bob One"), member("@bob2", "Bob Two"), member("@carol", "Carol")
	return connect.NewResponse(&v1.ChatImportSendersResponse{Adds: 100, Members: []*v1.Member{ann, bob1, bob2, carol},
		Senders: []*v1.ExportSender{
			{Name: "Ann", Messages: 70, Chosen: "@ann", Likely: []*v1.Member{ann}},
			{Name: "Bob", Messages: 50, Likely: []*v1.Member{bob1, bob2}},
		}}), nil
}

func (k *importKithd) ApplyChatImport(_ context.Context, r *connect.Request[v1.ApplyChatImportRequest]) (*connect.Response[v1.ApplyChatImportResponse], error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.failApply != nil {
		return nil, k.failApply
	}
	k.applied, k.appliedTo = maps.Clone(r.Msg.GetSenders()), r.Msg.GetRoomId()
	return connect.NewResponse(&v1.ApplyChatImportResponse{Added: 100}), nil
}

// importUI is a window on k with the settings page open, the profile's rooms read, and
// an export read as Choose the export would read it.
func importUI(t *testing.T, k *importKithd) *ui {
	t.Helper()
	u := kithdUI(t, k)
	u.pal = themeOf(config.Config{}, config.Device{})
	u.devicePath = filepath.Join(t.TempDir(), "device.toml")
	export := filepath.Join(t.TempDir(), "chat.txt")
	for path, text := range map[string]string{u.devicePath: "", export: "1/2/24, 10:00 - Ann: hi\n"} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	u.mu.Lock()
	u.rooms = []domain.Room{{ID: "!ann", Name: "Ann"}, {ID: "!family", Name: "Family"}, {ID: "!garden", Name: "Garden club"}}
	u.openSettings()
	u.imports = importView{step: importBusy, gen: 1}
	u.mu.Unlock()
	u.readExport(t.Context(), 1, export)
	if u.imports.step != importChat {
		t.Fatal(u.imports.note)
	}
	drawSettings(t, u)
	return u
}

// clickImport clicks what btn picks and draws the page around it.
func clickImport(t *testing.T, u *ui, btn func(v *importView)) {
	t.Helper()
	u.mu.Lock()
	btn(&u.imports)
	u.mu.Unlock()
	drawSettings(t, u)
}

// typeImport types text into the field pick picks and draws the page.
func typeImport(t *testing.T, u *ui, text string, pick func(v *importView) interface{ SetText(string) }) {
	t.Helper()
	u.mu.Lock()
	pick(&u.imports).SetText(text)
	u.mu.Unlock()
	drawSettings(t, u)
}

// A chat is imported a step at a time: the export uploaded and read in this machine's
// zone, a chat kithd offers chosen, each name taken as kithd matched it unless another
// is picked (a likely member, one a filter finds, or as written), then kithd imports it
// into that chat with those names, and the page says so.
func TestAChatIsImportedAStepAtATime(t *testing.T) {
	k := &importKithd{}
	u := importUI(t, k)
	k.mu.Lock()
	uploaded, zones := string(k.uploaded), slices.Clone(k.zones)
	k.mu.Unlock()
	if !strings.Contains(uploaded, "Ann: hi") || !slices.Equal(zones, []string{localZone()}) {
		t.Fatalf("kithd got %q in zones %v", uploaded, zones)
	}
	clickImport(t, u, func(v *importView) { v.here[0].Click() })
	settled(t, u, "who wrote it", func() bool { return u.imports.step == importSenders })
	drawSettings(t, u)
	if got := u.imports.who; !maps.Equal(got, map[string]string{"Ann": "@ann"}) {
		t.Fatalf("taken as %v before any pick", got)
	}
	clickImport(t, u, func(v *importView) { v.as[1][1].Click() }) // Bob: Bob Two
	typeImport(t, u, "car", func(v *importView) interface{ SetText(string) } { return &v.others[0] })
	clickImport(t, u, func(v *importView) { v.as[0][1].Click() }) // Ann: Carol, whom the filter found
	clickImport(t, u, func(v *importView) { v.apply.Click() })
	settled(t, u, "imported", func() bool { return u.imports.step == importIdle })
	k.mu.Lock()
	defer k.mu.Unlock()
	if want := map[string]string{"Ann": "@carol", "Bob": "@bob2"}; !maps.Equal(k.applied, want) || k.appliedTo != "!ann" {
		t.Fatalf("kithd imported into %s as %v", k.appliedTo, k.applied)
	}
	if u.imports.note != "Imported 100 messages into Ann." {
		t.Fatalf("the page says %q", u.imports.note)
	}
}

// A chat kithd does not offer is found by its name and chosen; a name picked as written
// is sent as no one's.
func TestAChatIsImportedSomewhereElse(t *testing.T) {
	k := &importKithd{}
	u := importUI(t, k)
	typeImport(t, u, "gar", func(v *importView) interface{ SetText(string) } { return &v.filter })
	if len(u.imports.there) != 1 {
		t.Fatalf("the filter lists %d chats", len(u.imports.there))
	}
	clickImport(t, u, func(v *importView) { v.there[0].Click() })
	settled(t, u, "who wrote it", func() bool { return u.imports.step == importSenders })
	drawSettings(t, u)
	clickImport(t, u, func(v *importView) { v.as[0][1].Click() }) // Ann: as written
	clickImport(t, u, func(v *importView) { v.apply.Click() })
	settled(t, u, "imported", func() bool { return u.imports.step == importIdle })
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.appliedTo != "!garden" || len(k.applied) != 0 {
		t.Fatalf("kithd imported into %s as %v", k.appliedTo, k.applied)
	}
}

// A step that fails goes back to the one before, saying why; Back from who wrote it
// forgets the names picked.
func TestAFailedImportStepGoesBack(t *testing.T) {
	k := &importKithd{failSenders: connect.NewError(connect.CodeInternal, errors.New("the room is gone"))}
	u := importUI(t, k)
	clickImport(t, u, func(v *importView) { v.here[0].Click() })
	settled(t, u, "back at the chat", func() bool { return u.imports.step == importChat && u.imports.note != "" })
	if !strings.HasPrefix(u.imports.note, "Could not match who wrote it: ") {
		t.Fatalf("the page says %q", u.imports.note)
	}
	k.mu.Lock()
	k.failSenders, k.failApply = nil, connect.NewError(connect.CodeInternal, errors.New("the disk is full"))
	k.mu.Unlock()
	clickImport(t, u, func(v *importView) { v.here[1].Click() })
	settled(t, u, "who wrote it", func() bool { return u.imports.step == importSenders })
	drawSettings(t, u)
	clickImport(t, u, func(v *importView) { v.apply.Click() })
	settled(t, u, "back at who wrote it", func() bool { return u.imports.step == importSenders && u.imports.note != "" })
	if !strings.HasPrefix(u.imports.note, "Could not import the chat: ") {
		t.Fatalf("the page says %q", u.imports.note)
	}
	clickImport(t, u, func(v *importView) { v.back.Click() })
	if u.imports.step != importChat || len(u.imports.who) != 0 {
		t.Fatalf("Back left step %d, names %v", u.imports.step, u.imports.who)
	}
}

// An import canceled while kithd matches its names stays canceled: the late answer is
// dropped.
func TestACanceledImportStaysCanceled(t *testing.T) {
	k := &importKithd{held: make(chan struct{})}
	u := importUI(t, k)
	clickImport(t, u, func(v *importView) { v.here[0].Click() })
	settled(t, u, "matching", func() bool {
		k.mu.Lock()
		defer k.mu.Unlock()
		return len(k.matched) == 1
	})
	clickImport(t, u, func(v *importView) { v.cancel.Click() })
	close(k.held)
	stays(t, u, "canceled", func() bool { return u.imports.step == importIdle && u.imports.note == "" })
}
