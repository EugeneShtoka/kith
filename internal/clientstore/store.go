// Package clientstore is kith-proxy's store of one bridge's answers on a machine that
// reads that bridge from elsewhere: a cache, every row a copy of something the bridge
// answered, so the clients here can read it while the bridge is out of reach. It is
// sealed as kithd's cache is (internal/sealeddb), holds no network's session, and is
// rebuilt rather than migrated: a file of another layout, or one its key does not
// open, is deleted and filled again.
//
// What it keeps is opaque to it: messages and answers are the bytes the proxy gives
// it, keyed by room, method, profile and request; of a message it reads only what the
// proxy gives beside it for search (Searched). Rooms are kept by integer key, each
// network ID once.
package clientstore

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/ncruces/go-sqlite3/ext/fts5"

	"github.com/EugeneShtoka/kith/internal/sealeddb"
)

// layout is the schema's version (PRAGMA user_version); a file of another is rebuilt.
const layout = 5

const schema = `
CREATE TABLE meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
) WITHOUT ROWID;
-- filled: the newest page is held; back: the oldest message a page brought, where the
-- next older page is asked from; done: nothing older is to be filled.
CREATE TABLE rooms (
	id     INTEGER PRIMARY KEY,
	room   TEXT NOT NULL UNIQUE,
	filled INTEGER NOT NULL DEFAULT 0,
	back   TEXT NOT NULL DEFAULT '',
	done   INTEGER NOT NULL DEFAULT 0
);
-- ord is the bridge's order among messages of one time (Message.seq); seq is the
-- store's own numbering of its changes. body to redacted are what search reads of the
-- message (Searched), the rowid what its full-text index keys. image names the picture it
-- carries (Message.Image), '' none.
CREATE TABLE messages (
	room        INTEGER NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
	event       TEXT NOT NULL,
	at          INTEGER NOT NULL,
	ord         INTEGER NOT NULL,
	seq         INTEGER NOT NULL,
	message     BLOB NOT NULL,
	body        TEXT NOT NULL,
	sender      TEXT NOT NULL,
	sender_name TEXT NOT NULL,
	mentioned   INTEGER NOT NULL,
	file        INTEGER NOT NULL,
	redacted    INTEGER NOT NULL,
	image       TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (room, event)
);
CREATE INDEX messages_at ON messages(room, at, ord);
CREATE INDEX messages_age ON messages(at);
CREATE INDEX messages_seq ON messages(seq);
CREATE INDEX messages_pictures ON messages(at) WHERE image <> '';
-- text is the bytes of every message held, kept as rows come and go, which the bound
-- is held to.
CREATE TABLE text (
	id    INTEGER PRIMARY KEY CHECK (id = 1),
	bytes INTEGER NOT NULL
);
INSERT INTO text (id, bytes) VALUES (1, 0);
CREATE TRIGGER messages_add AFTER INSERT ON messages BEGIN
	UPDATE text SET bytes = bytes + length(new.message) WHERE id = 1;
END;
CREATE TRIGGER messages_change AFTER UPDATE OF message ON messages BEGIN
	UPDATE text SET bytes = bytes + length(new.message) - length(old.message) WHERE id = 1;
END;
CREATE TRIGGER messages_drop AFTER DELETE ON messages BEGIN
	UPDATE text SET bytes = bytes - length(old.message) WHERE id = 1;
END;
-- The full-text index of the bodies held, with kithd's cache's tokenizer (internal/db), so
-- a term matches offline what it matches there.
CREATE VIRTUAL TABLE messages_fts USING fts5(
	body,
	content='messages',
	content_rowid='rowid',
	tokenize='unicode61 remove_diacritics 2'
);
CREATE TRIGGER messages_fts_add AFTER INSERT ON messages BEGIN
	INSERT INTO messages_fts(rowid, body) VALUES (new.rowid, new.body);
END;
CREATE TRIGGER messages_fts_drop AFTER DELETE ON messages BEGIN
	INSERT INTO messages_fts(messages_fts, rowid, body) VALUES ('delete', old.rowid, old.body);
END;
CREATE TRIGGER messages_fts_change AFTER UPDATE OF body ON messages WHEN old.body IS NOT new.body BEGIN
	INSERT INTO messages_fts(messages_fts, rowid, body) VALUES ('delete', old.rowid, old.body);
	INSERT INTO messages_fts(rowid, body) VALUES (new.rowid, new.body);
END;
-- A held picture's preview as the bridge scaled it (LoadImage max_side), at its message's
-- time; empty data is a picture the bridge has none of. Deleted with its message, and as
-- the message comes to carry another picture or none (an edit, a deletion).
CREATE TABLE previews (
	room  INTEGER NOT NULL,
	event TEXT NOT NULL,
	at    INTEGER NOT NULL,
	data  BLOB NOT NULL,
	PRIMARY KEY (room, event),
	FOREIGN KEY (room, event) REFERENCES messages(room, event) ON DELETE CASCADE
) WITHOUT ROWID;
CREATE INDEX previews_age ON previews(at);
CREATE TRIGGER messages_image AFTER UPDATE OF image ON messages WHEN old.image IS NOT new.image BEGIN
	DELETE FROM previews WHERE room = new.room AND event = new.event;
END;
-- preview_bytes is the bytes of every preview held, which the preview bound is held to.
CREATE TABLE preview_bytes (
	id    INTEGER PRIMARY KEY CHECK (id = 1),
	bytes INTEGER NOT NULL
);
INSERT INTO preview_bytes (id, bytes) VALUES (1, 0);
CREATE TRIGGER previews_add AFTER INSERT ON previews BEGIN
	UPDATE preview_bytes SET bytes = bytes + length(new.data) WHERE id = 1;
END;
CREATE TRIGGER previews_drop AFTER DELETE ON previews BEGIN
	UPDATE preview_bytes SET bytes = bytes - length(old.data) WHERE id = 1;
END;
CREATE TABLE answers (
	method   TEXT NOT NULL,
	profile  TEXT NOT NULL,
	request  TEXT NOT NULL,
	response BLOB NOT NULL,
	PRIMARY KEY (method, profile, request)
) WITHOUT ROWID;
CREATE TABLE room_answers (
	method   TEXT NOT NULL,
	room     INTEGER NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
	response BLOB NOT NULL,
	PRIMARY KEY (method, room)
) WITHOUT ROWID;
CREATE TABLE sets (
	profile TEXT NOT NULL,
	room    INTEGER NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
	PRIMARY KEY (profile, room)
) WITHOUT ROWID;
CREATE TABLE positions (
	stream TEXT PRIMARY KEY,
	epoch  TEXT NOT NULL,
	change INTEGER NOT NULL
) WITHOUT ROWID;
-- reads: the rooms read while the bridge was out of reach, the newest read of each,
-- sent once it answers (Read).
CREATE TABLE reads (
	room    INTEGER PRIMARY KEY REFERENCES rooms(id) ON DELETE CASCADE,
	event   TEXT NOT NULL,
	profile TEXT NOT NULL,
	private INTEGER NOT NULL,
	marked  INTEGER NOT NULL
);
`

