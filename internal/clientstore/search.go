package clientstore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Search asks the messages held what kithd's cache asks its own (internal/db's
// searchQuery): its terms, its filters, its rooms, newest first.
type Search struct {
	// Match is the terms as an FTS5 MATCH expression (domain.MatchQuery); "" searches by
	// the filters alone.
	Match string
	// Rooms are the rooms searched, or every room with AllRooms; none and not all is none.
	Rooms    []string
	AllRooms bool
	// Profile, when named, narrows the rooms to those its last set holds.
	Profile string
	// Sender is a fragment of the sender's ID or name; Senders, when not nil, the IDs
	// to keep, none being no one.
	Sender  string
	Senders []string
	// Mentioned keeps the messages naming the account; File, those with an attachment.
	Mentioned, File bool
	// Tracked keeps the bodies holding one of Words, a superset the caller narrows
	// again; none tracked matches nothing.
	Tracked bool
	Words   []string
	// Since and Until bound the messages' times, the zero time leaving a side open.
	Since, Until time.Time
	// Hidden is the senders left out, as kithd leaves out whom the profile hides.
	Hidden []string
	// Starred, when not nil, is the starred messages to keep, none being none.
	Starred []Star
	Limit   int
	// Start and End bracket each match in a hit's Snippet, Tokens long.
	Start, End string
	Tokens     int
}

// Star is one starred message, by its room and event.
type Star struct {
	Room, Event string
}

// Hit is a message a search found, and the excerpt of it the search matched: the body
// when it asked no terms.
type Hit struct {
	Message []byte
	Snippet string
}

// Search finds the messages held, not redacted, that s matches, newest first.
func (st *Store) Search(ctx context.Context, s Search) ([]Hit, error) {
	if !s.AllRooms && len(s.Rooms) == 0 {
		return nil, nil
	}
	where, args, ok := s.where()
	if !ok {
		return nil, nil
	}
	var query string
	if s.Match == "" {
		query = `SELECT m.message, m.body FROM messages m WHERE m.redacted = 0` + where + newestFirst + ` LIMIT ?`
		args = append(args, s.Limit)
	} else {
		// As kithd's: the page first, then its excerpts, so a common word is not excerpted
		// in every row it matches.
		query = `WITH page AS MATERIALIZED (
			  SELECT m.rowid AS id FROM messages_fts f JOIN messages m ON m.rowid = f.rowid
			   WHERE messages_fts MATCH ? AND m.redacted = 0` + where + newestFirst + ` LIMIT ?),
			excerpt AS MATERIALIZED (
			  SELECT rowid AS id, snippet(messages_fts, 0, ?, ?, '…', ?) AS snippet FROM messages_fts
			   WHERE messages_fts MATCH ? AND +rowid IN (SELECT id FROM page))
			SELECT m.message, e.snippet FROM excerpt e CROSS JOIN messages m ON m.rowid = e.id` + newestFirst
		args = append(append([]any{s.Match}, args...), s.Limit, s.Start, s.End, s.Tokens, s.Match)
	}
	rows, err := st.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("clientstore: search: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var hits []Hit
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.Message, &h.Snippet); err != nil {
			return nil, fmt.Errorf("clientstore: search: %w", err)
		}
		hits = append(hits, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("clientstore: search: %w", err)
	}
	return hits, nil
}

