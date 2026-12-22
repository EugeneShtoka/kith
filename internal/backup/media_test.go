package backup_test

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/EugeneShtoka/kith/internal/backup"
	"github.com/EugeneShtoka/kith/internal/mediaarchive"
)

// archived gives m's media archive a copy per name, saying word.
func (m machine) archived(t *testing.T, word string, names ...string) string {
	t.Helper()
	dir := m.storage(t).MediaArchiveDir()
	for _, name := range names {
		write(t, filepath.Join(dir, name), word+" "+name, 0o600)
	}
	return dir
}

// sealer seals as m's kithd does, under its cache's key.
func (m machine) sealer(t *testing.T) *mediaarchive.Sealer {
	t.Helper()
	s, err := mediaarchive.NewSealer(keyAt(m.storage(t).DataDir))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// sealed gives m's media archive a sealed copy named name, saying word.
func (m machine) sealed(t *testing.T, word, name string) {
	t.Helper()
	dir := m.storage(t).MediaArchiveDir()
	write(t, filepath.Join(dir, name), string(m.sealer(t).Seal(name, []byte(word+" "+name))), 0o600)
}

// opened is m's sealed copy named name, opened.
func (m machine) opened(t *testing.T, name string) (string, error) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(m.storage(t).MediaArchiveDir(), name)) // #nosec G304 -- the test's own file
	if err != nil {
		return "", err
	}
	data, err := m.sealer(t).Open(name, body)
	return string(data), err
}

// mediaBackUp writes a media backup of m's archive (m made current) and returns its path.
func (m machine) mediaBackUp(t *testing.T) string {
	t.Helper()
	m.as(t)
	out := filepath.Join(t.TempDir(), "kith-media.tar.age")
	made, err := backup.CreateMedia(context.Background(), m.storage(t).MediaArchiveDir(), keyAt(m.storage(t).DataDir), out, testKey.Recipient())
	if err != nil {
		t.Fatalf("CreateMedia() error = %v", err)
	}
	if len(made.Entries) != 1 || made.Entries[0].Name != "archive/" {
		t.Fatalf("CreateMedia() = %+v; want the archive as one entry", made)
	}
	return out
}

// A media backup puts the archive back into a restored config's, adding what it lacks
// and keeping what it holds, with nothing left staged beside it.
func TestAMediaBackupAddsToTheArchive(t *testing.T) {
	old := newMachine(t)
	old.as(t).fill(t, "kept", 1)
	old.archived(t, "kept", "a.jpg", "b.ogg")
	archive := old.mediaBackUp(t)

	there := newMachine(t).as(t)
	there.fill(t, "local", 1)
	dir := there.archived(t, "local", "a.jpg", "c.mp4")
	asked := 0
	got, err := backup.RestoreMedia(context.Background(), archive, there.configPath, answer(testKey, &asked), keyOf)
	if err != nil {
		t.Fatalf("RestoreMedia() error = %v", err)
	}
	for name, want := range map[string]string{"a.jpg": "local a.jpg", "b.ogg": "kept b.ogg", "c.mp4": "local c.mp4"} {
		body, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- the test's own file
		if err != nil || string(body) != want {
			t.Errorf("%s = %q, %v; want %q", name, body, err, want)
		}
	}
	if got.Archived != 1 || got.ArchivedThere != 1 || got.ArchiveFolder != dir || asked != 1 {
		t.Errorf("RestoreMedia() = %+v, key asked %d times; want 1 put back, 1 there, in %s, asked once", got, asked, dir)
	}
	if staged, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), ".restore-*")); len(staged) != 0 {
		t.Errorf("left staged: %v", staged)
	}
}