// setup is the store's connections: the cache's own (internal/db).
var setup = sealeddb.Setup{Pragmas: []string{"synchronous(NORMAL)"}, TxLock: "immediate", Init: fts5.Register}

// Store is one bridge's answers on this machine. Its methods are safe for concurrent
// use; one process writes it (kith-proxy holds its lock).
type Store struct {
	db    *sql.DB
	epoch string

	mu sync.Mutex
	// changed is closed, and made anew, each time changes are numbered.
	changed chan struct{}
}

// Open opens the store at path with key, making it when there is none, and rebuilding
// it empty when its layout is another or key does not open it.
func Open(ctx context.Context, path string, key []byte) (*Store, error) {
	s, err := open(ctx, path, key)
	if errors.Is(err, errRebuild) || errors.Is(err, sealeddb.ErrWrongKey) {
		if rerr := Remove(path); rerr != nil {
			return nil, rerr
		}
		s, err = open(ctx, path, key)
	}
	return s, err
}

// errRebuild is a file of another layout.
var errRebuild = errors.New("clientstore: another layout")

func open(ctx context.Context, path string, key []byte) (*Store, error) {
	db, err := sealeddb.OpenWith(ctx, path, key, setup)
	if err != nil {
		return nil, fmt.Errorf("clientstore: %w", err)
	}
	s := &Store{db: db, changed: make(chan struct{})}
	if err := s.init(ctx); err != nil {
		_ = db.Close() // the init failure is the report
		return nil, err
	}
	if err := s.rewrite(ctx); err != nil {
		_ = db.Close() // the rewrite's failure is the report
		return nil, err
	}
	return s, nil
}

