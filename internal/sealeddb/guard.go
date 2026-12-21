package sealeddb

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"

	"github.com/ncruces/go-sqlite3"
	sqlitedriver "github.com/ncruces/go-sqlite3/driver"
)

// The driver panics when SQLite runs out of memory (a connection has 256 MB, its
// temporary tables and sorts included, as dsn keeps them in memory). database/sql
// hands a connection back only when the driver's call returns, so a panic out of one
// keeps it taken for good: after a step runs out of memory, closing its rows panics
// again (the reset reports the step's failure), and a store of one connection stops
// answering until the process restarts. The guarded types keep that panic inside the
// driver, answering it as an error. A call that changed nothing, or only ends
// something, answers errOutOfMemoryBadConn, a bad connection to database/sql, which
// closes it and opens a fresh one, retrying the call on that. One that may have changed
// data (a statement run, rows read) answers errOutOfMemory, never retried: an Exec of
// several statements may have committed the first.

// errOutOfMemory is a call SQLite ran out of memory in.
var errOutOfMemory = errors.New("sealeddb: SQLite ran out of memory")

// errOutOfMemoryBadConn is errOutOfMemory where the connection is to be dropped.
var errOutOfMemoryBadConn = fmt.Errorf("%w: %w", errOutOfMemory, driver.ErrBadConn)

// oomPanic is what the driver panics with when SQLite runs out of memory.
const oomPanic = "sqlite3: out of memory"

// guard, deferred, answers as in err for the driver's out-of-memory panic; any other
// panic goes on.
func guard(err *error, as error) {
	p := recover()
	if p == nil {
		return
	}
	if e, ok := p.(error); ok && e.Error() == oomPanic {
		*err = as
		return
	}
	panic(p)
}

// sqliteConn is what the driver's connections offer database/sql.
type sqliteConn interface {
	sqlitedriver.Conn
	driver.ExecerContext
	driver.NamedValueChecker
	driver.Validator
	driver.SessionResetter
}

// sqliteStmt is what the driver's statements offer database/sql.
type sqliteStmt interface {
	driver.Stmt
	driver.StmtExecContext
	driver.StmtQueryContext
	driver.NamedValueChecker
}

// sqliteRows is what the driver's rows offer database/sql (and, with Go 1.27,
// driver.RowsColumnScanner: guardRows).
type sqliteRows interface {
	driver.Rows
	driver.RowsColumnTypeDatabaseTypeName
	driver.RowsColumnTypeNullable
	driver.RowsColumnTypeScanType
}

// guardedConnector opens the driver's connections guarded, running init on each.
type guardedConnector struct {
	driver.Connector
	init func(*sqlite3.Conn) error
}

func (g guardedConnector) Connect(ctx context.Context) (_ driver.Conn, err error) {
	var conn guardedConn
	defer func() {
		if err != nil && conn.sqliteConn != nil {
			_ = conn.Close()
		}
	}()
	defer guard(&err, errOutOfMemory)
	c, err := g.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	conn = guardedConn{c.(sqliteConn)}
	if g.init != nil {
		if err := g.init(conn.Raw()); err != nil {
			return nil, err
		}
	}
	return conn, nil
}

// guardedConn leaves Prepare and Begin to the driver: database/sql calls PrepareContext
// and BeginTx.
type guardedConn struct{ sqliteConn }

func (c guardedConn) PrepareContext(ctx context.Context, query string) (_ driver.Stmt, err error) {
	defer guard(&err, errOutOfMemoryBadConn)
	s, err := c.sqliteConn.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	return guardedStmt{s.(sqliteStmt)}, nil
}

func (c guardedConn) BeginTx(ctx context.Context, opts driver.TxOptions) (_ driver.Tx, err error) {
	defer guard(&err, errOutOfMemoryBadConn)
	tx, err := c.sqliteConn.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return guardedTx{tx}, nil
}

func (c guardedConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (_ driver.Result, err error) {
	defer guard(&err, errOutOfMemory)
	return c.sqliteConn.ExecContext(ctx, query, args)
}

func (c guardedConn) Close() (err error) {
	defer guard(&err, errOutOfMemoryBadConn)
	return c.sqliteConn.Close()
}

type guardedTx struct{ driver.Tx }

func (t guardedTx) Commit() (err error) {
	defer guard(&err, errOutOfMemoryBadConn)
	return t.Tx.Commit()
}

func (t guardedTx) Rollback() (err error) {
	defer guard(&err, errOutOfMemoryBadConn)
	return t.Tx.Rollback()
}

type guardedStmt struct{ sqliteStmt }

func (s guardedStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (_ driver.Result, err error) {
	defer guard(&err, errOutOfMemory)
	return s.sqliteStmt.ExecContext(ctx, args)
}

func (s guardedStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (_ driver.Rows, err error) {
	defer guard(&err, errOutOfMemoryBadConn)
	r, err := s.sqliteStmt.QueryContext(ctx, args)
	if err != nil {
		return nil, err
	}
	return guardRows(r.(sqliteRows)), nil
}

func (s guardedStmt) Close() (err error) {
	defer guard(&err, errOutOfMemoryBadConn)
	return s.sqliteStmt.Close()
}

type guardedRows struct{ sqliteRows }

func (r guardedRows) Next(dest []driver.Value) (err error) {
	defer guard(&err, errOutOfMemory)
	return r.sqliteRows.Next(dest)
}

func (r guardedRows) Close() (err error) {
	defer guard(&err, errOutOfMemoryBadConn)
	return r.sqliteRows.Close()
}