// where is s's conditions on messages m after the terms, and their values; false when
// they match nothing.
func (s Search) where() (string, []any, bool) {
	sql, args := scope(s.Rooms, s.AllRooms, s.Profile, s.Hidden)
	if s.Sender != "" {
		like := "%" + escapeLike(s.Sender) + "%"
		sql += ` AND (m.sender LIKE ? ESCAPE '\' OR m.sender_name LIKE ? ESCAPE '\')`
		args = append(args, like, like)
	}
	if s.Senders != nil { // none is IN (), which matches nothing
		sql += " AND m.sender IN (" + marks(len(s.Senders)) + ")"
		for _, id := range s.Senders {
			args = append(args, id)
		}
	}
	if s.Mentioned {
		sql += " AND m.mentioned = 1"
	}
	if s.File {
		sql += " AND m.file = 1"
	}
	if s.Tracked {
		var likes []string
		for _, w := range s.Words {
			if needle := strings.Trim(strings.TrimSpace(w), "*"); needle != "" {
				likes = append(likes, `m.body LIKE ? ESCAPE '\'`)
				args = append(args, "%"+escapeLike(needle)+"%")
			}
		}
		if len(likes) == 0 {
			return "", nil, false
		}
		sql += " AND (" + strings.Join(likes, " OR ") + ")"
	}
	if s.Starred != nil {
		if len(s.Starred) == 0 {
			return "", nil, false
		}
		// One JSON value, not a variable each: SQLite binds at most 32,766.
		sql += ` AND EXISTS (SELECT 1 FROM rooms r, json_each(?) j
			WHERE r.id = m.room AND r.room = j.value->>0 AND m.event = j.value->>1)`
		pairs := make([][2]string, 0, len(s.Starred))
		for _, st := range s.Starred {
			pairs = append(pairs, [2]string{st.Room, st.Event})
		}
		args = append(args, jsonPairs(pairs))
	}
	if !s.Since.IsZero() {
		sql += " AND m.at >= ?"
		args = append(args, s.Since.UnixMilli())
	}
	if !s.Until.IsZero() {
		sql += " AND m.at < ?"
		args = append(args, s.Until.UnixMilli())
	}
	return sql, args, true
}

// scope is the condition keeping messages m to rooms (or all), to those profile's last
// set holds when it is named, and to senders not hidden.
func scope(rooms []string, all bool, profile string, hidden []string) (string, []any) {
	var (
		sql  string
		args []any
	)
	if !all {
		sql += " AND m.room IN (SELECT id FROM rooms WHERE room IN (" + marks(len(rooms)) + "))"
		for _, r := range rooms {
			args = append(args, r)
		}
	}
	if profile != "" {
		sql += " AND m.room IN (SELECT room FROM sets WHERE profile = ?)"
		args = append(args, profile)
	}
	if len(hidden) > 0 {
		sql += " AND m.sender NOT IN (SELECT value FROM json_each(?))"
		args = append(args, jsonList(hidden))
	}
	return sql, args
}

// Sender is someone who wrote in the rooms asked, and the name on their newest message.
type Sender struct {
	ID, Name string
}

// Senders is who wrote in rooms (or all), narrowed to profile's when it is named,
// hidden left out, as kithd's cache ranks them: who wrote most first, then who wrote
// last; limit 0 is all.
func (st *Store) Senders(ctx context.Context, rooms []string, all bool, profile string, hidden []string, limit int) ([]Sender, error) {
	if !all && len(rooms) == 0 {
		return nil, nil
	}
	where, args := scope(rooms, all, profile, hidden)
	query := ranked(where)
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := st.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("clientstore: senders: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Sender
	for rows.Next() {
		var s Sender
		if err := rows.Scan(&s.ID, &s.Name); err != nil {
			return nil, fmt.Errorf("clientstore: senders: %w", err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("clientstore: senders: %w", err)
	}
	return out, nil
}

// ranked is the senders of the messages where keeps (scope's), ranked, each with the
// name on their newest.
func ranked(where string) string {
	return `WITH said AS (SELECT m.sender, m.sender_name, m.at, m.ord FROM messages m WHERE m.sender <> ''` + where + `)
		SELECT g.sender, (SELECT n.sender_name FROM said n WHERE n.sender = g.sender ORDER BY n.at DESC, n.ord DESC LIMIT 1)
		  FROM said g GROUP BY g.sender ORDER BY count(*) DESC, max(g.at) DESC`
}

// jsonList is ids as JSON text, for json_each.
func jsonList(ids []string) string { return jsonText(json.Marshal(ids)) }

// jsonPairs is pairs as JSON text, for json_each.
func jsonPairs(pairs [][2]string) string { return jsonText(json.Marshal(pairs)) }

// jsonText is what json.Marshal gave as text. Its error is unreachable for strings;
// were it not, the empty text has json_each fail the search rather than match all.
func jsonText(b []byte, err error) string {
	if err != nil {
		return ""
	}
	return string(b)
}

// marks is "?, ?, ?" for n values.
func marks(n int) string { return strings.TrimSuffix(strings.Repeat("?, ", n), ", ") }

// escapeLike escapes LIKE's wildcards, for ESCAPE '\'.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(s)
}