// Rows trimmed free their pages, which later rows reuse, so the file never shrinks by
// itself: it is rewritten without them at open once they are a real share of it, by
// the cache's own rule (internal/db, Vacuum).
const (
	rewriteShare   = 5        // free pages at least 1/rewriteShare of the file
	rewriteMinFree = 32 << 20 // and at least this many bytes
)

// rewrite rewrites the file without its free pages when they are worth it.
func (s *Store) rewrite(ctx context.Context) error {
	var pageSize, pages, free int64
	for pragma, v := range map[string]*int64{"page_size": &pageSize, "page_count": &pages, "freelist_count": &free} {
		if err := s.db.QueryRowContext(ctx, "PRAGMA "+pragma).Scan(v); err != nil {
			return fmt.Errorf("clientstore: read %s: %w", pragma, err)
		}
	}
	if free*rewriteShare < pages || free*pageSize < rewriteMinFree {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, "VACUUM"); err != nil {
		return fmt.Errorf("clientstore: rewrite the file: %w", err)
	}
	// The rewrite goes through the write-ahead log: moved into the file, it shrinks.
	if _, err := s.db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return fmt.Errorf("clientstore: move the rewrite into the file: %w", err)
	}
	return nil
}

// init makes a new file's schema and epoch, or checks an existing one's layout.
func (s *Store) init(ctx context.Context) error {
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("clientstore: read the layout: %w", err)
	}
	switch version {
	case layout:
		if err := s.db.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = 'epoch'").Scan(&s.epoch); err != nil {
			return fmt.Errorf("%w: no epoch: %w", errRebuild, err)
		}
		return nil
	case 0:
	default:
		return fmt.Errorf("%w: %d", errRebuild, version)
	}
	epoch := make([]byte, 8)
	if _, err := rand.Read(epoch); err != nil {
		return fmt.Errorf("clientstore: an epoch: %w", err)
	}
	s.epoch = "proxy-" + hex.EncodeToString(epoch)
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, schema); err != nil {
			return fmt.Errorf("clientstore: make the schema: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO meta (key, value) VALUES ('epoch', ?)", s.epoch); err != nil {
			return fmt.Errorf("clientstore: keep the epoch: %w", err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", layout)); err != nil {
			return fmt.Errorf("clientstore: mark the layout: %w", err)
		}
		return nil
	})
}

// Close closes the store.
func (s *Store) Close() error {
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("clientstore: close: %w", err)
	}
	return nil
}

// Remove deletes the store at path, its log with it; none there is no error.
func Remove(path string) error {
	for _, f := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("clientstore: delete %s: %w", f, err)
		}
	}
	return nil
}

// Epoch names this store's change numbering; a new file numbers anew.
func (s *Store) Epoch() string { return s.epoch }

// Changed is a channel closed once changes after now are numbered.
func (s *Store) Changed() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changed
}

// numbered says changes were numbered, to those waiting on Changed.
func (s *Store) numbered() {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *Store) tx(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("clientstore: begin: %w", err)
	}
	if err := f(tx); err != nil {
		_ = tx.Rollback() // f's error is the report
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("clientstore: commit: %w", err)
	}
	return nil
}

// roomID is room's integer key, made when it has none.
func roomID(ctx context.Context, tx *sql.Tx, room string) (int64, error) {
	if _, err := tx.ExecContext(ctx, "INSERT INTO rooms (room) VALUES (?) ON CONFLICT (room) DO NOTHING", room); err != nil {
		return 0, fmt.Errorf("clientstore: keep room %s: %w", room, err)
	}
	var id int64
	if err := tx.QueryRowContext(ctx, "SELECT id FROM rooms WHERE room = ?", room).Scan(&id); err != nil {
		return 0, fmt.Errorf("clientstore: room %s: %w", room, err)
	}
	return id, nil
}

