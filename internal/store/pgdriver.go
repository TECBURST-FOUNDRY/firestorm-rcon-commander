// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
)

// lockWait is how long a transaction waits for the writer lock on PostgreSQL, like SQLite's busy_timeout.
const lockWait = 5 * time.Second

// The deadlines of a database that does not answer. A call whose context has none gets one, so a database that
// takes the connection and stays silent turns into an error (503) after this long, never into a hang. A long job
// (copy, schema creation, retention) passes a context with a longer deadline of its own, and that one is kept.
//
// They are variables so that a test can make them short.
var (
	// stmtTimeout is the deadline of a statement (or of reading its rows) without one of its own.
	stmtTimeout = 10 * time.Second
	// txTimeout is the deadline of a transaction without one: the statements in it each have their own, this one
	// bounds the whole and the commit.
	txTimeout = 30 * time.Second
)

// idleTxTimeout is how long the server keeps a transaction that does nothing (idle_in_transaction_session_timeout):
// when the connection of a transaction is cut off without the server noticing, the transaction would hold the writer
// lock for as long as the server's keepalive takes, and every other transaction would fail with 55P03 meanwhile.
// It is a SET LOCAL beside lock_timeout, not a start-up parameter, which a connection pooler may refuse.
var idleTxTimeout = 60 * time.Second

// connectTimeout is the deadline of a connection attempt when the URL sets none (connect_timeout).
const connectTimeout = 5 * time.Second

// unavail makes a deadline error the database not answering: it wraps ErrUnavailable around it (the error still is
// context.DeadlineExceeded). A bare deadline is also what a game server that took too long gives, and the API must be
// able to tell the two apart (errors.Is(err, ErrUnavailable) first).
func unavail(err error) error {
	if err != nil && errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, ErrUnavailable) {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return err
}

// withDeadline gives ctx the default deadline d unless it has one.
func withDeadline(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}

// pgConnector wraps pgx's connector: the connections it makes speak SQLite's placeholder style, and a connect
// failure is reported with host, port, database and user only (what pgx puts in its own errors is not ours to log).
type pgConnector struct {
	inner driver.Connector
	desc  connDesc
	// txLock is the query that takes the writer lock of this database and schema.
	txLock string
	// lost, when set and true, refuses every write (ErrLockLost): the commander's instance lock is gone.
	lost *atomic.Bool
	// down, when set and true, fails every statement and every new connection at once (ErrDown).
	down *atomic.Bool
}

func (c *pgConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if c.down != nil && c.down.Load() {
		return nil, ErrDown
	}
	conn, err := c.inner.Connect(ctx)
	if err != nil {
		return nil, c.desc.describe(err)
	}
	sc, ok := conn.(*stdlib.Conn)
	if !ok { // cannot happen: pgx's connector makes its own conn type
		conn.Close()
		return nil, errors.New("store: unexpected PostgreSQL driver connection type")
	}
	return &pgConn{Conn: sc, txLock: c.txLock, lost: c.lost, down: c.down}, nil
}

func (c *pgConnector) Driver() driver.Driver { return c.inner.Driver() }

// pgConn is a pgx connection that takes queries written for SQLite: "?" and "?N" markers become "$n", a bool
// argument is 0 or 1 (every flag column is a BIGINT), and every transaction starts by taking the writer lock.
// Everything else is pgx's own. Every optional database/sql/driver interface *stdlib.Conn has is passed on
// (TestPgConnKeepsDriverInterfaces).
type pgConn struct {
	*stdlib.Conn
	txLock string
	lost   *atomic.Bool
	down   *atomic.Bool
}

// refuseDown is ErrDown while the database is known not to answer: reads fail at once too, so that callers do not
// queue up behind the deadline of the ones before them. What lives in memory (bans, roles) does not ask the database.
func (c *pgConn) refuseDown() error {
	if c.down != nil && c.down.Load() {
		return ErrDown
	}
	return nil
}

// refuseWrite is ErrLockLost while the instance lock is lost.
func (c *pgConn) refuseWrite() error {
	if c.lost != nil && c.lost.Load() {
		return ErrLockLost
	}
	return nil
}

// isWrite says whether a statement changes data: the statements of this program start with the verb.
func isWrite(query string) bool {
	q := strings.TrimLeft(query, " \t\r\n")
	if len(q) < 6 {
		return false
	}
	switch strings.ToUpper(q[:6]) {
	case "INSERT", "UPDATE", "DELETE":
		return true
	}
	return false
}

func (c *pgConn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *pgConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if err := c.refuseDown(); err != nil {
		return nil, err
	}
	ctx, cancel := withDeadline(ctx, stmtTimeout)
	defer cancel()
	st, err := c.Conn.PrepareContext(ctx, rewritePlaceholders(query))
	if err != nil {
		return nil, unavail(err)
	}
	return &pgStmt{Stmt: st.(*stdlib.Stmt), conn: c, write: isWrite(query)}, nil
}

func (c *pgConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if err := c.refuseDown(); err != nil {
		return nil, err
	}
	if err := c.refuseWrite(); err != nil {
		return nil, err
	}
	ctx, cancel := withDeadline(ctx, stmtTimeout)
	defer cancel()
	res, err := c.Conn.ExecContext(ctx, rewritePlaceholders(query), args)
	return res, unavail(err)
}

