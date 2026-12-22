// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package storetest opens test databases. Tests only.
//
// On SQLite (the default) it migrates one template database per test package: running every migration costs about
// 120 ms per database under -race, a file copy a fraction of that. With PANEL_TEST_DATABASE_URL set the same tests
// run on PostgreSQL: every directory gets its own schema in that database (the same directory opened again gets
// the same schema) and Run drops them at the end. `make go-test-postgres` does that.
//
// Every store opened here can be made to fail (Fail, FailTable): the tests of the fail-closed rules use it.
package storetest

import (
	"context"
	"crypto/sha256"
	"database/sql/driver"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// EnvURL is the environment variable that switches the suite to PostgreSQL.
const EnvURL = "PANEL_TEST_DATABASE_URL"

var (
	template []byte // the migrated SQLite database

	mu      sync.Mutex
	schemas []string // PostgreSQL schemas made by this process
)

// PostgresURL is the URL of the test database ("" = the suite runs on SQLite).
func PostgresURL() string { return os.Getenv(EnvURL) }

// OnPostgres reports whether the suite runs on PostgreSQL.
func OnPostgres() bool { return PostgresURL() != "" }

// SkipOnPostgres skips a test that opens the SQLite file itself or tests SQLite only.
func SkipOnPostgres(t testing.TB, reason string) {
	t.Helper()
	if OnPostgres() {
		t.Skip("SQLite only: " + reason)
	}
}

// Run is the body of a package's TestMain: it prepares the databases and runs the tests.
//
//	func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }
func Run(m *testing.M) int {
	if OnPostgres() {
		code := m.Run()
		mu.Lock()
		names := schemas
		mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := store.DropSchemas(ctx, PostgresURL(), names); err != nil {
			fmt.Fprintln(os.Stderr, "storetest: could not drop the test schemas:", err)
		}
		return code
	}
	dir, err := os.MkdirTemp("", "rcon-template-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	st, err := store.Open(dir)
	if err != nil {
		panic(err)
	}
	if err := st.Close(); err != nil { // closing the last connection checkpoints the WAL into the file
		panic(err)
	}
	if template, err = os.ReadFile(filepath.Join(dir, "panel.db")); err != nil {
		panic(err)
	}
	return m.Run()
}

// Open is store.Open for a test. On SQLite a directory with no database gets a copy of the migrated template
// first (without Run, no TestMain, it is store.Open); on PostgreSQL the directory selects a schema.
func Open(dir string) (*store.Store, error) {
	f := &faults{}
	if OnPostgres() {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		name := schemaOf(dir)
		mu.Lock()
		known := false
		for _, s := range schemas {
			known = known || s == name
		}
		if !known {
			schemas = append(schemas, name)
		}
		mu.Unlock()
		st, err := store.OpenPostgres(context.Background(), store.PostgresOptions{URL: PostgresURL(), Schema: name,
			MaxConns: 4, IdleTime: time.Second, Wrap: f.wrap})
		if err != nil {
			return nil, err
		}
		registry.Store(st, f)
		return st, nil
	}
	path := filepath.Join(dir, "panel.db")
	if template != nil {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, err
			}
			if err := os.WriteFile(path, template, 0o600); err != nil {
				return nil, err
			}
		}
	}
	st, err := store.OpenWrapped(dir, f.wrap)
	if err != nil {
		return nil, err
	}
	registry.Store(st, f)
	return st, nil
}

// DatabaseURL is the URL that reaches the database of a test directory the way the program's own flags do: "" on
// SQLite (the directory holds the file), on PostgreSQL the test database with the schema of the directory as search
// path. The schema exists once Open was called for the directory.
func DatabaseURL(dir string) string {
	url := PostgresURL()
	if url == "" {
		return ""
	}
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	return url + sep + "search_path=" + schemaOf(dir)
}

// schemaOf is the schema of a test directory: process and directory, so parallel packages never meet.
func schemaOf(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return fmt.Sprintf("t%d_%s", os.Getpid(), hex.EncodeToString(sum[:])[:12])
}

var registry sync.Map // *store.Store -> *faults

// ErrInjected is what a failing statement returns.
var ErrInjected = fmt.Errorf("storetest: injected database failure: %w", store.ErrUnavailable)

type faults struct {
	mu    sync.Mutex
	match func(query string) bool
	// nth > 0: only the nth statement match accepts fails (seen counts them); 0: every one
	nth, seen int
	// hang: statements it accepts wait on gate (a database that accepts and never answers)
	hang func(query string) bool
	gate chan struct{}
	// rows: the result of a statement it accepts breaks after rowsAfter rows (a connection lost while reading)
	rows      func(query string) bool
	rowsAfter int
	// commit: a transaction commits, and the answer is lost (the caller gets ErrInjected and cannot know)
	commit bool
}

func (f *faults) check(q string) error { return f.checkCtx(context.Background(), q) }