// Message is one message as the bridge last sent it: its event ID, its time, its order
// among the room's messages of that time (the bridge's Message.seq), the bytes the
// proxy keeps of it, and the picture it carries, named so another picture is another
// name ("" none), whose preview is fetched (Pictures).
type Message struct {
	Event   string
	At      time.Time
	Order   int64
	Message []byte
	Image   string
	Searched
}

// Searched is what search reads of a message, which the store cannot read from its
// bytes: the fields kithd's search reads of its cache's row.
type Searched struct {
	Body, Sender, SenderName string
	// Mentioned: it names the account; File: it carries an attachment.
	Mentioned, File, Redacted bool
}

// Seq is the last number this store gave a change.
func (s *Store) Seq(ctx context.Context) (int64, error) { return lastSeq(ctx, s.db) }

// PutStream writes msgs of room, each as the newest word on it, numbering each a
// change, with the stream's position in the same transaction: a store stopped
// mid-write resumes where it stood.
func (s *Store) PutStream(ctx context.Context, room string, msgs []Message, stream, epoch string, change int64) error {
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if err := put(ctx, tx, room, msgs, math.MaxInt64); err != nil {
			return err
		}
		return putPosition(ctx, tx, stream, epoch, change)
	})
	if err == nil && len(msgs) > 0 {
		s.numbered()
	}
	return err
}

// Asked is where the store stands as a page of history is asked for: its last change,
// and how many times its rooms were marked to fill again (Unfill).
type Asked struct{ seq, unfills int64 }

// Ask is where the store stands now, for a page about to be asked for.
func (s *Store) Ask(ctx context.Context) (Asked, error) {
	seq, err := lastSeq(ctx, s.db)
	if err != nil {
		return Asked{}, err
	}
	unfills, err := counter(ctx, s.db, unfillsKey)
	return Asked{seq: seq, unfills: unfills}, err
}

// PutPage writes a page of room's history, oldest first, asked for at asked: its newest
// page, or the page before the message Behind named. A message a change numbered after
// that keeps its row, being newer word than the page's, and one older than what the
// bound trimmed is left out. The room is marked filled and the next page asked from the
// page's oldest message kept, unless its rooms were marked to fill again since the page was
// asked: the page is older than what made them so. end says the bridge holds nothing
// older; nothing older is filled then, nor once the page reached what the bound trims.
func (s *Store) PutPage(ctx context.Context, room string, msgs []Message, asked Asked, end bool) error {
	defer func() {
		if len(msgs) > 0 {
			s.numbered()
		}
	}()
	return s.tx(ctx, func(tx *sql.Tx) error {
		floor, err := counter(ctx, tx, floorKey)
		if err != nil {
			return err
		}
		kept := make([]Message, 0, len(msgs))
		for i := range msgs {
			if msgs[i].At.UnixMilli() >= floor {
				kept = append(kept, msgs[i])
			}
		}
		if perr := put(ctx, tx, room, kept, asked.seq); perr != nil {
			return perr
		}
		unfills, err := counter(ctx, tx, unfillsKey)
		if err != nil || unfills != asked.unfills {
			return err
		}
		back := ""
		if len(kept) > 0 {
			back = kept[0].Event
		}
		if _, err := tx.ExecContext(ctx, `UPDATE rooms SET filled = 1, back = CASE WHEN ? = '' THEN back ELSE ? END, done = ?
			WHERE room = ?`, back, back, end || len(kept) < len(msgs), room); err != nil {
			return fmt.Errorf("clientstore: mark room %s filled: %w", room, err)
		}
		return nil
	})
}

