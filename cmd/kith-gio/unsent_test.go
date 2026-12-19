//go:build gio

package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/app"

	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// A send kithd did not take is kept in its room with why, under the transaction ID it
// went with; sent again it keeps that ID, so it can go out once, and a failure again
// says why again. Each send has its own ID.
func TestAFailedSendIsKeptToSendAgainOnce(t *testing.T) {
	t.Parallel()
	const room domain.RoomID = "matrix:4f1c9e2a7b3d5c60/!r:example.org"
	u := &ui{w: new(app.Window), backend: daemon.NewRemote(filepath.Join(t.TempDir(), "none"))}
	ctx := context.Background()

	u.send(ctx, room, domain.Draft{Body: "see you at 8\nor 9"})
	u.send(ctx, room, domain.Draft{Body: "lunch?"})
	u.sendFile(ctx, room, "/tmp/plan.pdf")
	if len(u.unsent) != 3 {
		t.Fatalf("kept %d failed sends, want 3", len(u.unsent))
	}
	first := u.unsent[0]
	if first.room != room || first.draft.TxnID == "" || first.err == "" || first.what() != "see you at 8" {
		t.Fatalf("kept %+v", first)
	}
	if u.unsent[1].draft.TxnID == first.draft.TxnID || u.unsent[2].draft.TxnID == "" || u.unsent[2].what() != "plan.pdf" {
		t.Errorf("the sends share a transaction ID, or the file has none: %q %q %q",
			first.draft.TxnID, u.unsent[1].draft.TxnID, u.unsent[2].draft.TxnID)
	}

	txn := first.draft.TxnID
	first.err = "stale"
	u.mu.Lock()
	u.sendAgain(ctx, first)
	u.mu.Unlock()
	for deadline := time.Now().Add(10 * time.Second); ; {
		u.mu.Lock()
		busy := first.busy
		u.mu.Unlock()
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sending again never came back")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(u.unsent) != 3 || first.draft.TxnID != txn || first.err == "stale" || !strings.Contains(first.err, "none") {
		t.Errorf("sent again and refused: %d kept, ID %q (was %q), err %q", len(u.unsent), first.draft.TxnID, txn, first.err)
	}
}

// A draft that comes with a transaction ID is sent under it, not a new one.
func TestASendKeepsTheIDItCameWith(t *testing.T) {
	t.Parallel()
	u := &ui{w: new(app.Window), backend: daemon.NewRemote(filepath.Join(t.TempDir(), "none"))}
	u.send(context.Background(), "matrix:4f1c9e2a7b3d5c60/!r:example.org", domain.Draft{Body: "hi", TxnID: "kith-1-a"})
	if len(u.unsent) != 1 || u.unsent[0].draft.TxnID != "kith-1-a" {
		t.Errorf("kept %+v", u.unsent)
	}
}
