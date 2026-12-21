package sealeddb_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3"

	"github.com/EugeneShtoka/kith/internal/sealeddb"
)

// A store whose SQLite runs out of memory never panics out of a call, and keeps
// answering after it: the connection the call ran on is dropped, not kept taken. A call
// that may have changed data answers the error; one that changed nothing (a statement
// prepared, an argument bound) is run again on a fresh connection. The calls are each way into SQLite that
// can run out of memory here: rows stepped (a query, a single row), a statement run
// with and without arguments, outside and inside a transaction, one prepared, and an
// argument bound.
func TestAStoreOutOfMemoryFailsTheCallAndKeepsAnswering(t *testing.T) {
	t.Parallel()
	// group_concat over the table builds one value of about 10 MB, more than the
	// connection's 4 MB.
	const huge = "SELECT length(group_concat(v)) FROM t"
	cases := []struct {
		name string
		call func(ctx context.Context, db *sql.DB) error
		// retried is a call that changed nothing, run again on a fresh connection with
		// its own memory, where it succeeds.
		retried bool
	}{
		{"rows stepped", func(ctx context.Context, db *sql.DB) error {
			rows, err := db.QueryContext(ctx, "SELECT v FROM t ORDER BY random()")
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
			}
			return rows.Err()
		}, false},
		{"a single row", func(ctx context.Context, db *sql.DB) error {
			var n int
			return db.QueryRowContext(ctx, huge).Scan(&n)
		}, false},
		{"a statement", func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx, "CREATE TABLE w AS "+huge)
			return err
		}, false},
		{"a statement with arguments", func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx, "INSERT INTO u SELECT length(group_concat(v)) + ? FROM t", 1)
			return err
		}, false},
		{"a statement too big to prepare", func(ctx context.Context, db *sql.DB) error {
			var n int
			return db.QueryRowContext(ctx, "SELECT 1 WHERE 1 IN (1"+strings.Repeat(",1", 1000000)+")").Scan(&n)
		}, true},
		{"an argument too big to bind", func(ctx context.Context, db *sql.DB) error {
			var n int
			return db.QueryRowContext(ctx, "SELECT length(?)", strings.Repeat("x", 8<<20)).Scan(&n)
		}, true},
		{"a statement in a transaction", func(ctx context.Context, db *sql.DB) error {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback() }()
			if _, err := tx.ExecContext(ctx, "CREATE TABLE w AS "+huge); err != nil {
				return err
			}
			return tx.Commit()
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := smallStore(t)
			panicked, err := callNoPanic(t.Context(), db, tc.call)
			switch {
			case panicked != nil:
				t.Errorf("the call panicked: %v", panicked)
			case tc.retried && err != nil:
				t.Errorf("the call answered %v, want it run again on a fresh connection", err)
			case !tc.retried && (err == nil || !strings.Contains(err.Error(), "out of memory")):
				t.Errorf("the call answered %v, want SQLite out of memory", err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var n int
			if err := db.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&n); err != nil || n != rowsInT {
				t.Fatalf("after it the store answered %d, %v; want %d rows", n, err, rowsInT)
			}
			if inUse := db.Stats().InUse; inUse != 0 {
				t.Errorf("%d connections still taken", inUse)
			}
		})
	}
}

// rowsInT is how many rows smallStore's table holds, about 10 MB in all.
const rowsInT = 50000

// smallStore is a store of one connection with 4 MB of SQLite memory, its table t
// holding more than that, and an empty table u.
func smallStore(t *testing.T) *sql.DB {
	t.Helper()
	ctx := sqlite3.WithMaxMemory(t.Context(), 4<<20) // the first connection's, opened by OpenWith
	db, err := sealeddb.OpenWith(ctx, filepath.Join(t.TempDir(), "store.db"), key(1), sealeddb.Setup{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	fill := fmt.Sprintf(`CREATE TABLE t AS WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d)
		SELECT hex(randomblob(100)) AS v FROM n`, rowsInT)
	if _, err := db.ExecContext(ctx, fill); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE u (n INTEGER)"); err != nil {
		t.Fatal(err)
	}
	return db
}

// callNoPanic is what call panicked with, or its error.
func callNoPanic(ctx context.Context, db *sql.DB, call func(context.Context, *sql.DB) error) (panicked any, err error) {
	defer func() { panicked = recover() }()
	return nil, call(ctx, db)
}

// A connection SQLite has too little memory to open fails the open with an error, not
// a panic.
func TestAStoreTooSmallToOpenSaysSo(t *testing.T) {
	t.Parallel()
	ctx := sqlite3.WithMaxMemory(t.Context(), 1<<20)
	var err error
	panicked, _ := callNoPanic(ctx, nil, func(ctx context.Context, _ *sql.DB) error {
		_, err = sealeddb.OpenWith(ctx, filepath.Join(t.TempDir(), "store.db"), key(1), sealeddb.Setup{})
		return nil
	})
	if panicked != nil {
		t.Fatalf("the open panicked: %v", panicked)
	}
	if err == nil || !strings.Contains(err.Error(), "out of memory") {
		t.Errorf("the open answered %v, want SQLite out of memory", err)
	}
}