// put writes msgs of room, each numbered the next change, over a row numbered at or
// before keep.
func put(ctx context.Context, tx *sql.Tx, room string, msgs []Message, keep int64) error {
	if len(msgs) == 0 {
		return nil
	}
	id, err := roomID(ctx, tx, room)
	if err != nil {
		return err
	}
	next, err := lastSeq(ctx, tx)
	if err != nil {
		return err
	}
	// Compiled once a page: with the search index's triggers, compiling is most of an insert.
	insert, err := tx.PrepareContext(ctx, `INSERT INTO messages (room, event, at, ord, seq, message,
			body, sender, sender_name, mentioned, file, redacted, image) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (room, event) DO UPDATE SET at = excluded.at, ord = excluded.ord, seq = excluded.seq,
			message = excluded.message, body = excluded.body, sender = excluded.sender,
			sender_name = excluded.sender_name, mentioned = excluded.mentioned, file = excluded.file,
			redacted = excluded.redacted, image = excluded.image
		WHERE messages.seq <= ?`)
	if err != nil {
		return fmt.Errorf("clientstore: keep messages: %w", err)
	}
	defer func() { _ = insert.Close() }() // closed with the transaction anyway
	for i := range msgs {
		m := &msgs[i]
		next++
		if _, err := insert.ExecContext(ctx, id, m.Event, m.At.UnixMilli(), m.Order, next, m.Message,
			m.Body, m.Sender, m.SenderName, m.Mentioned, m.File, m.Redacted, m.Image, keep); err != nil {
			return fmt.Errorf("clientstore: keep message %s: %w", m.Event, err)
		}
	}
	return putCounter(ctx, tx, seqKey, next)
}

const (
	// seqKey keeps the last number a change was given, apart from the rows, so a room
	// deleted never gives its numbers again.
	seqKey = "seq"
	// unfillsKey counts the times every room was marked to fill again.
	unfillsKey = "unfills"
	// boundKey keeps the bound in bytes the store was last held to (SetBound).
	boundKey = "bound"
	// floorKey keeps the time, in Unix milliseconds, before which the bound trimmed
	// every message: a page is not filled further back.
	floorKey = "floor"
	// previewBoundKey and previewFloorKey are boundKey and floorKey for the previews:
	// no preview is fetched for a picture older than the floor.
	previewBoundKey = "preview_bound"
	previewFloorKey = "preview_floor"
)

// querier is a database or a transaction, to read from.
type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// lastSeq is the last number a change was given.
func lastSeq(ctx context.Context, q querier) (int64, error) { return counter(ctx, q, seqKey) }

// counter is the number kept under key, 0 when none.
func counter(ctx context.Context, q querier, key string) (int64, error) {
	var v string
	err := q.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = ?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("clientstore: %s: %w", key, err)
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("clientstore: %s %q: %w", key, v, err)
	}
	return n, nil
}

func putCounter(ctx context.Context, tx *sql.Tx, key string, n int64) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, strconv.FormatInt(n, 10)); err != nil {
		return fmt.Errorf("clientstore: keep %s: %w", key, err)
	}
	return nil
}

// newestFirst is the order of a room's messages (domain.CompareMessages) reversed, over
// messages m. Numbered IDs (Telegram) sort by length, then text, so 99 precedes 100.
const newestFirst = " ORDER BY m.at DESC, m.ord DESC, length(m.event) DESC, m.event DESC"