// An encrypted copy restored on another machine is encrypted again under that
// machine's key, and opens there; on the machine that made it, it is as it was.
func TestAnEncryptedCopyOpensWhereItIsRestored(t *testing.T) {
	old := newMachine(t)
	old.as(t).fill(t, "kept", 1)
	old.archived(t, "kept", "a.jpg")
	old.sealed(t, "kept", "b"+mediaarchive.SealedExt)
	archive := old.mediaBackUp(t)
	oldKey := keyAt(old.storage(t).DataDir)

	there := newMachine(t).as(t)
	there.fill(t, "local", 1)
	asked := 0
	if _, err := backup.RestoreMedia(context.Background(), archive, there.configPath, answer(testKey, &asked), keyOf); err != nil {
		t.Fatalf("RestoreMedia() error = %v", err)
	}
	if got, err := there.opened(t, "b"+mediaarchive.SealedExt); err != nil || got != "kept b.sealed" {
		t.Errorf("there, the copy opens as %q, %v; want its bytes", got, err)
	}
	if bytes.Equal(oldKey, keyAt(there.storage(t).DataDir)) {
		t.Fatal("the two machines share a key: the test proves nothing")
	}
	body, err := os.ReadFile(filepath.Join(there.storage(t).MediaArchiveDir(), "a.jpg")) // #nosec G304 -- the test's own file
	if err != nil || string(body) != "kept a.jpg" {
		t.Errorf("the plain copy = %q, %v", body, err)
	}

	old.as(t)
	if err := os.RemoveAll(old.storage(t).MediaArchiveDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := backup.RestoreMedia(context.Background(), archive, old.configPath, answer(testKey, &asked), keyOf); err != nil {
		t.Fatalf("RestoreMedia() at home error = %v", err)
	}
	if got, err := old.opened(t, "b"+mediaarchive.SealedExt); err != nil || got != "kept b.sealed" {
		t.Errorf("at home, the copy opens as %q, %v", got, err)
	}
}

// Each restore refuses the other kind of backup, saying which to use, before touching
// anything.
func TestEachRestoreRefusesTheOtherKind(t *testing.T) {
	old := newMachine(t)
	old.as(t).fill(t, "kept", 1)
	old.archived(t, "kept", "a.jpg")
	media, history := old.mediaBackUp(t), old.backUp(t)

	fresh := newMachine(t).as(t)
	asked := 0
	if _, err := backup.Restore(context.Background(), media, fresh.configPath, false, answer(testKey, &asked), keyOf); err == nil || !strings.Contains(err.Error(), "--media") {
		t.Errorf("Restore(a media backup) = %v; want it to name --media", err)
	}
	if _, err := os.Stat(fresh.configPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Restore(a media backup) wrote the config: %v", err)
	}
	there := newMachine(t).as(t)
	there.fill(t, "local", 1)
	before := fingerprint(t, there.home)
	if _, err := backup.RestoreMedia(context.Background(), history, there.configPath, answer(testKey, &asked), keyOf); err == nil || !strings.Contains(err.Error(), "not a media backup") {
		t.Errorf("RestoreMedia(a history backup) = %v; want it refused", err)
	}
	unchanged(t, there.home, before)
}

// A media backup cut short or altered is found before anything is placed.
func TestADamagedMediaBackupPlacesNothing(t *testing.T) {
	old := newMachine(t)
	old.as(t).fill(t, "kept", 1)
	old.archived(t, "kept", "a.jpg", "b.jpg")
	whole, err := os.ReadFile(old.mediaBackUp(t)) // #nosec G304 -- the test's own file
	if err != nil {
		t.Fatal(err)
	}
	damaged := map[string][]byte{}
	for _, at := range []int{20, 200, len(whole) / 2, len(whole) - 300, len(whole) - 1} {
		damaged[fmt.Sprintf("cut at %d", at)] = whole[:at]
	}
	// The header's ML-KEM ciphertext is random, so a byte altered there may read as a
	// wrong key: alter one past it, in the payload.
	mac := bytes.Index(whole, []byte("\n--- "))
	payload := mac + 1 + bytes.IndexByte(whole[mac+1:], '\n') + 1
	for _, at := range []int{payload + 80, len(whole) / 2, len(whole) - 20} {
		flipped := slices.Clone(whole)
		flipped[at] ^= 0x40
		damaged[fmt.Sprintf("byte %d altered", at)] = flipped
	}

	there := newMachine(t).as(t)
	there.fill(t, "local", 1)
	before := fingerprint(t, there.home)
	for name, body := range damaged {
		archive := filepath.Join(t.TempDir(), "kith-media.tar.age")
		write(t, archive, string(body), 0o600)
		asked := 0
		if _, err := backup.RestoreMedia(context.Background(), archive, there.configPath, answer(testKey, &asked), keyOf); !errors.Is(err, backup.ErrDamaged) {
			t.Errorf("%s: RestoreMedia() = %v; want ErrDamaged", name, err)
		}
	}
	unchanged(t, there.home, before)
}

// Media backups are named apart and keep their own count: the history's scheduled
// backups beside them are neither counted nor deleted.
func TestMediaBackupsKeepTheirOwnCount(t *testing.T) {
	m := newMachine(t)
	m.as(t).fill(t, "kept", 1)
	src := m.archived(t, "kept", "a.jpg")
	dir := filepath.Join(m.home, "backups")
	var dailies []string
	for i := range 5 {
		dailies = append(dailies, filepath.Base(stand(t, dir, day(-10+i))))
	}
	week := backup.Schedule{Next: after(7 * 24 * time.Hour), Keep: 3}
	for i := range 6 {
		done, err := backup.MakeMedia(context.Background(), src, keyAt(m.home), testKey.Recipient(), dir, week, day(7*i))
		if err != nil || !done.Ran {
			t.Fatalf("MakeMedia(week %d) = %+v, %v", i, done, err)
		}
	}
	want := dailies
	for i := 3; i < 6; i++ {
		want = append(want, "kith-media-"+day(7*i).Format("2006-01-02-150405")+".tar.age")
	}
	if got := names(t, dir); !slices.Equal(got, want) {
		t.Errorf("backups = %v; want %v", got, want)
	}
	if done, err := backup.MakeMedia(context.Background(), src, keyAt(m.home), testKey.Recipient(), dir, week, day(35).Add(time.Hour)); err != nil || done.Ran {
		t.Errorf("MakeMedia an hour after one = %+v, %v; want none due", done, err)
	}
}

// shared gives m's media archive one file under each of names, saying word: the
// archive's copies of the same bytes, one per message.
func (m machine) shared(t *testing.T, word string, names ...string) {
	t.Helper()
	dir := m.storage(t).MediaArchiveDir()
	write(t, filepath.Join(dir, names[0]), word, 0o600)
	for _, name := range names[1:] {
		if err := os.Link(filepath.Join(dir, names[0]), filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}

// oneFile fails unless names in dir are one file saying want.
func oneFile(t *testing.T, dir, want string, names ...string) {
	t.Helper()
	first, err := os.Stat(filepath.Join(dir, names[0]))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || !os.SameFile(first, info) {
			t.Errorf("%s is not %s's file (%v)", name, names[0], err)
			continue
		}
		if body, _ := os.ReadFile(filepath.Join(dir, name)); string(body) != want { // #nosec G304 -- the test's own file
			t.Errorf("%s = %q; want %q", name, body, want)
		}
	}
}

// Copies sharing a file go into a media backup once, the bytes counted once, and come
// back as one file under each name, beside a copy of their own and one the archive
// there already held.
func TestSharedCopiesStayOneFileThroughAMediaBackup(t *testing.T) {
	old := newMachine(t)
	old.as(t).fill(t, "kept", 1)
	video := strings.Repeat("the reposted video ", 1000)
	old.shared(t, video, "a.mp4", "b.mp4", "c.mp4")
	old.archived(t, "kept", "d.jpg")
	archive := old.mediaBackUp(t)
	if info, err := os.Stat(archive); err != nil || info.Size() > int64(len(video))+16<<10 {
		t.Fatalf("the backup takes %v bytes (%v); want the video once", info.Size(), err)
	}

	there := newMachine(t).as(t)
	there.fill(t, "local", 1)
	dir := there.archived(t, "local", "a.mp4")
	asked := 0
	got, err := backup.RestoreMedia(context.Background(), archive, there.configPath, answer(testKey, &asked), keyOf)
	if err != nil {
		t.Fatalf("RestoreMedia() error = %v", err)
	}
	oneFile(t, dir, video, "b.mp4", "c.mp4")
	oneFile(t, dir, "local a.mp4", "a.mp4")
	oneFile(t, dir, "kept d.jpg", "d.jpg")
	if got.Archived != 3 || got.ArchivedThere != 1 {
		t.Errorf("RestoreMedia() = %+v; want 3 put back, 1 there", got)
	}
	if staged, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), ".restore-*")); len(staged) != 0 {
		t.Errorf("left staged: %v", staged)
	}
}