func (c *pgConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if err := c.refuseDown(); err != nil {
		return nil, err
	}
	if isWrite(query) { // INSERT ... RETURNING
		if err := c.refuseWrite(); err != nil {
			return nil, err
		}
	}
	ctx, cancel := withDeadline(ctx, stmtTimeout)
	rows, err := c.Conn.QueryContext(ctx, rewritePlaceholders(query), args)
	if err != nil {
		cancel()
		return nil, unavail(err)
	}
	return &pgRows{Rows: rows.(*stdlib.Rows), cancel: cancel}, nil
}

// Ping is bounded like a statement.
func (c *pgConn) Ping(ctx context.Context) error {
	if err := c.refuseDown(); err != nil {
		return err
	}
	ctx, cancel := withDeadline(ctx, stmtTimeout)
	defer cancel()
	return unavail(c.Conn.Ping(ctx))
}

// ResetSession runs when the pool hands the connection out again: pgx pings an idle one there, with the caller's
// context, which may have no deadline.
func (c *pgConn) ResetSession(ctx context.Context) error {
	if err := c.refuseDown(); err != nil {
		return err
	}
	ctx, cancel := withDeadline(ctx, stmtTimeout)
	defer cancel()
	return unavail(c.Conn.ResetSession(ctx))
}

// pgRows ends the deadline of the query when the rows are closed: pgx reads them from the network until then.
type pgRows struct {
	*stdlib.Rows
	cancel context.CancelFunc
}

// Next wraps a deadline that ends while the rows are read.
func (r *pgRows) Next(dest []driver.Value) error { return unavail(r.Rows.Next(dest)) }

func (r *pgRows) Close() error {
	err := r.Rows.Close()
	r.cancel()
	return err
}

// pgStmt is a prepared statement whose runs get the same deadlines (the statement is already rewritten).
type pgStmt struct {
	*stdlib.Stmt
	conn  *pgConn
	write bool
}

func (s *pgStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if err := s.conn.refuseDown(); err != nil {
		return nil, err
	}
	if err := s.conn.refuseWrite(); err != nil {
		return nil, err
	}
	ctx, cancel := withDeadline(ctx, stmtTimeout)
	defer cancel()
	res, err := s.Stmt.ExecContext(ctx, args)
	return res, unavail(err)
}

func (s *pgStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if err := s.conn.refuseDown(); err != nil {
		return nil, err
	}
	if s.write {
		if err := s.conn.refuseWrite(); err != nil {
			return nil, err
		}
	}
	ctx, cancel := withDeadline(ctx, stmtTimeout)
	rows, err := s.Stmt.QueryContext(ctx, args)
	if err != nil {
		cancel()
		return nil, unavail(err)
	}
	return &pgRows{Rows: rows.(*stdlib.Rows), cancel: cancel}, nil
}

func (c *pgConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

// pgTx ends the deadline of the transaction with it. A commit after the instance lock was found lost is refused (the
// transaction is rolled back): a second commander may hold the lock by then. What remains is the time between the loss
// and its detection (lockPing plus lockPingTimeout, 8 seconds): a transaction that commits in that window is not
// stopped (docs/database.md).
type pgTx struct {
	driver.Tx
	cancel context.CancelFunc
	lost   *atomic.Bool
}

func (t *pgTx) Commit() error {
	defer t.cancel()
	if t.lost != nil && t.lost.Load() {
		t.Tx.Rollback()
		return ErrLockLost
	}
	return unavail(t.Tx.Commit())
}
func (t *pgTx) Rollback() error { defer t.cancel(); return unavail(t.Tx.Rollback()) }

// BeginTx starts the transaction and takes the writer lock of the database (pg_advisory_xact_lock, released with
// the transaction): SQLite lets one writer in at a time and the code relies on it. The wait ends after lockWait.
// A transaction without a deadline of its own gets txTimeout (its commit too).
func (c *pgConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if err := c.refuseDown(); err != nil {
		return nil, err
	}
	if err := c.refuseWrite(); err != nil { // every transaction of this program writes, or must see what a writer sees
		return nil, err
	}
	ctx, cancel := withDeadline(ctx, txTimeout)
	tx, err := c.Conn.BeginTx(ctx, opts)
	if err != nil {
		cancel()
		return nil, unavail(err)
	}
	pc := c.Conn.Conn()
	if _, err := pc.Exec(ctx, fmt.Sprintf(`SET LOCAL lock_timeout = '%dms'; SET LOCAL idle_in_transaction_session_timeout = '%dms'`,
		lockWait.Milliseconds(), idleTxTimeout.Milliseconds())); err != nil {
		tx.Rollback()
		cancel()
		return nil, unavail(err)
	}
	if _, err := pc.Exec(ctx, c.txLock); err != nil {
		tx.Rollback()
		cancel()
		return nil, unavail(err)
	}
	return &pgTx{Tx: tx, cancel: cancel, lost: c.lost}, nil
}

// CheckNamedValue turns a bool into 0 or 1; pgx takes every other value as it is.
func (c *pgConn) CheckNamedValue(nv *driver.NamedValue) error {
	switch v := nv.Value.(type) {
	case bool:
		nv.Value = boolInt(v)
	case *bool:
		if v != nil {
			nv.Value = boolInt(*v)
		}
	case driver.Valuer: // sql.NullBool and friends
		if dv, err := v.Value(); err == nil {
			if b, ok := dv.(bool); ok {
				nv.Value = boolInt(b)
			}
		}
	}
	return c.Conn.CheckNamedValue(nv)
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