// Timeline is room's newest limit messages, oldest first.
func (s *Store) Timeline(ctx context.Context, room string, limit int) ([][]byte, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.message FROM messages m JOIN rooms r ON r.id = m.room
		WHERE r.room = ?`+newestFirst+` LIMIT ?`, room, limit)
	if err != nil {
		return nil, fmt.Errorf("clientstore: room %s: %w", room, err)
	}
	out, err := blobs(rows)
	slices.Reverse(out)
	return out, err
}

// Around is the message event of room with before of the messages ahead of it and after
// of those following it, oldest first, as kithd's MessagesAround reads its cache; none
// when the store does not hold event.
func (s *Store) Around(ctx context.Context, room, event string, before, after int) ([][]byte, error) {
	var at, ord int64
	err := s.db.QueryRowContext(ctx, `SELECT m.at, m.ord FROM messages m JOIN rooms r ON r.id = m.room
		WHERE r.room = ? AND m.event = ?`, room, event).Scan(&at, &ord)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("clientstore: find %s: %w", event, err)
	}
	const key = "(m.at, m.ord, length(m.event), m.event)"
	rows, err := s.db.QueryContext(ctx, `SELECT m.message FROM messages m JOIN rooms r ON r.id = m.room
		WHERE r.room = ? AND `+key+` < (?, ?, length(?), ?)`+newestFirst+` LIMIT ?`,
		room, at, ord, event, event, max(before, 0))
	if err != nil {
		return nil, fmt.Errorf("clientstore: before %s: %w", event, err)
	}
	older, err := blobs(rows)
	if err != nil {
		return nil, err
	}
	slices.Reverse(older)
	rows, err = s.db.QueryContext(ctx, `SELECT m.message FROM messages m JOIN rooms r ON r.id = m.room
		WHERE r.room = ? AND `+key+` >= (?, ?, length(?), ?)
		ORDER BY m.at, m.ord, length(m.event), m.event LIMIT ?`,
		room, at, ord, event, event, max(after, 0)+1)
	if err != nil {
		return nil, fmt.Errorf("clientstore: from %s: %w", event, err)
	}
	newer, err := blobs(rows)
	return append(older, newer...), err
}

// Change is one message as a change numbered it: the number, the room, the bytes.
type Change struct {
	Seq     int64
	Room    string
	Message []byte
}

// ChangesAfter is the messages numbered after seq, in order, at most limit.
func (s *Store) ChangesAfter(ctx context.Context, seq int64, limit int) ([]Change, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.seq, r.room, m.message FROM messages m JOIN rooms r ON r.id = m.room
		WHERE m.seq > ? ORDER BY m.seq LIMIT ?`, seq, limit)
	if err != nil {
		return nil, fmt.Errorf("clientstore: changes after %d: %w", seq, err)
	}
	defer func() { _ = rows.Close() }()
	var out []Change
	for rows.Next() {
		var c Change
		if err := rows.Scan(&c.Seq, &c.Room, &c.Message); err != nil {
			return nil, fmt.Errorf("clientstore: a change: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("clientstore: changes after %d: %w", seq, err)
	}
	return out, nil
}

// newestRoomFirst orders rooms r by their newest message held, newest first, then by ID.
const newestRoomFirst = " ORDER BY (SELECT max(m.at) FROM messages m WHERE m.room = r.id) DESC NULLS LAST, r.room"

// Unfilled is the rooms some profile holds whose newest page no page has filled yet,
// the room with the newest message first.
func (s *Store) Unfilled(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.room FROM rooms r WHERE r.filled = 0
		AND r.id IN (SELECT room FROM sets)`+newestRoomFirst)
	if err != nil {
		return nil, fmt.Errorf("clientstore: rooms to fill: %w", err)
	}
	return texts(rows)
}

// Behind is the room some profile holds, the one with the newest message first, whose
// newest page is filled and older history is not yet, and the message its next older
// page is asked from; ok is false when every room is filled as far back as it goes.
func (s *Store) Behind(ctx context.Context) (room, back string, ok bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT r.room, r.back FROM rooms r
		WHERE r.filled = 1 AND r.done = 0 AND r.back <> '' AND r.id IN (SELECT room FROM sets)`+newestRoomFirst+` LIMIT 1`).
		Scan(&room, &back)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, fmt.Errorf("clientstore: rooms behind: %w", err)
	}
	return room, back, true, nil
}

// Unfill marks every room's history to be filled again, newest page first: what the
// store holds of it may be behind the bridge's (its stream could not resume, or names
// changed).
func (s *Store) Unfill(ctx context.Context) error {
	return s.tx(ctx, func(tx *sql.Tx) error { return unfill(ctx, tx) })
}

func unfill(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "UPDATE rooms SET filled = 0, back = '', done = 0"); err != nil {
		return fmt.Errorf("clientstore: mark rooms to fill: %w", err)
	}
	n, err := counter(ctx, tx, unfillsKey)
	if err != nil {
		return err
	}
	return putCounter(ctx, tx, unfillsKey, n+1)
}

// Answer is the response kept for method asked in profile with request, if any.
func (s *Store) Answer(ctx context.Context, method, profile, request string) ([]byte, bool, error) {
	var response []byte
	err := s.db.QueryRowContext(ctx, "SELECT response FROM answers WHERE method = ? AND profile = ? AND request = ?",
		method, profile, request).Scan(&response)
	return found(response, err, method)
}