// relinked is the media backup archive with name's entry a link to target, encrypted
// again: whole and authentic, but holding a link kith never writes.
func relinked(t *testing.T, archive []byte, name, target string) []byte {
	t.Helper()
	plain, err := age.Decrypt(bytes.NewReader(archive), testKey)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	sealed, err := age.Encrypt(&out, testKey.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	tr, tw := tar.NewReader(plain), tar.NewWriter(sealed)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Name == name {
			hdr = &tar.Header{Typeflag: tar.TypeLink, Name: name, Linkname: target, Mode: 0o600}
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := io.Copy(tw, tr); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := sealed.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// A link a media backup never holds (to a copy after it, to itself, out of the
// archive, to or as a sealed copy) is damage: nothing is placed.
func TestAMediaBackupsStrayLinkPlacesNothing(t *testing.T) {
	old := newMachine(t)
	old.as(t).fill(t, "kept", 1)
	old.archived(t, "kept", "a.jpg", "b.jpg", "c.jpg")
	old.sealed(t, "kept", "d.sealed")
	old.sealed(t, "kept", "e.sealed")
	whole, err := os.ReadFile(old.mediaBackUp(t)) // #nosec G304 -- the test's own file
	if err != nil {
		t.Fatal(err)
	}
	stray := map[string][2]string{
		"to a later copy": {"archive/b.jpg", "archive/c.jpg"},
		"to itself":       {"archive/b.jpg", "archive/b.jpg"},
		"out of it":       {"archive/b.jpg", "archive/../../outside.jpg"},
		"to a picture":    {"archive/b.jpg", "media/a.jpg"},
		"to a sealed one": {"archive/e.sealed", "archive/d.sealed"},
		"as a sealed one": {"archive/d.sealed", "archive/a.jpg"},
	}
	there := newMachine(t).as(t)
	there.fill(t, "local", 1)
	before := fingerprint(t, there.home)
	for what, link := range stray {
		archive := filepath.Join(t.TempDir(), "kith-media.tar.age")
		write(t, archive, string(relinked(t, whole, link[0], link[1])), 0o600)
		asked := 0
		if _, err := backup.RestoreMedia(context.Background(), archive, there.configPath, answer(testKey, &asked), keyOf); !errors.Is(err, backup.ErrDamaged) {
			t.Errorf("a link %s: RestoreMedia() = %v; want ErrDamaged", what, err)
		}
	}
	unchanged(t, there.home, before)
}
