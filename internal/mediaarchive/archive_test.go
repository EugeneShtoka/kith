package mediaarchive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// cache is the cache's half over a list the test changes.
type cache struct {
	mu   sync.Mutex
	refs []domain.AttachmentRef
}

func (c *cache) Attachments(_ context.Context, room domain.RoomID, _ time.Time) ([]domain.AttachmentRef, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []domain.AttachmentRef
	for _, r := range c.refs {
		if room == "" || r.Room == room {
			out = append(out, r)
		}
	}
	return out, nil
}

func (c *cache) Attachment(_ context.Context, room domain.RoomID, event domain.EventID) (domain.AttachmentRef, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range c.refs {
		if r.Room == room && r.Event == event {
			return r, true, nil
		}
	}
	return domain.AttachmentRef{}, false, nil
}

// set replaces event's ref (an edit, a deletion: ok false).
func (c *cache) set(event domain.EventID, ref domain.AttachmentRef, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refs = slices.DeleteFunc(c.refs, func(r domain.AttachmentRef) bool { return r.Event == event })
	if ok {
		c.refs = append(c.refs, ref)
	}
}

// network serves each attachment as its event and revision, counting downloads.
type network struct {
	mu      sync.Mutex
	fetched map[domain.EventID]int
	cache   *cache
	during  func(event domain.EventID) // runs mid-download
	fail    bool
	gone    map[domain.EventID]bool   // what the network no longer has
	body    map[domain.EventID]string // bytes served instead (the same video in many messages)
}

func (n *network) fetch(_ context.Context, room domain.RoomID, event domain.EventID) ([]byte, error) {
	n.mu.Lock()
	n.fetched[event]++
	fail, during, gone := n.fail, n.during, n.gone[event]
	body, alike := n.body[event]
	n.mu.Unlock()
	if gone {
		return nil, fmt.Errorf("410 Gone: %w", domain.ErrMediaGone)
	}
	if fail {
		return nil, errors.New("offline")
	}
	ref, _, _ := n.cache.Attachment(context.Background(), room, event)
	if during != nil {
		during(event)
	}
	if alike {
		return []byte(body), nil
	}
	return []byte("bytes of " + string(event) + "@" + string(ref.Revision)), nil
}

func (n *network) count(event domain.EventID) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.fetched[event]
}

const (
	kept    domain.RoomID = "whatsapp:me/kept"
	skipped domain.RoomID = "whatsapp:me/skipped"
)

func never(domain.RoomID) bool  { return false }
func always(domain.RoomID) bool { return true }