// PutAnswer keeps response as method's answer in profile to request.
func (s *Store) PutAnswer(ctx context.Context, method, profile, request string, response []byte) error {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO answers (method, profile, request, response) VALUES (?, ?, ?, ?)
		ON CONFLICT (method, profile, request) DO UPDATE SET response = excluded.response`,
		method, profile, request, response); err != nil {
		return fmt.Errorf("clientstore: keep %s: %w", method, err)
	}
	return nil
}

// Requests is the requests method has a response kept for in profile.
func (s *Store) Requests(ctx context.Context, method, profile string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT request FROM answers WHERE method = ? AND profile = ?", method, profile)
	if err != nil {
		return nil, fmt.Errorf("clientstore: the requests of %s: %w", method, err)
	}
	return texts(rows)
}

// DropAnswer deletes the response kept for method asked in profile with request.
func (s *Store) DropAnswer(ctx context.Context, method, profile, request string) error {
	if _, err := s.db.ExecContext(ctx, "DELETE FROM answers WHERE method = ? AND profile = ? AND request = ?",
		method, profile, request); err != nil {
		return fmt.Errorf("clientstore: drop %s: %w", method, err)
	}
	return nil
}

// RoomAnswer is the response kept for method about room, if any.
func (s *Store) RoomAnswer(ctx context.Context, method, room string) ([]byte, bool, error) {
	var response []byte
	err := s.db.QueryRowContext(ctx, `SELECT a.response FROM room_answers a JOIN rooms r ON r.id = a.room
		WHERE a.method = ? AND r.room = ?`, method, room).Scan(&response)
	return found(response, err, method)
}

// PutRoomAnswer keeps response as method's answer about room, whichever profile asked.
func (s *Store) PutRoomAnswer(ctx context.Context, method, room string, response []byte) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		id, err := roomID(ctx, tx, room)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO room_answers (method, room, response) VALUES (?, ?, ?)
			ON CONFLICT (method, room) DO UPDATE SET response = excluded.response`, method, id, response); err != nil {
			return fmt.Errorf("clientstore: keep %s of %s: %w", method, room, err)
		}
		return nil
	})
}

// SetRooms makes rooms profile's set, and deletes every room no profile's set holds
// any more, with all it kept of it.
func (s *Store) SetRooms(ctx context.Context, profile string, rooms []string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM sets WHERE profile = ?", profile); err != nil {
			return fmt.Errorf("clientstore: clear %s's rooms: %w", profile, err)
		}
		for _, room := range rooms {
			id, err := roomID(ctx, tx, room)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO sets (profile, room) VALUES (?, ?)", profile, id); err != nil {
				return fmt.Errorf("clientstore: keep %s's room %s: %w", profile, room, err)
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM rooms WHERE id NOT IN (SELECT room FROM sets)"); err != nil {
			return fmt.Errorf("clientstore: delete rooms no profile holds: %w", err)
		}
		return nil
	})
}

// SetBound holds the messages the store keeps to bytes, trimmed oldest first by Trim. A
// bound other than the one held before has every room's history filled again, as far
// as the new one reaches.
func (s *Store) SetBound(ctx context.Context, bytes int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		was, err := counter(ctx, tx, boundKey)
		if err != nil || was == bytes {
			return err
		}
		if err := putCounter(ctx, tx, boundKey, bytes); err != nil || was == 0 {
			return err
		}
		if err := putCounter(ctx, tx, floorKey, 0); err != nil {
			return err
		}
		return unfill(ctx, tx)
	})
}

// trimTo is the share of the bound, in tenths, a trim leaves the messages at, so it
// does not run again for every page filled.
const trimTo = 9

