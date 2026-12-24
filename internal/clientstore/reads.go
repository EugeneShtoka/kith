package clientstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Read is a room read while the bridge was out of reach, kept until the bridge answers
// and it is sent.
type Read struct {
	Room, Profile string
	// Event is the message the room is read through; "" reads the room as a whole, as
	// MarkRoomsRead does.
	Event   string
	Private bool
	// Marked is whether the room was marked unread as the store held it when read.
	Marked bool
}

// PutRead keeps r as its room's read, in place of any kept before.
func (s *Store) PutRead(ctx context.Context, r Read) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		id, err := roomID(ctx, tx, r.Room)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO reads (room, event, profile, private, marked) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (room) DO UPDATE SET event = excluded.event, profile = excluded.profile,
			private = excluded.private, marked = excluded.marked`, id, r.Event, r.Profile, r.Private, r.Marked); err != nil {
			return fmt.Errorf("clientstore: keep the read of %s: %w", r.Room, err)
		}
		return nil
	})
}

// Reads is every read kept.
func (s *Store) Reads(ctx context.Context) ([]Read, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.room, d.event, d.profile, d.private, d.marked
		FROM reads d JOIN rooms r ON r.id = d.room ORDER BY d.room`)
	if err != nil {
		return nil, fmt.Errorf("clientstore: the reads kept: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var reads []Read
	for rows.Next() {
		var r Read
		if err := rows.Scan(&r.Room, &r.Event, &r.Profile, &r.Private, &r.Marked); err != nil {
			return nil, fmt.Errorf("clientstore: a read kept: %w", err)
		}
		reads = append(reads, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("clientstore: the reads kept: %w", err)
	}
	return reads, nil
}

// DropRead forgets r, unless its room was read again since: that read is kept.
func (s *Store) DropRead(ctx context.Context, r Read) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM reads WHERE room = (SELECT id FROM rooms WHERE room = ?)
		AND event = ? AND profile = ? AND private = ?`, r.Room, r.Event, r.Profile, r.Private); err != nil {
		return fmt.Errorf("clientstore: forget the read of %s: %w", r.Room, err)
	}
	return nil
}

// AtOrAfter reports whether room's message a is message b or newer, in the store's
// order of a room's messages, false when the store holds either not.
func (s *Store) AtOrAfter(ctx context.Context, room, a, b string) (bool, error) {
	var after bool
	err := s.db.QueryRowContext(ctx, `SELECT (x.at, x.ord, length(x.event), x.event) >= (y.at, y.ord, length(y.event), y.event)
		FROM rooms r JOIN messages x ON x.room = r.id JOIN messages y ON y.room = r.id
		WHERE r.room = ? AND x.event = ? AND y.event = ?`, room, a, b).Scan(&after)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("clientstore: order %s and %s in %s: %w", a, b, room, err)
	}
	return after, nil
}
