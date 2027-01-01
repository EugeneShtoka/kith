package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/gofrs/flock"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// sendIDSpan is how long an id is remembered after it was last used.
const sendIDSpan = 90 * 24 * time.Hour

// sendIDRetry is the wait between tries for the record another `kith send` holds.
const sendIDRetry = 20 * time.Millisecond

// errNotRecorded is a message that went out under an id that could not be marked sent.
var errNotRecorded = errors.New("the message was sent, but its --id could not be recorded, so sending it again may send it twice")

// sendIDs is the record of `kith send --id`, a JSON file. Networks forget a TxnID, or
// (Slack) take none, so what was sent is kept here.
type sendIDs struct{ path string }

// sendID is one id used in one room, and the TxnID every try at it goes with.
type sendID struct {
	Room domain.RoomID `json:"room"`
	ID   string        `json:"id"`
	Txn  string        `json:"txn"`
	At   time.Time     `json:"at"`
	Sent bool          `json:"sent"`
}

// once runs send unless id was already sent to room, which again reports. The record is
// held throughout, so of two runs with one id the second waits, then finds it sent. It is
// written before sending: a try whose answer was lost is repeated with the same TxnID.
func (s sendIDs) once(ctx context.Context, room domain.RoomID, id string, send func(txn string) error) (again bool, err error) {
	if err = os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return false, fmt.Errorf("record --id: %w", err)
	}
	lock := flock.New(s.path + ".lock")
	if _, err = lock.TryLockContext(ctx, sendIDRetry); err != nil {
		return false, fmt.Errorf("record --id: another kith send holds %s: %w", s.path, err)
	}
	defer func() { _ = lock.Unlock() }()

	used, err := s.read()
	if err != nil {
		return false, err
	}
	now := time.Now()
	used = slices.DeleteFunc(used, func(u sendID) bool { return now.Sub(u.At) > sendIDSpan })
	at := slices.IndexFunc(used, func(u sendID) bool { return u.Room == room && u.ID == id })
	if at >= 0 && used[at].Sent {
		return true, nil
	}
	if at < 0 {
		at = len(used)
		used = append(used, sendID{Room: room, ID: id, Txn: domain.NewTxnID()})
	}
	used[at].At = now
	if err := s.write(used); err != nil {
		return false, err
	}
	if err := send(used[at].Txn); err != nil {
		return false, err
	}
	used[at].Sent = true
	if err := s.write(used); err != nil {
		return false, fmt.Errorf("%w: %w", errNotRecorded, err)
	}
	return false, nil
}

// read is every id recorded. An unreadable record is an error, never an empty one, which
// would send every id again.
func (s sendIDs) read() ([]sendID, error) {
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the --id record: %w", err)
	}
	var used []sendID
	if err := json.Unmarshal(raw, &used); err != nil {
		return nil, fmt.Errorf("read the --id record %s: %w", s.path, err)
	}
	return used, nil
}

// write replaces the record whole, through a temporary file.
func (s sendIDs) write(used []sendID) error {
	raw, err := json.Marshal(used)
	if err != nil {
		return fmt.Errorf("write the --id record: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".send-ids-*.json") // mode 0600
	if err != nil {
		return fmt.Errorf("write the --id record: %w", err)
	}
	_, err = tmp.Write(raw)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), s.path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name()) // the write error is the report
		return fmt.Errorf("write the --id record: %w", err)
	}
	return nil
}