// checkCtx is check for a statement with a context: a hung statement ends when its context does, as one that carries
// a deadline does on a real driver (the deadline is the caller's, the driver's own, or none).
func (f *faults) checkCtx(ctx context.Context, q string) error {
	f.mu.Lock()
	if f.hang != nil && f.hang(q) {
		gate := f.gate
		f.mu.Unlock()
		select {
		case <-gate:
			return ErrInjected
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer f.mu.Unlock()
	if f.match == nil || !f.match(q) {
		return nil
	}
	f.seen++
	if f.nth > 0 && f.seen != f.nth {
		return nil
	}
	return ErrInjected
}

// Fail makes every statement of st that match accepts fail with ErrInjected, until the test ends. A transaction
// start is the statement "BEGIN". match sees the text the program wrote (SQLite style, with "?"); it is called from
// any goroutine.
func Fail(t testing.TB, st *store.Store, match func(query string) bool) {
	t.Helper()
	FailNth(t, st, 0, match)
}

// FailNth is Fail for the nth statement match accepts, counted from this call (1 = the next one): that one
// statement fails, the others before and after it run. n = 0 fails every one.
func FailNth(t testing.TB, st *store.Store, n int, match func(query string) bool) {
	t.Helper()
	v, ok := registry.Load(st)
	if !ok {
		t.Fatal("storetest.Fail: the store was not opened by storetest.Open")
	}
	f := v.(*faults)
	f.mu.Lock()
	f.match, f.nth, f.seen = match, n, 0
	f.mu.Unlock()
	t.Cleanup(func() { Heal(st) })
}

// FailNthTable fails the nth statement that names one of the tables (as a whole word), only that one.
func FailNthTable(t testing.TB, st *store.Store, n int, tables ...string) {
	t.Helper()
	re := regexp.MustCompile(`(?i)\b(` + strings.Join(tables, "|") + `)\b`)
	FailNth(t, st, n, func(q string) bool { return re.MatchString(q) })
}

// Hang makes every statement that match accepts wait, as a database does that takes the connection and never
// answers. The returned function lets them go (they then fail with ErrInjected); the test's end does it too. A statement
// whose context ends while it waits fails with the context's error, as with a driver that honours deadlines.
func Hang(t testing.TB, st *store.Store, match func(query string) bool) (release func()) {
	t.Helper()
	v, ok := registry.Load(st)
	if !ok {
		t.Fatal("storetest.Hang: the store was not opened by storetest.Open")
	}
	f := v.(*faults)
	gate := make(chan struct{})
	f.mu.Lock()
	f.hang, f.gate = match, gate
	f.mu.Unlock()
	var once sync.Once
	release = func() {
		once.Do(func() {
			f.mu.Lock()
			f.hang = nil
			f.mu.Unlock()
			close(gate)
		})
	}
	t.Cleanup(release)
	return release
}

// FailRows makes the result of every statement that match accepts break after n rows: the statement itself works,
// reading its rows ends with ErrInjected (the connection is lost in the middle of a read).
func FailRows(t testing.TB, st *store.Store, n int, match func(query string) bool) {
	t.Helper()
	v, ok := registry.Load(st)
	if !ok {
		t.Fatal("storetest.FailRows: the store was not opened by storetest.Open")
	}
	f := v.(*faults)
	f.mu.Lock()
	f.rows, f.rowsAfter = match, n
	f.mu.Unlock()
	t.Cleanup(func() { Heal(st) })
}

// brokenRows ends with ErrInjected after n rows.
type brokenRows struct {
	driver.Rows
	left int
}

func (r *brokenRows) Next(dest []driver.Value) error {
	if r.left <= 0 {
		return ErrInjected
	}
	r.left--
	return r.Rows.Next(dest)
}

// wrapRows breaks the rows of a statement the faults say so.
func (f *faults) wrapRows(q string, rows driver.Rows) driver.Rows {
	f.mu.Lock()
	m, n := f.rows, f.rowsAfter
	f.mu.Unlock()
	if m != nil && m(q) {
		return &brokenRows{Rows: rows, left: n}
	}
	return rows
}

// FailCommit makes every commit of st go through and answer with ErrInjected: the outcome of the transaction is
// unknown to the caller, as when the connection breaks between the COMMIT and its answer.
func FailCommit(t testing.TB, st *store.Store) {
	t.Helper()
	v, ok := registry.Load(st)
	if !ok {
		t.Fatal("storetest.FailCommit: the store was not opened by storetest.Open")
	}
	f := v.(*faults)
	f.mu.Lock()
	f.commit = true
	f.mu.Unlock()
	t.Cleanup(func() { Heal(st) })
}

// fTx passes the transaction on and loses the answer of its commit when FailCommit says so.
type fTx struct {
	driver.Tx
	f *faults
}

func (t *fTx) Commit() error {
	err := t.Tx.Commit()
	t.f.mu.Lock()
	lose := t.f.commit
	t.f.mu.Unlock()
	if err == nil && lose {
		return ErrInjected
	}
	return err
}

// Heal stops the failing: later statements run again.
func Heal(st *store.Store) {
	if v, ok := registry.Load(st); ok {
		f := v.(*faults)
		f.mu.Lock()
		f.match, f.nth, f.seen = nil, 0, 0
		f.rows = nil
		f.commit = false
		f.mu.Unlock()
	}
}

// FailTable fails every statement that names one of the tables (as a whole word). Nothing else fails: a test of
// "the second factor lookup fails" must not be passed by an earlier query failing first.
func FailTable(t testing.TB, st *store.Store, tables ...string) {
	t.Helper()
	re := regexp.MustCompile(`(?i)\b(` + strings.Join(tables, "|") + `)\b`)
	Fail(t, st, func(q string) bool { return re.MatchString(q) })
}

// FailAll fails every statement, including the start of a transaction: the database is gone.
func FailAll(t testing.TB, st *store.Store) {
	t.Helper()
	Fail(t, st, func(string) bool { return true })
}

// wrap makes the connector inject failures.
func (f *faults) wrap(c driver.Connector) driver.Connector { return &fConnector{inner: c, f: f} }

type fConnector struct {
	inner driver.Connector
	f     *faults
}

func (c *fConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &fConn{inner: conn, f: c.f}, nil
}

func (c *fConnector) Driver() driver.Driver { return c.inner.Driver() }

// fConn passes everything on to the real connection and fails what the faults say. It implements the optional
// driver interfaces the two real drivers have.
type fConn struct {
	inner driver.Conn
	f     *faults
}

func (c *fConn) Prepare(q string) (driver.Stmt, error) {
	if err := c.f.check(q); err != nil {
		return nil, err
	}
	s, err := c.inner.Prepare(q)
	if err != nil {
		return nil, err
	}
	return &fStmt{Stmt: s, q: q, f: c.f}, nil
}

func (c *fConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	if err := c.f.checkCtx(ctx, q); err != nil {
		return nil, err
	}
	var s driver.Stmt
	var err error
	if p, ok := c.inner.(driver.ConnPrepareContext); ok {
		s, err = p.PrepareContext(ctx, q)
	} else {
		s, err = c.inner.Prepare(q)
	}
	if err != nil {
		return nil, err
	}
	return &fStmt{Stmt: s, q: q, f: c.f}, nil
}

func (c *fConn) Close() error { return c.inner.Close() }

func (c *fConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *fConn) BeginTx(ctx context.Context, o driver.TxOptions) (driver.Tx, error) {
	if err := c.f.checkCtx(ctx, "BEGIN"); err != nil {
		return nil, err
	}
	var tx driver.Tx
	var err error
	if b, ok := c.inner.(driver.ConnBeginTx); ok {
		tx, err = b.BeginTx(ctx, o)
	} else {
		tx, err = c.inner.Begin() //nolint:staticcheck // the real drivers have BeginTx
	}
	if err != nil {
		return nil, err
	}
	return &fTx{Tx: tx, f: c.f}, nil
}

func (c *fConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	if err := c.f.checkCtx(ctx, q); err != nil {
		return nil, err
	}
	e, ok := c.inner.(driver.ExecerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	return e.ExecContext(ctx, q, args)
}

func (c *fConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if err := c.f.checkCtx(ctx, q); err != nil {
		return nil, err
	}
	e, ok := c.inner.(driver.QueryerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	rows, err := e.QueryContext(ctx, q, args)
	if err != nil {
		return nil, err
	}
	pauseAfter(q)
	return c.f.wrapRows(q, rows), nil
}

func (c *fConn) Ping(ctx context.Context) error {
	if p, ok := c.inner.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}

func (c *fConn) ResetSession(ctx context.Context) error {
	if r, ok := c.inner.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	return nil
}

func (c *fConn) IsValid() bool {
	if v, ok := c.inner.(driver.Validator); ok {
		return v.IsValid()
	}
	return true
}

func (c *fConn) CheckNamedValue(nv *driver.NamedValue) error {
	if n, ok := c.inner.(driver.NamedValueChecker); ok {
		return n.CheckNamedValue(nv)
	}
	return driver.ErrSkip
}

type fStmt struct {
	driver.Stmt
	q string
	f *faults
}

func (s *fStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if err := s.f.checkCtx(ctx, s.q); err != nil {
		return nil, err
	}
	if e, ok := s.Stmt.(driver.StmtExecContext); ok {
		return e.ExecContext(ctx, args)
	}
	return s.Stmt.Exec(namedToValues(args)) //nolint:staticcheck // fallback of a driver without contexts
}

func (s *fStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if err := s.f.checkCtx(ctx, s.q); err != nil {
		return nil, err
	}
	if e, ok := s.Stmt.(driver.StmtQueryContext); ok {
		return e.QueryContext(ctx, args)
	}
	return s.Stmt.Query(namedToValues(args)) //nolint:staticcheck // fallback of a driver without contexts
}

func (s *fStmt) CheckNamedValue(nv *driver.NamedValue) error {
	if n, ok := s.Stmt.(driver.NamedValueChecker); ok {
		return n.CheckNamedValue(nv)
	}
	return driver.ErrSkip
}

func namedToValues(args []driver.NamedValue) []driver.Value {
	out := make([]driver.Value, len(args))
	for i, a := range args {
		out[i] = a.Value
	}
	return out
}
