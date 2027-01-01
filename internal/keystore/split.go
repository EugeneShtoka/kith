package keystore

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/zalando/go-keyring"
)

// Windows Credential Manager holds at most 2560 bytes in an entry, the macOS Keychain as
// go-keyring writes it about 2900, and a login made of browser cookies is larger. There a
// value too big for its entry is kept in parts, entries of their own, and the entry names
// them. Every save writes its parts under a new ID and then points the entry at them in one
// write, so whatever stops it, the entry reads as the old value or the new one, whole. What
// a save replaced, or one that was stopped left, goes once a save has landed.

const (
	// partLen fits both: go-keyring encodes a macOS part to 3436 bytes of a 4095-byte line.
	partLen = 2560
	// splitPrefix starts an entry whose value is in parts: "kith-split:<id>:<count>".
	splitPrefix = "kith-split:"
	splits      = runtime.GOOS == "windows" || runtime.GOOS == "darwin"
)

// errParts is a split value whose parts are not all there or do not read. It is not
// keyring.ErrNotFound: there is a login, and it must not pass for a first run.
var errParts = errors.New("keystore: a value kept in parts is damaged; log in again to replace it")

// entries is the keyring calls a split value is kept with.
type entries struct {
	set    func(service, acct, value string) error
	get    func(service, acct string) (string, error)
	delete func(service, acct string) error
	list   func(service string) ([]string, error)
}

// osKeyring is the OS keyring's.
func osKeyring() entries {
	return entries{set: keyring.Set, get: keyring.Get, delete: keyring.Delete, list: keyring.ListUsers}
}

// Keep writes value, of any size, to a keyring entry. Get reads it back.
func Keep(service, acct, value string) error {
	if !splits {
		return osKeyring().set(service, acct, value)
	}
	return keep(osKeyring(), service, acct, value)
}

// Delete removes a keyring entry Keep wrote, with its parts.
func Delete(service, acct string) error {
	if !splits {
		return osKeyring().delete(service, acct)
	}
	return remove(osKeyring(), service, acct)
}

// writing holds a *sync.Mutex per entry: a save deletes the parts it does not know, which
// would be those another save of the same entry is still writing.
var writing sync.Map

func lock(service, acct string) (unlock func()) {
	held, _ := writing.LoadOrStore(service+"\x00"+acct, &sync.Mutex{})
	mu := held.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// errNotKept is a write that reported no failure and did not land.
var errNotKept = errors.New("keystore: the keyring took a write and did not keep it")

// put writes an entry and reads it back: macOS' security(1) can fail a write and not say
// so, and a save goes on to delete what the write replaced.
func put(k entries, service, acct, value string) error {
	if err := k.set(service, acct, value); err != nil {
		return err
	}
	kept, err := k.get(service, acct)
	if err == nil && kept != value {
		return errNotKept
	}
	return err
}

// keep writes value to acct's entry, in parts when the entry cannot hold it. A failed
// save deletes nothing: the write that failed may still have landed.
func keep(k entries, service, acct, value string) error {
	defer lock(service, acct)()
	id := ""
	err := put(k, service, acct, value)
	if errors.Is(err, keyring.ErrSetDataTooBig) {
		id = rand.Text()
		err = keepParts(k, service, acct, id, value)
	}
	if err != nil {
		return err
	}
	_ = sweep(k, service, acct, id) // the value is kept; the next save sweeps again
	return nil
}

// keepParts writes value as parts under id, then points acct's entry at them. They are
// base64: go-keyring reads a Windows entry that is not UTF-8, as half a character is not,
// as UTF-16.
func keepParts(k entries, service, acct, id, value string) error {
	rest := base64.StdEncoding.EncodeToString([]byte(value))
	count := 0
	for ; rest != ""; count++ {
		n := min(partLen, len(rest))
		if err := put(k, service, partAccount(acct, id, count), rest[:n]); err != nil {
			return err
		}
		rest = rest[n:]
	}
	return put(k, service, acct, splitPrefix+id+":"+strconv.Itoa(count))
}

// read is the value of acct's entry, put together when it is in parts. A save landing
// meanwhile takes the parts being read away, and then the entry names others: those are
// read instead.
func read(k entries, service, acct string) (string, error) {
	entry, err := k.get(service, acct)
	for err == nil {
		id, count, split := parseSplit(entry)
		if !split {
			return entry, nil
		}
		value, partsErr := readParts(k, service, acct, id, count)
		if partsErr == nil {
			return value, nil
		}
		was := entry
		if entry, err = k.get(service, acct); err == nil && entry == was {
			return "", partsErr
		}
	}
	return "", err
}

func readParts(k entries, service, acct, id string, count int) (string, error) {
	var encoded strings.Builder
	for i := range count {
		part, err := k.get(service, partAccount(acct, id, i))
		if errors.Is(err, keyring.ErrNotFound) {
			return "", fmt.Errorf("%w (part %d of %d is missing)", errParts, i+1, count)
		}
		if err != nil {
			return "", err
		}
		encoded.WriteString(part)
	}
	value, err := base64.StdEncoding.DecodeString(encoded.String())
	if err != nil {
		return "", fmt.Errorf("%w: %w", errParts, err)
	}
	return string(value), nil
}

// remove deletes acct's entry, then its parts: stopped between, the value is gone, not
// damaged, and removing it again deletes what is left.
func remove(k entries, service, acct string) error {
	defer lock(service, acct)()
	err := k.delete(service, acct)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	if serr := sweep(k, service, acct, ""); serr != nil {
		return serr
	}
	return err
}

// sweep deletes acct's parts, but for those under the ID current.
func sweep(k entries, service, acct, current string) error {
	accts, err := k.list(service)
	if err != nil {
		return err
	}
	var failed error
	for _, a := range accts {
		part, ok := strings.CutPrefix(a, partsPrefix(acct))
		if id, _, _ := strings.Cut(part, "|"); !ok || id == current {
			continue
		}
		if err := k.delete(service, a); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

// partsPrefix starts the names of acct's parts. It holds a hash of acct, not acct: go-keyring
// does not list a macOS entry whose name is not ASCII, and sweep would miss it.
func partsPrefix(acct string) string {
	return fmt.Sprintf("part|%x|", sha256.Sum256([]byte(acct)))
}

func partAccount(acct, id string, i int) string {
	return partsPrefix(acct) + id + "|" + strconv.Itoa(i)
}

func parseSplit(entry string) (id string, count int, ok bool) {
	named, ok := strings.CutPrefix(entry, splitPrefix)
	if !ok {
		return "", 0, false
	}
	id, n, _ := strings.Cut(named, ":")
	count, err := strconv.Atoi(n)
	return id, count, err == nil
}