// Trim deletes the oldest messages across every room, a millisecond's at a time, once
// they pass the bound, until they hold a tenth below it; history is not filled back
// past the newest it deleted.
func (s *Store) Trim(ctx context.Context) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		bound, err := counter(ctx, tx, boundKey)
		if err != nil || bound <= 0 {
			return err
		}
		var bytes int64
		if serr := tx.QueryRowContext(ctx, "SELECT bytes FROM text WHERE id = 1").Scan(&bytes); serr != nil {
			return fmt.Errorf("clientstore: the messages' size: %w", serr)
		}
		if bytes <= bound {
			return nil
		}
		upTo, ok, err := oldestToFree(ctx, tx, "SELECT at, length(message) FROM messages ORDER BY at", bytes-bound/10*trimTo)
		if err != nil || !ok {
			return err
		}
		if _, derr := tx.ExecContext(ctx, "DELETE FROM messages WHERE at <= ?", upTo); derr != nil {
			return fmt.Errorf("clientstore: trim the oldest messages: %w", derr)
		}
		floor, err := counter(ctx, tx, floorKey)
		if err != nil {
			return err
		}
		return putCounter(ctx, tx, floorKey, max(floor, upTo+1))
	})
}

// oldestToFree is the time up to which the oldest rows, every one of each millisecond,
// hold need bytes; false when there are none. query reads each row's time and size,
// oldest first.
func oldestToFree(ctx context.Context, tx *sql.Tx, query string, need int64) (int64, bool, error) {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return 0, false, fmt.Errorf("clientstore: the oldest messages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var freed, upTo int64
	found := false
	for rows.Next() {
		var at, n int64
		if err := rows.Scan(&at, &n); err != nil {
			return 0, false, fmt.Errorf("clientstore: an old message: %w", err)
		}
		if found && freed >= need && at != upTo {
			break
		}
		freed, upTo, found = freed+n, at, true
	}
	if err := rows.Err(); err != nil {
		return 0, false, fmt.Errorf("clientstore: the oldest messages: %w", err)
	}
	return upTo, found, nil
}

// Known reports whether any profile's set holds room.
func (s *Store) Known(ctx context.Context, room string) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM sets s JOIN rooms r ON r.id = s.room
		WHERE r.room = ?`, room).Scan(&n); err != nil {
		return false, fmt.Errorf("clientstore: does any profile hold %s: %w", room, err)
	}
	return n > 0, nil
}

// Holds reports whether profile's set holds room.
func (s *Store) Holds(ctx context.Context, profile, room string) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM sets s JOIN rooms r ON r.id = s.room
		WHERE s.profile = ? AND r.room = ?`, profile, room).Scan(&n); err != nil {
		return false, fmt.Errorf("clientstore: does %s hold %s: %w", profile, room, err)
	}
	return n > 0, nil
}

// Position is where the stream named stream stood with the bridge; "" when nowhere.
func (s *Store) Position(ctx context.Context, stream string) (epoch string, change int64, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT epoch, change FROM positions WHERE stream = ?", stream).Scan(&epoch, &change)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, fmt.Errorf("clientstore: where %s stood: %w", stream, err)
	}
	return epoch, change, nil
}

func putPosition(ctx context.Context, tx *sql.Tx, stream, epoch string, change int64) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO positions (stream, epoch, change) VALUES (?, ?, ?)
		ON CONFLICT (stream) DO UPDATE SET epoch = excluded.epoch, change = excluded.change`, stream, epoch, change); err != nil {
		return fmt.Errorf("clientstore: keep where %s stands: %w", stream, err)
	}
	return nil
}

// Meta is the value kept under key, "" when none.
func (s *Store) Meta(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = ?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("clientstore: %s: %w", key, err)
	}
	return v, nil
}

// PutMeta keeps value under key.
func (s *Store) PutMeta(ctx context.Context, key, value string) error {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
		return fmt.Errorf("clientstore: keep %s: %w", key, err)
	}
	return nil
}

func found(response []byte, err error, method string) ([]byte, bool, error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("clientstore: %s: %w", method, err)
	}
	return response, true, nil
}

func blobs(rows *sql.Rows) ([][]byte, error) {
	defer func() { _ = rows.Close() }()
	var out [][]byte
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, fmt.Errorf("clientstore: a row: %w", err)
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("clientstore: rows: %w", err)
	}
	return out, nil
}

func texts(rows *sql.Rows) ([]string, error) {
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, fmt.Errorf("clientstore: a row: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("clientstore: rows: %w", err)
	}
	return out, nil
}
