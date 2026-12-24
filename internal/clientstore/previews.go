package clientstore

import (
	"context"
	"database/sql"
	"fmt"
)

// Picture is a held message's picture that has no preview kept: its room, its event,
// and the picture's name (Message.Image).
type Picture struct{ Room, Event, Image string }

// Pictures is up to limit of the held messages' pictures that have no preview kept,
// newest first, none older than what the preview bound trimmed.
func (s *Store) Pictures(ctx context.Context, limit int) ([]Picture, error) {
	floor, err := counter(ctx, s.db, previewFloorKey)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT r.room, m.event, m.image FROM messages m JOIN rooms r ON r.id = m.room
		WHERE m.image <> '' AND m.at >= ?
			AND NOT EXISTS (SELECT 1 FROM previews p WHERE p.room = m.room AND p.event = m.event)
		ORDER BY m.at DESC LIMIT ?`, floor, limit)
	if err != nil {
		return nil, fmt.Errorf("clientstore: pictures to preview: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Picture
	for rows.Next() {
		var p Picture
		if err := rows.Scan(&p.Room, &p.Event, &p.Image); err != nil {
			return nil, fmt.Errorf("clientstore: a picture: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("clientstore: pictures to preview: %w", err)
	}
	return out, nil
}

// PutPreview keeps data as the preview of p, while its message is held and still
// carries that picture: a preview fetched as an edit replaced the picture is the old
// one's. A preview kept already is of that picture too, and stays. Empty data says the
// bridge has none, so it is not asked again.
func (s *Store) PutPreview(ctx context.Context, p Picture, data []byte) error {
	if data == nil {
		data = []byte{}
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO previews (room, event, at, data)
		SELECT m.room, m.event, m.at, ? FROM messages m JOIN rooms r ON r.id = m.room
		WHERE r.room = ? AND m.event = ? AND m.image = ?
		ON CONFLICT (room, event) DO NOTHING`,
		data, p.Room, p.Event, p.Image); err != nil {
		return fmt.Errorf("clientstore: keep the preview of %s: %w", p.Event, err)
	}
	return nil
}

// Preview is the preview kept of event's picture in room; false when there is none.
func (s *Store) Preview(ctx context.Context, room, event string) ([]byte, bool, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, `SELECT p.data FROM previews p JOIN rooms r ON r.id = p.room
		WHERE r.room = ? AND p.event = ? AND length(p.data) > 0`, room, event).Scan(&data)
	return found(data, err, "Preview")
}

// SetPreviewBound holds the previews the store keeps to bytes, trimmed oldest first by
// TrimPreviews. A bound other than the one held before has the pictures it trimmed
// fetched again, as far as the new one reaches.
func (s *Store) SetPreviewBound(ctx context.Context, bytes int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		was, err := counter(ctx, tx, previewBoundKey)
		if err != nil || was == bytes {
			return err
		}
		if err := putCounter(ctx, tx, previewBoundKey, bytes); err != nil || was == 0 {
			return err
		}
		return putCounter(ctx, tx, previewFloorKey, 0)
	})
}

// TrimPreviews deletes the oldest previews, a millisecond's at a time, once they pass
// the bound, until they hold a tenth below it; no preview is fetched again for a
// picture as old as the newest it deleted.
func (s *Store) TrimPreviews(ctx context.Context) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		bound, err := counter(ctx, tx, previewBoundKey)
		if err != nil || bound <= 0 {
			return err
		}
		var bytes int64
		if serr := tx.QueryRowContext(ctx, "SELECT bytes FROM preview_bytes WHERE id = 1").Scan(&bytes); serr != nil {
			return fmt.Errorf("clientstore: the previews' size: %w", serr)
		}
		if bytes <= bound {
			return nil
		}
		upTo, ok, err := oldestToFree(ctx, tx, "SELECT at, length(data) FROM previews ORDER BY at", bytes-bound/10*trimTo)
		if err != nil || !ok {
			return err
		}
		if _, derr := tx.ExecContext(ctx, "DELETE FROM previews WHERE at <= ?", upTo); derr != nil {
			return fmt.Errorf("clientstore: trim the oldest previews: %w", derr)
		}
		floor, err := counter(ctx, tx, previewFloorKey)
		if err != nil {
			return err
		}
		return putCounter(ctx, tx, previewFloorKey, max(floor, upTo+1))
	})
}