// sealer is a sealer under a cache key made of seed.
func sealer(t *testing.T, seed string) *Sealer {
	t.Helper()
	sum := sha256.Sum256([]byte(seed))
	s, err := NewSealer(sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func ref(room domain.RoomID, event, revision domain.EventID) domain.AttachmentRef {
	return domain.AttachmentRef{Room: room, Event: event, Revision: revision, Name: "photo.jpg", Mime: "image/jpeg"}
}

// fixture is an archive in a fresh folder keeping kept's attachments, and what it warned.
func fixture(t *testing.T, refs ...domain.AttachmentRef) (*Archive, *cache, *network, *[]string) {
	t.Helper()
	c := &cache{refs: refs}
	n := &network{fetched: map[domain.EventID]int{}, cache: c}
	a := New(filepath.Join(t.TempDir(), "media"), c, n.fetch, sealer(t, "this machine"), slog.New(slog.DiscardHandler))
	var warned []string
	a.Use(func(r domain.RoomID) bool { return r == kept }, never, never, func() int64 { return -1 }, func(body string) { warned = append(warned, body) })
	if err := a.open(); err != nil {
		t.Fatal(err)
	}
	return a, c, n, &warned
}

// files is the archive folder's copies: its names but the dot files, its own lists.
func files(t *testing.T, a *Archive) []string {
	t.Helper()
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	return out
}

// At start the worker keeps every attachment already cached in a kept room, once.
func TestRunKeepsWhatIsAlreadyCached(t *testing.T) {
	t.Parallel()
	a, _, n, _ := fixture(t, ref(kept, "$1", ""), ref(skipped, "$2", ""))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for !a.has(ref(kept, "$1", "")) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if !a.has(ref(kept, "$1", "")) {
		t.Fatal("the cached attachment was not archived")
	}
	if n.count("$2") != 0 || a.has(ref(skipped, "$2", "")) {
		t.Error("a room whose attachments are not kept was archived")
	}
	a.keepSince(context.Background(), "", time.Time{})
	if n.count("$1") != 1 {
		t.Errorf("downloaded %d times, want once", n.count("$1"))
	}
}

// An attachment its network no longer has is asked for once, never again, a start
// between; one that failed otherwise is asked for again, as is one an edit replaced, and
// one the user opens.
func TestWhatItsNetworkNoLongerHasIsAskedForOnce(t *testing.T) {
	t.Parallel()
	a, c, n, _ := fixture(t, ref(kept, "$1", ""), ref(kept, "$2", ""), ref(kept, "$3", ""))
	ctx := context.Background()
	n.gone = map[domain.EventID]bool{"$1": true, "$3": true}
	n.fail = true
	a.keepSince(ctx, "", time.Time{})
	if err := a.open(); err != nil { // the next start
		t.Fatal(err)
	}
	n.fail = false
	a.keepSince(ctx, "", time.Time{})
	if n.count("$1") != 1 || n.count("$3") != 1 {
		t.Errorf("gone attachments asked for %d and %d times, want once", n.count("$1"), n.count("$3"))
	}
	if n.count("$2") != 2 || !a.has(ref(kept, "$2", "")) {
		t.Errorf("one that failed while offline: asked %d times, kept %v", n.count("$2"), a.has(ref(kept, "$2", "")))
	}

	n.gone = map[domain.EventID]bool{}
	c.set("$1", ref(kept, "$1", "$edit"), true)
	a.keepSince(ctx, "", time.Time{})
	if !a.has(ref(kept, "$1", "$edit")) {
		t.Error("an attachment an edit replaced was not asked for")
	}
	if n.count("$3") != 1 {
		t.Errorf("a gone attachment asked for %d times by a pass, want once", n.count("$3"))
	}
	if _, err := a.Load(ctx, kept, "$3"); err != nil || !a.has(ref(kept, "$3", "")) {
		t.Errorf("one the user opens is asked for and kept: %v", err)
	}
}

// Load serves the copy without the network, so an attachment the network removed (or
// one whose room stopped being archived) still opens; one not archived is fetched and
// kept.
func TestLoadServesTheCopyFirst(t *testing.T) {
	t.Parallel()
	a, _, n, _ := fixture(t, ref(kept, "$1", ""), ref(skipped, "$2", ""))
	ctx := context.Background()
	first, err := a.Load(ctx, kept, "$1")
	if err != nil || n.count("$1") != 1 || !a.has(ref(kept, "$1", "")) {
		t.Fatalf("first Load = %q, %v; fetched %d, kept %v", first, err, n.count("$1"), a.has(ref(kept, "$1", "")))
	}
	if _, skipErr := a.Load(ctx, skipped, "$2"); skipErr != nil || a.has(ref(skipped, "$2", "")) {
		t.Errorf("Load in a room whose attachments are not kept: %v, archived %v", skipErr, a.has(ref(skipped, "$2", "")))
	}
	n.fail = true
	a.Use(never, never, never, func() int64 { return -1 }, func(string) {})
	again, err := a.Load(ctx, kept, "$1")
	if err != nil || !bytes.Equal(again, first) || n.count("$1") != 1 {
		t.Errorf("Load from the archive = %q, %v; fetched %d", again, err, n.count("$1"))
	}
	if _, err := a.Load(ctx, skipped, "$2"); err == nil {
		t.Error("an attachment never archived loaded with the network down")
	}
}

// A message that changes while its attachment downloads (an edit replacing it, a
// deletion, a timer) is not kept under what it was; the next pass keeps the new one,
// if it is to be kept.
func TestAChangeDuringTheDownloadIsNotKept(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(c *cache){
		"edited":  func(c *cache) { c.set("$1", ref(kept, "$1", "$edit"), true) },
		"deleted": func(c *cache) { c.set("$1", domain.AttachmentRef{}, false) },
		"timed": func(c *cache) {
			timed := ref(kept, "$1", "")
			timed.Timed = true
			c.set("$1", timed, true)
		},
	} {
		a, c, n, _ := fixture(t, ref(kept, "$1", ""))
		n.during = func(domain.EventID) { change(c); n.during = nil }
		a.keepSince(context.Background(), "", time.Time{})
		if got := files(t, a); len(got) != 0 {
			t.Errorf("%s: kept %v", name, got)
		}
		a.keepSince(context.Background(), "", time.Time{})
		now, ok, _ := c.Attachment(context.Background(), kept, "$1")
		want := ok && a.keeps(now)
		if want != a.has(now) || len(files(t, a)) != map[bool]int{true: 1, false: 0}[want] {
			t.Errorf("%s: next pass kept %v, want the message as it is now", name, files(t, a))
		}
	}
}

// A disappearing message's attachment is kept only where archive_disappearing says so,
// by the worker and by a request alike, and only where its room's are kept at all;
// turned on, the next pass keeps those still cached.
func TestADisappearingMessagesAttachmentIsKeptOnlyWhereAsked(t *testing.T) {
	t.Parallel()
	timed := func(room domain.RoomID, event domain.EventID) domain.AttachmentRef {
		r := ref(room, event, "")
		r.Timed = true
		return r
	}
	a, _, _, _ := fixture(t, ref(kept, "$plain", ""), timed(kept, "$timed"), timed(skipped, "$elsewhere"))
	ctx := context.Background()
	a.keepSince(ctx, "", time.Time{})
	if _, err := a.Load(ctx, kept, "$timed"); err != nil {
		t.Fatal(err)
	}
	if !a.has(ref(kept, "$plain", "")) || a.has(timed(kept, "$timed")) {
		t.Errorf("archive_disappearing off: kept %v, want only $plain", files(t, a))
	}
	a.Use(func(r domain.RoomID) bool { return r == kept }, never, always, func() int64 { return -1 }, func(string) {})
	a.keepSince(ctx, "", time.Time{})
	if !a.has(timed(kept, "$timed")) || a.has(timed(skipped, "$elsewhere")) {
		t.Errorf("archive_disappearing on: kept %v, want $plain and $timed", files(t, a))
	}
}

// A deleted (or disappeared) message whose attachment the cache keeps opens from its
// copy with the network gone; one never archived is fetched but not archived after.
func TestADeletedMessagesCopyStillOpens(t *testing.T) {
	t.Parallel()
	a, c, n, _ := fixture(t, ref(kept, "$1", ""), ref(kept, "$2", ""))
	ctx := context.Background()
	if _, err := a.Load(ctx, kept, "$1"); err != nil {
		t.Fatal(err)
	}
	for _, e := range []domain.EventID{"$1", "$2"} {
		deleted := ref(kept, e, "")
		deleted.Deleted = true
		c.set(e, deleted, true)
	}
	if _, err := a.Load(ctx, kept, "$2"); err != nil || a.has(ref(kept, "$2", "")) {
		t.Errorf("a deleted message's attachment fetched: %v, archived %v", err, a.has(ref(kept, "$2", "")))
	}
	n.fail = true
	if data, err := a.Load(ctx, kept, "$1"); err != nil || n.count("$1") != 1 {
		t.Errorf("a deleted message's copy = %q, %v; fetched %d", data, err, n.count("$1"))
	}
}

// A request and the worker keeping the same attachments at once leave each file once,
// whole, counted once, and nothing half written.
func TestConcurrentKeepsCountEachFileOnce(t *testing.T) {
	t.Parallel()
	var refs []domain.AttachmentRef
	for _, e := range []domain.EventID{"$1", "$2", "$3", "$4"} {
		refs = append(refs, ref(kept, e, ""))
	}
	a, _, _, _ := fixture(t, refs...)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { a.keepSince(context.Background(), "", time.Time{}) })
		wg.Go(func() {
			for _, r := range refs {
				if _, err := a.Load(context.Background(), r.Room, r.Event); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	var size int64
	for _, name := range files(t, a) {
		info, err := os.Stat(filepath.Join(a.dir, name))
		if err != nil {
			t.Fatal(err)
		}
		size += info.Size()
	}
	if got := files(t, a); len(got) != len(refs) {
		t.Errorf("files = %v, want one per attachment", got)
	}
	if a.used != size {
		t.Errorf("counted %d bytes, the folder holds %d", a.used, size)
	}
}

// Past the limit it warns once, deleting nothing; a limit raised above it re-arms the
// warning, and at start a folder already past it warns.
func TestPastTheLimitItWarnsOnceAndDeletesNothing(t *testing.T) {
	t.Parallel()
	a, _, _, warned := fixture(t, ref(kept, "$1", ""), ref(kept, "$2", ""), ref(kept, "$3", ""))
	limit := int64(30)
	a.Use(always, never, never, func() int64 { return limit }, func(body string) { *warned = append(*warned, body) })
	a.keepSince(context.Background(), "", time.Time{})
	if len(*warned) != 1 || len(files(t, a)) != 3 {
		t.Fatalf("warned %q with %v kept, want one warning and every file", *warned, files(t, a))
	}
	limit = 1 << 20
	a.checkSize()
	limit = 30
	a.checkSize()
	if len(*warned) != 2 {
		t.Errorf("after the limit was raised and lowered: warned %d times, want 2", len(*warned))
	}
	restarted := New(a.dir, &cache{}, nil, nil, a.log)
	restarted.Use(always, never, never, func() int64 { return limit }, func(body string) { *warned = append(*warned, body) })
	if err := restarted.open(); err != nil || len(*warned) != 3 {
		t.Errorf("a start past the limit warned %d times (%v), want 3", len(*warned), err)
	}
}

// A file a crash left half written is removed at the next start, and not counted.
func TestAStartRemovesWhatACrashLeft(t *testing.T) {
	t.Parallel()
	a, _, _, _ := fixture(t)
	if err := os.WriteFile(filepath.Join(a.dir, ".tmp-123"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.open(); err != nil {
		t.Fatal(err)
	}
	if got := files(t, a); len(got) != 0 || a.used != 0 {
		t.Errorf("after a start: %v, %d bytes counted", got, a.used)
	}
}

// usedMatches fails unless the count of bytes is what the folder holds, a file under
// several names once.
func usedMatches(t *testing.T, a *Archive) {
	t.Helper()
	var size int64
	var seen []os.FileInfo
	for _, name := range files(t, a) {
		info, err := os.Stat(filepath.Join(a.dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(seen, func(o os.FileInfo) bool { return os.SameFile(o, info) }) {
			seen = append(seen, info)
			size += info.Size()
		}
	}
	if a.used != size {
		t.Errorf("counted %d bytes, the folder holds %d", a.used, size)
	}
}

// A room whose copies are to be encrypted keeps no plain copy: the file holds none of
// the bytes as they are, and opens again only through the archive, the network down.
func TestASealedRoomKeepsNoPlainCopy(t *testing.T) {
	t.Parallel()
	a, _, n, _ := fixture(t, ref(kept, "$1", ""))
	a.Use(always, always, never, func() int64 { return -1 }, func(string) {})
	a.keepSince(context.Background(), "", time.Time{})
	got := files(t, a)
	if len(got) != 1 || filepath.Ext(got[0]) != SealedExt {
		t.Fatalf("files = %v, want one sealed copy", got)
	}
	body, err := os.ReadFile(filepath.Join(a.dir, got[0])) // #nosec G304 -- the test's own file
	if err != nil || bytes.Contains(body, []byte("bytes of $1")) {
		t.Fatalf("the sealed copy holds the plain bytes (%v)", err)
	}
	n.fail = true
	if data, err := a.Load(context.Background(), kept, "$1"); err != nil || string(data) != "bytes of $1@" {
		t.Errorf("Load = %q, %v; want the bytes, from the archive", data, err)
	}
	usedMatches(t, a)
}

// Encryption turned on seals the copies already there, in their place, downloading
// nothing again; turned off, sealed copies stay sealed and still open.
func TestTurningEncryptionOnSealsWhatIsThere(t *testing.T) {
	t.Parallel()
	a, _, n, _ := fixture(t, ref(kept, "$1", ""), ref(kept, "$2", ""))
	a.keepSince(context.Background(), "", time.Time{})
	a.Use(always, always, never, func() int64 { return -1 }, func(string) {})
	a.keepSince(context.Background(), "", time.Time{})
	for _, name := range files(t, a) {
		if filepath.Ext(name) != SealedExt {
			t.Errorf("%s left plain", name)
		}
	}
	if len(files(t, a)) != 2 || n.count("$1") != 1 {
		t.Errorf("files %v, $1 downloaded %d times; want both sealed, downloaded once", files(t, a), n.count("$1"))
	}
	usedMatches(t, a)
	a.Use(always, never, never, func() int64 { return -1 }, func(string) {})
	a.keepSince(context.Background(), "", time.Time{})
	n.fail = true
	if data, err := a.Load(context.Background(), kept, "$2"); err != nil || string(data) != "bytes of $2@" {
		t.Errorf("Load after turning it off = %q, %v", data, err)
	}
}

// A sealed copy opens only as itself, under this machine's key: one copied over
// another's name, or sealed under another key, is not served; the network is asked.
func TestASealedCopyOpensOnlyAsItself(t *testing.T) {
	t.Parallel()
	a, _, n, _ := fixture(t, ref(kept, "$1", ""), ref(kept, "$2", ""))
	a.Use(always, always, never, func() int64 { return -1 }, func(string) {})
	a.keepSince(context.Background(), "", time.Time{})
	one, two := a.sealedPath(ref(kept, "$1", "")), a.sealedPath(ref(kept, "$2", ""))
	body, err := os.ReadFile(one) // #nosec G304 -- the test's own file
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(two, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := a.Load(context.Background(), kept, "$2"); err != nil || string(data) != "bytes of $2@" || n.count("$2") != 2 {
		t.Errorf("Load of a copy passed off as $2 = %q, %v, downloads %d; want $2's own, downloaded", data, err, n.count("$2"))
	}
	other := New(a.dir, a.cache, n.fetch, sealer(t, "another machine"), a.log)
	other.Use(always, always, never, func() int64 { return -1 }, func(string) {})
	if data, err := other.Load(context.Background(), kept, "$1"); err != nil || n.count("$1") != 2 || string(data) != "bytes of $1@" {
		t.Errorf("another key's Load = %q, %v, downloads %d; want it downloaded", data, err, n.count("$1"))
	}
}

// Requests and the worker sealing the copies already there, all at once, leave each
// copy once (plain or sealed, never both), whole, counted once.
func TestConcurrentSealingCountsEachCopyOnce(t *testing.T) {
	t.Parallel()
	var refs []domain.AttachmentRef
	for _, e := range []domain.EventID{"$1", "$2", "$3", "$4", "$5", "$6"} {
		refs = append(refs, ref(kept, e, ""))
	}
	a, _, _, _ := fixture(t, refs...)
	a.keepSince(context.Background(), "", time.Time{}) // plain first
	a.Use(func(r domain.RoomID) bool { return r == kept }, always, never, func() int64 { return -1 }, func(string) {})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { a.keepSince(context.Background(), "", time.Time{}) })
		wg.Go(func() {
			for _, r := range refs {
				if data, err := a.Load(context.Background(), r.Room, r.Event); err != nil || string(data) != "bytes of "+string(r.Event)+"@" {
					t.Errorf("Load %s = %q, %v", r.Event, data, err)
				}
			}
		})
	}
	wg.Wait()
	got := files(t, a)
	if len(got) != len(refs) {
		t.Errorf("files = %v, want one per attachment", got)
	}
	for _, name := range got {
		if filepath.Ext(name) != SealedExt {
			t.Errorf("%s left plain", name)
		}
	}
	usedMatches(t, a)
}

// sharing is a fixture whose kept room's $1…$n all carry one video, and $other bytes
// of its own.
func sharing(t *testing.T, n int) (*Archive, *cache, *network, []domain.AttachmentRef) {
	t.Helper()
	var refs []domain.AttachmentRef
	body := map[domain.EventID]string{}
	for i := 1; i <= n; i++ {
		e := domain.EventID(fmt.Sprintf("$%d", i))
		refs = append(refs, ref(kept, e, ""))
		body[e] = "the reposted video"
	}
	refs = append(refs, ref(kept, "$other", ""))
	a, c, net, _ := fixture(t, refs...)
	net.body = body
	return a, c, net, refs
}

// sameFile is whether one's and two's copies are one file.
func sameFile(t *testing.T, a *Archive, one, two domain.AttachmentRef) bool {
	t.Helper()
	x, err := os.Stat(a.path(one))
	if err != nil {
		t.Fatal(err)
	}
	y, err := os.Stat(a.path(two))
	if err != nil {
		t.Fatal(err)
	}
	return os.SameFile(x, y)
}

// opens fails unless ref's copy opens, the network down, as want.
func opens(t *testing.T, a *Archive, n *network, r domain.AttachmentRef, want string) {
	t.Helper()
	n.mu.Lock()
	n.fail = true
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		n.fail = false
		n.mu.Unlock()
	}()
	if data, err := a.Load(context.Background(), r.Room, r.Event); err != nil || string(data) != want {
		t.Errorf("Load %s = %q, %v; want %q from the archive", r.Event, data, err, want)
	}
}

// The same bytes in many messages are one file, each message's name linked to it,
// counted once, before and after a start; a copy kept after the start links too.
func TestTheSameBytesAreKeptOnce(t *testing.T) {
	t.Parallel()
	a, c, n, refs := sharing(t, 4)
	a.keepSince(context.Background(), "", time.Time{})
	if got := files(t, a); len(got) != len(refs) {
		t.Fatalf("files = %v, want a name per attachment", got)
	}
	for _, r := range refs[1:4] {
		if !sameFile(t, a, refs[0], r) {
			t.Errorf("%s is a copy of its own, want a link to $1's", r.Event)
		}
	}
	if sameFile(t, a, refs[0], refs[4]) {
		t.Error("other bytes share the video's file")
	}
	usedMatches(t, a)
	if err := a.open(); err != nil { // the next start
		t.Fatal(err)
	}
	usedMatches(t, a)
	late := ref(kept, "$late", "")
	c.set(late.Event, late, true)
	n.body[late.Event] = "the reposted video"
	a.keepSince(context.Background(), "", time.Time{})
	if !sameFile(t, a, refs[0], late) {
		t.Error("a copy kept after a start is a file of its own")
	}
	usedMatches(t, a)
	for _, r := range append(refs[:4:4], late) {
		opens(t, a, n, r, "the reposted video")
	}
}

// A shared copy that is gone (removed by hand, or sealed with its room) is not linked
// to: the next copy of its bytes is written whole and shared from then on; the names
// still linked to the old file keep opening.
func TestASharedCopyThatIsGoneIsNotLinkedTo(t *testing.T) {
	t.Parallel()
	for _, gone := range []string{"removed", "sealed", "removed, then a start"} {
		t.Run(gone, func(t *testing.T) {
			t.Parallel()
			a, c, n, refs := sharing(t, 2)
			sealedRoom := domain.RoomID("whatsapp:me/sealed")
			first := ref(sealedRoom, "$first", "")
			c.set(first.Event, first, true)
			n.body[first.Event] = "the reposted video"
			a.Use(func(domain.RoomID) bool { return true }, never, never, func() int64 { return -1 }, func(string) {})
			if err := a.keep(context.Background(), first, []byte("the reposted video")); err != nil {
				t.Fatal(err)
			}
			a.keepSince(context.Background(), kept, time.Time{}) // $1, $2 link to $first
			switch gone {
			case "sealed":
				a.Use(func(domain.RoomID) bool { return true }, func(r domain.RoomID) bool { return r == sealedRoom }, never, func() int64 { return -1 }, func(string) {})
				a.keepSince(context.Background(), sealedRoom, time.Time{})
			default:
				if err := os.Remove(a.path(first)); err != nil {
					t.Fatal(err)
				}
				if gone != "removed" {
					if err := a.open(); err != nil {
						t.Fatal(err)
					}
				}
			}
			if exists(a.path(first)) {
				t.Fatal("the first copy is still there")
			}
			next, after := ref(kept, "$next", ""), ref(kept, "$after", "")
			for _, r := range []domain.AttachmentRef{next, after} {
				c.set(r.Event, r, true)
				n.body[r.Event] = "the reposted video"
			}
			a.keepSince(context.Background(), kept, time.Time{})
			if !exists(a.path(next)) || !sameFile(t, a, next, after) {
				t.Error("the next copies are not one file")
			}
			for _, r := range []domain.AttachmentRef{refs[0], refs[1], next, after} {
				opens(t, a, n, r, "the reposted video")
			}
			usedMatches(t, a)
		})
	}
}

// The content list is only a hint: a line a crash cut short, or one naming a file
// whose bytes are no longer those, links nothing; the copy is written whole.
func TestTheContentListIsOnlyAHint(t *testing.T) {
	t.Parallel()
	for _, damage := range []string{"cut", "replaced", "foreign"} {
		t.Run(damage, func(t *testing.T) {
			t.Parallel()
			a, c, n, refs := sharing(t, 1)
			a.keepSince(context.Background(), "", time.Time{})
			list := filepath.Join(a.dir, contentList)
			switch damage {
			case "cut":
				body, err := os.ReadFile(list) // #nosec G304 -- the test's own file
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(list, body[:20], 0o600); err != nil {
					t.Fatal(err)
				}
			case "replaced":
				if err := os.WriteFile(a.path(refs[0]), []byte("someone else's bytes, longer"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "foreign":
				sum := sha256.Sum256([]byte("the reposted video"))
				line := fmt.Sprintf("%x ../../outside.jpg\n", sum)
				if err := os.WriteFile(list, []byte(line), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(a.dir, "..", "..", "outside.jpg"), []byte("the reposted video"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := a.open(); err != nil {
				t.Fatal(err)
			}
			again := ref(kept, "$again", "")
			c.set(again.Event, again, true)
			n.body[again.Event] = "the reposted video"
			a.keepSince(context.Background(), "", time.Time{})
			if damage != "cut" && sameFile(t, a, refs[0], again) {
				t.Error("linked to a file whose bytes are not the video's")
			}
			opens(t, a, n, again, "the reposted video")
			usedMatches(t, a)
		})
	}
}

// Requests and the worker keeping copies of one video and of their own bytes, all at
// once, leave a name per attachment opening as its own bytes, counted as the folder
// holds them.
func TestConcurrentKeepsOfTheSameBytes(t *testing.T) {
	t.Parallel()
	a, _, n, refs := sharing(t, 6)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { a.keepSince(context.Background(), "", time.Time{}) })
		wg.Go(func() {
			for _, r := range refs {
				if _, err := a.Load(context.Background(), r.Room, r.Event); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if got := files(t, a); len(got) != len(refs) {
		t.Errorf("files = %v, want a name per attachment", got)
	}
	usedMatches(t, a)
	for _, r := range refs[:6] {
		opens(t, a, n, r, "the reposted video")
	}
	opens(t, a, n, refs[6], "bytes of $other@")
}

// old writes each of refs' copies as a file of its own with body, as kept before copies
// of the same bytes were shared, and starts the archive again.
func old(t *testing.T, a *Archive, body string, refs ...domain.AttachmentRef) {
	t.Helper()
	for _, r := range refs {
		if err := os.WriteFile(a.path(r), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.open(); err != nil {
		t.Fatal(err)
	}
}

// Copies kept before sharing are folded at start into one file per content, counted
// once, and listed: a copy kept afterwards links to them, and the next start keeps it so.
func TestCopiesKeptBeforeSharingAreFolded(t *testing.T) {
	t.Parallel()
	a, c, n, refs := sharing(t, 4)
	old(t, a, "the reposted video", refs[:4]...)
	old(t, a, "a different video!", refs[4]) // as long as the video
	a.fold(context.Background())
	for _, r := range refs[1:4] {
		if !sameFile(t, a, refs[0], r) {
			t.Errorf("%s is still a copy of its own", r.Event)
		}
	}
	if sameFile(t, a, refs[0], refs[4]) {
		t.Error("other bytes of the same size share the video's file")
	}
	usedMatches(t, a)
	late := ref(kept, "$late", "")
	c.set(late.Event, late, true)
	n.body[late.Event] = "the reposted video"
	a.keepSince(context.Background(), "", time.Time{})
	if !sameFile(t, a, refs[0], late) {
		t.Error("a copy kept after the fold is a file of its own")
	}
	if err := a.open(); err != nil { // the next start
		t.Fatal(err)
	}
	a.fold(context.Background())
	usedMatches(t, a)
	for _, r := range append(refs[:4:4], late) {
		opens(t, a, n, r, "the reposted video")
	}
	opens(t, a, n, refs[4], "a different video!")
}

// A sealed copy is bound to its own name and stays a file of its own, whatever it holds.
func TestAFoldLeavesSealedCopies(t *testing.T) {
	t.Parallel()
	a, _, _, refs := sharing(t, 1)
	sealed := a.sealedPath(refs[1])
	if err := os.WriteFile(sealed, []byte("the reposted video"), 0o600); err != nil {
		t.Fatal(err)
	}
	old(t, a, "the reposted video", refs[0])
	a.fold(context.Background())
	x, err := os.Stat(a.path(refs[0]))
	if err != nil {
		t.Fatal(err)
	}
	y, err := os.Stat(sealed)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(x, y) {
		t.Error("a sealed copy was folded into a plain one")
	}
	usedMatches(t, a)
}

// A listed copy removed by hand folds nothing into a missing file: the first old copy
// of its content is listed in its place and the rest link to it.
func TestAFoldPastAListedCopyThatIsGone(t *testing.T) {
	t.Parallel()
	a, _, n, refs := sharing(t, 4)
	old(t, a, "the reposted video", refs[:4]...)
	if err := os.Remove(a.path(refs[0])); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("the reposted video"))
	line := hex.EncodeToString(sum[:]) + " " + filepath.Base(a.path(refs[0])) + "\n"
	if err := os.WriteFile(filepath.Join(a.dir, contentList), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.open(); err != nil {
		t.Fatal(err)
	}
	a.fold(context.Background())
	for _, r := range refs[2:4] {
		if !sameFile(t, a, refs[1], r) {
			t.Errorf("%s is still a copy of its own", r.Event)
		}
	}
	usedMatches(t, a)
	for _, r := range refs[1:4] {
		opens(t, a, n, r, "the reposted video")
	}
}

// A fold while requests keep the same bytes counts each file once and loses no copy;
// what the race left two files is one after the next start.
func TestAFoldDuringKeepsOfTheSameBytes(t *testing.T) {
	t.Parallel()
	a, _, n, refs := sharing(t, 6)
	old(t, a, "the reposted video", refs[:3]...)
	var wg sync.WaitGroup
	wg.Go(func() { a.fold(context.Background()) })
	for range 3 {
		wg.Go(func() {
			for _, r := range refs {
				if _, err := a.Load(context.Background(), r.Room, r.Event); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	usedMatches(t, a)
	if err := a.open(); err != nil { // the next start
		t.Fatal(err)
	}
	a.fold(context.Background())
	for _, r := range refs[1:6] {
		if !sameFile(t, a, refs[0], r) {
			t.Errorf("%s is still a copy of its own after the next start", r.Event)
		}
	}
	usedMatches(t, a)
	for _, r := range refs[:6] {
		opens(t, a, n, r, "the reposted video")
	}
	opens(t, a, n, refs[6], "bytes of $other@")
}

// Names already one file among themselves but unlisted (a restore puts the links back,
// not the list) fold into the listed copy, the space counted freed once.
func TestAFoldOfCopiesAlreadyLinkedToEachOther(t *testing.T) {
	t.Parallel()
	a, _, n, refs := sharing(t, 3)
	if _, err := a.Load(context.Background(), kept, refs[0].Event); err != nil { // kept and listed
		t.Fatal(err)
	}
	old(t, a, "the reposted video", refs[1])
	if err := os.Link(a.path(refs[1]), a.path(refs[2])); err != nil {
		t.Fatal(err)
	}
	if err := a.open(); err != nil {
		t.Fatal(err)
	}
	a.fold(context.Background())
	for _, r := range refs[1:3] {
		if !sameFile(t, a, refs[0], r) {
			t.Errorf("%s is still a copy of its own", r.Event)
		}
	}
	usedMatches(t, a)
	for _, r := range refs[:3] {
		opens(t, a, n, r, "the reposted video")
	}
}
