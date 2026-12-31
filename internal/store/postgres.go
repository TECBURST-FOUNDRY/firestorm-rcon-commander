// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package store

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

// ErrUnavailable is what a failed PostgreSQL connection wraps (errors.Is): the database is not reachable.
var ErrUnavailable = errors.New("database unavailable")

// ConnectError is a failed connection to PostgreSQL. Its text names host, port, database and user and a reason
// class, never the URL, the password or what pgx or the server wrote: those can hold parts of the URL.
type ConnectError struct {
	Desc      string // "host:port, database d, user u"
	Reason    string
	Transient bool // worth retrying: the server is not there yet, restarts or is full
	ctxErr    error
	cause     error // for the log only (retryConnect): what a statement of ours failed with, never a connection attempt
}

func (e *ConnectError) Error() string {
	return fmt.Sprintf("cannot connect to PostgreSQL at %s: %s", e.Desc, e.Reason)
}

// Is makes errors.Is(err, ErrUnavailable) true; Unwrap passes on only a context error (a cancelled start).
func (e *ConnectError) Is(target error) bool { return target == ErrUnavailable }
func (e *ConnectError) Unwrap() error        { return e.ctxErr }

// connDesc is what an error text may say about a connection.
type connDesc struct{ Host, Port, Database, User string }

func (d connDesc) String() string {
	return fmt.Sprintf("%s:%s, database %q, user %q", d.Host, d.Port, d.Database, d.User)
}

// describe maps whatever pgx returned to a ConnectError.
func (d connDesc) describe(err error) error {
	if errors.Is(err, driver.ErrBadConn) {
		return err
	}
	e := &ConnectError{Desc: d.String()}
	var pe *pgconn.PgError
	var ne net.Error
	var dns *net.DNSError
	switch {
	case errors.Is(err, context.Canceled):
		e.Reason, e.ctxErr = "cancelled", context.Canceled
	case errors.As(err, &pe):
		// only the class of the server's answer, not its message
		switch pe.Code {
		case "28P01", "28000":
			e.Reason = "the server refused the user or password (SQLSTATE " + pe.Code + ")"
		case "3D000":
			e.Reason = "the database does not exist (SQLSTATE 3D000)"
		case "57P03":
			e.Reason, e.Transient = "the server is starting up (SQLSTATE 57P03)", true
		case "53300":
			e.Reason, e.Transient = "the server has no free connection (SQLSTATE 53300)", true
		case "57P01", "57P02":
			e.Reason, e.Transient = "the server is shutting down (SQLSTATE "+pe.Code+")", true
		default:
			e.Reason = "the server refused the connection (SQLSTATE " + pe.Code + ")"
		}
	case errors.Is(err, context.DeadlineExceeded):
		e.Reason, e.Transient, e.ctxErr = "timed out", true, context.DeadlineExceeded
	case errors.As(err, &dns):
		e.Reason, e.Transient = "the host name does not resolve", true
	case errors.Is(err, syscall.ECONNREFUSED):
		e.Reason, e.Transient = "connection refused", true
	case errors.As(err, &ne) && ne.Timeout():
		e.Reason, e.Transient = "timed out", true
	case errors.As(err, &ne):
		e.Reason, e.Transient = "the server cannot be reached", true
	case strings.Contains(strings.ToLower(err.Error()), "tls"):
		e.Reason = "the TLS handshake failed (check sslmode and the server certificate)"
	default:
		e.Reason, e.Transient = "the connection failed", true
	}
	return e
}

// IsConnectError reports whether err is a failed connection (ConnectError).
func IsConnectError(err error) bool {
	var ce *ConnectError
	return errors.As(err, &ce)
}

// isTimeout reports whether err is a deadline or a network timeout.
func isTimeout(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout())
}

// IsTransient reports whether err is a connection failure that may pass (the server is starting, restarts or is
// full): the start retries those.
func IsTransient(err error) bool {
	var ce *ConnectError
	return errors.As(err, &ce) && ce.Transient
}

// pgState is what a PostgreSQL Store knows about its database.
type pgState struct {
	cfg  *pgx.ConnConfig
	desc connDesc
	// instance is the dedicated connection holding the one-commander-per-database lock.
	mu       sync.Mutex
	instance *pgx.Conn
	// session identifies the lock connection on the server: after the connection is lost, the old session may still
	// hold the lock on the server's side, and a lock held by our own old session is ours to end.
	session lockSession
	// tried are the sessions of this process that asked for the lock since it was last known to be held: one of them
	// may have got it although its answer never arrived, and is ours to end as well.
	tried []lockSession
	// holderValue is the random value this process wrote to the settings when it took the lock (recordHolder). When
	// the lock is taken again after the connection was lost, it must still be there: if not, another commander ran
	// meanwhile, or the database was restored, and the state in memory is old.
	holderValue string
	stopLock    context.CancelFunc
	lockDone    chan struct{}
	// lost is true from the moment the lock connection is found dead until the lock is held again: writes are
	// refused (ErrLockLost), because a second commander may already have taken the lock.
	lost atomic.Bool
	// down is true from the moment the watcher finds that the database does not answer until the lock is taken
	// again: every statement fails at once (ErrDown) instead of waiting for its own deadline in a queue of callers.
	down atomic.Bool
}

// lockSession is a session on the server: the backend process and the time it started. The PID alone is not
// enough: a connection pooler may report its own number for it, and PIDs begin again at low values when a database
// server restarts, so another commander's session could carry the PID ours had.
type lockSession struct {
	pid   int32
	start time.Time
}

// maxTried bounds pgState.tried: sessions older than that are long gone on the server (its keepalive ends them).
const maxTried = 32

// ErrDown is what any statement gets while the database is known not to answer (the watcher of the lock connection
// found it): nothing is sent and nobody waits, the caller tries again later (503).
var ErrDown = fmt.Errorf("%w: the database does not answer, requests wait until it does", ErrUnavailable)

// ErrLockLost is what a write gets while the commander does not hold its lock on the database (503: unavailable).
var ErrLockLost = fmt.Errorf("%w: the lock that lets this commander use the database is lost, writes wait until it is held again", ErrUnavailable)

// Timings of the lock connection (variables: tests make them short).
var (
	// lockRetry is how long a lost lock is tried for again before the program gives up.
	lockRetry = 30 * time.Second
	// lockPing is how often the lock connection is checked; lockPingTimeout how long one check may take.
	lockPing        = 5 * time.Second
	lockPingTimeout = 3 * time.Second
)

// holderVerdict is what is found out about the session that holds the instance lock when it is wanted again.
type holderVerdict int

const (
	holderUnknown holderVerdict = iota // could not be told: keep waiting
	holderGone                         // nobody, or the old session of this process (ended): try again at once
	holderOther                        // somebody else: another commander
)

// lockKeyExpr is the bigint key of an advisory lock for this database and schema.
func lockKeyExpr(kind string) string {
	return `hashtextextended('rcon-commander/` + kind + `/' || current_database() || '/' || current_schema(), 0)`
}

// PostgresOptions are the settings of OpenPostgres.
type PostgresOptions struct {
	// URL is the connection URL (a secret). Never logged, never in an error.
	URL string
	// Schema, when set, is created and made the search path: tests give each database its own.
	Schema string
	// Wait is how long a start retries while the server is not there yet; 0 = one attempt.
	Wait time.Duration
	// MaxConns is the pool size (default 10).
	MaxConns int
	// IdleTime closes a connection that was idle this long (default 5 minutes); tests make it short so that
	// databases a test never closed do not keep their connections.
	IdleTime time.Duration
	// Wrap, for tests, wraps the connector (fault injection).
	Wrap func(driver.Connector) driver.Connector
	// LockWait, when set, takes the one-commander-per-database lock before the schema is touched and waits up to
	// this long for an old instance to go (LockInstance); OnLockLost is called when the lock cannot be taken again
	// after its connection was lost (the program must stop).
	LockWait   time.Duration
	OnLockLost func(error)
}

// ErrBadURL is what a URL that cannot be read becomes. The text has no part of the URL.
var ErrBadURL = errors.New("the PostgreSQL URL is not valid: expected postgres://user:password@host:port/database (with ?sslmode=... as needed)")

// parsePGConfig reads the URL and sets what a network database needs: a connect timeout when the URL has none (pgx
// has none, a dropped SYN would hang the start), and a dialer that notices a dead connection (dial_linux.go).
func parsePGConfig(url string) (*pgx.ConnConfig, error) {
	cfg, err := pgx.ParseConfig(url)
	if err != nil { // pgx's error can hold parts of the URL
		return nil, ErrBadURL
	}
	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = connectTimeout
	}
	cfg.DialFunc = newDialer(cfg.ConnectTimeout).DialContext
	return cfg, nil
}

// OpenPostgres connects to PostgreSQL (retrying while the server is not there yet, up to o.Wait) and migrates.
func OpenPostgres(ctx context.Context, o PostgresOptions) (*Store, error) {
	cfg, err := parsePGConfig(o.URL)
	if err != nil {
		return nil, err
	}
	st := &pgState{cfg: cfg, desc: connDesc{Host: cfg.Host, Port: fmt.Sprint(cfg.Port), Database: cfg.Database, User: cfg.User}}
	cfg.RuntimeParams["application_name"] = "firestorm-rcon-commander"
	if o.Schema != "" {
		if err := st.createSchema(ctx, o.Schema, o.Wait); err != nil {
			return nil, err
		}
		cfg.RuntimeParams["search_path"] = o.Schema
	}
	var inner driver.Connector = &pgConnector{
		inner:  stdlib.GetConnector(*cfg),
		desc:   st.desc,
		txLock: `SELECT pg_advisory_xact_lock(` + lockKeyExpr("tx") + `)`,
		lost:   &st.lost,
		down:   &st.down,
	}
	if o.Wrap != nil {
		inner = o.Wrap(inner)
	}
	max := o.MaxConns
	if max <= 0 {
		max = 10
	}
	db := sql.OpenDB(inner)
	db.SetMaxOpenConns(max)
	db.SetMaxIdleConns(max)
	db.SetConnMaxLifetime(30 * time.Minute)
	idle := o.IdleTime
	if idle <= 0 {
		idle = 5 * time.Minute
	}
	db.SetConnMaxIdleTime(idle)
	s := &Store{DB: db, pg: st}
	start := time.Now()
	if err := retryConnect(ctx, o.Wait, st.desc, func() error { return db.PingContext(ctx) }); err != nil {
		db.Close()
		return nil, err
	}
	left := o.Wait - time.Since(start) // the migration gets what connecting left; the lock has a wait of its own
	if o.LockWait > 0 {                // before the schema is touched: an old instance may still run on the old one
		if err := s.LockInstance(ctx, o.LockWait, o.OnLockLost); err != nil {
			s.Close()
			return nil, err
		}
	}
	deadline, again := time.Now().Add(left), false
	if err := retryConnect(ctx, left, st.desc, func() error {
		if again && o.LockWait > 0 { // the database was away: another commander may have the lock now, and the schema
			wait := 5 * time.Second // to end an old session of our own, also when hardly any time is left
			if d := time.Until(deadline); d > wait {
				wait = d
			}
			if err := s.relockInstance(ctx, wait, o.OnLockLost); err != nil {
				return err
			}
		}
		again = true
		if err := s.migrate(); err != nil {
			return st.desc.wentAway("the schema could not be brought up to date", err)
		}
		if o.LockWait > 0 { // the schema exists now
			return st.desc.wentAway("the start could not be recorded in the settings", s.recordHolder(ctx))
		}
		return nil
	}); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// wentAway makes a step of the start (what: what did not work) that ended because the database went away a passing
// connection problem, which retryConnect tries again (the migration is one transaction, so nothing of it was kept, or
// all of it). A failed connection already is one or is not (describe), and any other error is permanent and stays what
// it is. The log gets the error itself, which the text of the ConnectError does not hold.
func (d connDesc) wentAway(what string, err error) error {
	if err == nil || IsConnectError(err) {
		return err
	}
	reason := "the connection was lost"
	var pe *pgconn.PgError
	switch {
	case errors.As(err, &pe):
		switch {
		case strings.HasPrefix(pe.Code, "08"), pe.Code == "57P01", pe.Code == "57P02", pe.Code == "57P03", pe.Code == "53300", pe.Code == "55P03":
			reason = "SQLSTATE " + pe.Code
		default:
			return err
		}
	case errors.Is(err, context.DeadlineExceeded):
		reason = "it took too long"
	case !Unavailable(err):
		return err
	}
	return &ConnectError{Desc: d.String(), Reason: what + ": " + reason, Transient: true, cause: err}
}

// retryConnect runs f until it succeeds, fails with something that is not a passing connection problem, or wait is
// over. The log says what it waits for, every 5 s at most; nothing in it comes from the URL.
func retryConnect(ctx context.Context, wait time.Duration, d connDesc, f func() error) error {
	deadline := time.Now().Add(wait)
	var last time.Time
	for {
		err := f()
		if err == nil {
			return nil
		}
		var ce *ConnectError
		if !errors.As(err, &ce) {
			return err
		}
		detail := ""
		if ce.cause != nil {
			detail = ": " + ce.cause.Error()
		}
		if !ce.Transient || ctx.Err() != nil || !time.Now().Before(deadline) {
			if detail != "" {
				log.Printf("PostgreSQL at %s: %s%s", d, ce.Reason, detail)
			}
			return err
		}
		if time.Since(last) >= 5*time.Second {
			log.Printf("waiting for PostgreSQL at %s: %s%s (retrying for up to %s)", d, ce.Reason, detail, time.Until(deadline).Round(time.Second))
			last = time.Now()
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Second):
		}
	}
}

// createSchema makes the schema a test database lives in.
func (p *pgState) createSchema(ctx context.Context, schema string, wait time.Duration) error {
	return retryConnect(ctx, wait, p.desc, func() error {
		conn, err := pgx.ConnectConfig(ctx, p.cfg)
		if err != nil {
			return p.desc.describe(err)
		}
		defer conn.Close(context.Background())
		xctx, cancel := context.WithTimeout(ctx, schemaTimeout)
		defer cancel()
		_, err = conn.Exec(xctx, `CREATE SCHEMA IF NOT EXISTS `+pgx.Identifier{schema}.Sanitize())
		return err
	})
}

// Postgres reports whether the store runs on PostgreSQL (else SQLite).
func (s *Store) Postgres() bool { return s.pg != nil }

// DropSchemas removes schemas that tests made (CASCADE), on the database of url.
func DropSchemas(ctx context.Context, url string, schemas []string) error {
	cfg, err := parsePGConfig(url)
	if err != nil {
		return err
	}
	d := connDesc{Host: cfg.Host, Port: fmt.Sprint(cfg.Port), Database: cfg.Database, User: cfg.User}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return d.describe(err)
	}
	defer conn.Close(context.Background())
	for _, sc := range schemas {
		if _, err := conn.Exec(ctx, `DROP SCHEMA IF EXISTS `+pgx.Identifier{sc}.Sanitize()+` CASCADE`); err != nil {
			return fmt.Errorf("drop schema %s: %w", sc, err)
		}
	}
	return nil
}

// Describe names the database for the log: which one is used, without the URL or the password.
func (s *Store) Describe() string {
	if s.pg != nil {
		return "PostgreSQL at " + s.pg.desc.String()
	}
	return "SQLite " + s.path
}

// LockInstance takes the lock that lets one commander use this database (SQLite needs none: the file is local and
// a second commander on it would share the data directory anyway). It waits up to wait for an old instance to go.
// If the lock connection is lost later, writes are refused at once and the lock is taken again for up to 30 seconds
// (a lock still held by our own old session is ended); if somebody else has it, lost is called once (the program
// must stop: two commanders on one database would each hold state the other cannot see).
func (s *Store) LockInstance(ctx context.Context, wait time.Duration, lost func(error)) error {
	if s.pg == nil {
		return nil
	}
	return s.pg.lockInstance(ctx, wait, lost, nil)
}

// relockInstance takes the lock anew during the start, after the database was away: the watcher is stopped, the
// connection it had is closed, and a new one asks. An old session of this process that still holds the lock on the
// server is ended; a lock that somebody else holds is errInstanceHeld at once.
func (s *Store) relockInstance(ctx context.Context, wait time.Duration, lost func(error)) error {
	p := s.pg
	p.release()
	p.mu.Lock()
	old := p.session
	p.mu.Unlock()
	return p.lockInstance(ctx, wait, lost, p.endOwn(old))
}

// endOwn is acquireInstance's onHeld of a process that had the lock with the session old: see holder.
func (p *pgState) endOwn(old lockSession) func(context.Context, *pgx.Conn) holderVerdict {
	return func(c context.Context, held *pgx.Conn) holderVerdict {
		p.mu.Lock()
		own := append([]lockSession{old}, p.tried...)
		p.mu.Unlock()
		return p.holder(c, held, own...)
	}
}

func (p *pgState) lockInstance(ctx context.Context, wait time.Duration, lost func(error), onHeld func(context.Context, *pgx.Conn) holderVerdict) error {
	conn, sess, err := p.acquireInstance(ctx, wait, onHeld)
	if err != nil {
		return err
	}
	p.down.Store(false) // a watcher before this one may have found the lock lost (relockInstance)
	p.lost.Store(false)
	lctx, cancel := context.WithCancel(context.Background())
	p.mu.Lock()
	p.instance, p.session, p.tried, p.stopLock, p.lockDone = conn, sess, nil, cancel, make(chan struct{})
	done := p.lockDone
	p.mu.Unlock()
	go func() {
		defer close(done)
		p.watchInstance(lctx, lost)
	}()
	return nil
}

// errStateChanged stops the program when the lock is taken again after an outage and the database is not the one this
// commander left: another commander ran meanwhile, or the database was restored from a backup. What it holds in
// memory (bans, roles, providers) is old; a restart reads the current state.
var errStateChanged = errors.New("the database was used by another commander, or restored from a backup, while this one could not reach it: the bans, roles and login providers in memory are old, so the program stops and must be started again with the current state")

// errLockNotFree is the end of a wait for the lock whose holder is not another commander as far as is known: try
// again. Only errInstanceHeld means that somebody else uses the database.
var errLockNotFree = errors.New("the lock on the database is not free yet")

var errInstanceHeld = errors.New("another commander is using this database: only one commander may use a database; stop the other one first")

// acquireInstance opens the dedicated connection and takes the session lock, waiting up to wait. onHeld, when set,
// is asked whenever the lock is held (with the connection that asked, to look at the holder): holderGone makes it
// try again at once, holderOther gives up at once (errInstanceHeld), holderUnknown waits as usual.
func (p *pgState) acquireInstance(ctx context.Context, wait time.Duration, onHeld func(context.Context, *pgx.Conn) holderVerdict) (*pgx.Conn, lockSession, error) {
	var conn *pgx.Conn
	var sess lockSession
	deadline := time.Now().Add(wait)
	warned := false
	err := retryConnect(ctx, wait, p.desc, func() error {
		c, err := pgx.ConnectConfig(ctx, p.cfg)
		if err != nil {
			return p.desc.describe(err)
		}
		if err := serverKeepalives(ctx, c); err != nil {
			c.Close(context.Background())
			return p.desc.describe(err)
		}
		// who this session is must be known before it can hold the lock: a session that got it and was cut off right
		// after would otherwise look like another commander at the next try
		sctx, scancel := context.WithTimeout(ctx, stmtTimeout)
		mine, err := sessionOf(sctx, c)
		scancel()
		if err != nil {
			c.Close(context.Background())
			return p.desc.describe(err)
		}
		p.mu.Lock()
		p.tried = append(p.tried, mine)
		if len(p.tried) > maxTried {
			p.tried = p.tried[len(p.tried)-maxTried:]
		}
		p.mu.Unlock()
		for {
			qctx, cancel := context.WithTimeout(ctx, stmtTimeout)
			var got bool
			err := c.QueryRow(qctx, `SELECT pg_try_advisory_lock(`+lockKeyExpr("instance")+`)`).Scan(&got)
			cancel()
			if err != nil {
				c.Close(context.Background())
				return p.desc.describe(err)
			}
			if got {
				conn, sess = c, mine
				return nil
			}
			if onHeld != nil {
				hctx, cancel := context.WithTimeout(ctx, stmtTimeout)
				verdict := onHeld(hctx, c)
				cancel()
				switch verdict {
				case holderOther:
					c.Close(context.Background())
					return errInstanceHeld
				case holderGone:
					select {
					case <-ctx.Done():
					case <-time.After(300 * time.Millisecond): // the server needs a moment to end the session
					}
					if ctx.Err() == nil && time.Now().Before(deadline) {
						continue
					}
				}
			}
			if !warned && wait > 0 {
				log.Printf("another commander is using this database; waiting up to %s for it to stop", wait.Round(time.Second))
				warned = true
			}
			if !time.Now().Before(deadline) || ctx.Err() != nil {
				c.Close(context.Background())
				if onHeld != nil {
					// the holder was not found to be somebody else (our own old session was ended and the server needs a
					// moment, or it could not be told): not "another commander", the caller tries again
					return errLockNotFree
				}
				return errInstanceHeld
			}
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
		}
	})
	return conn, sess, err
}

// serverKeepalives makes the server probe this connection like the client does (dial.go): a lock connection that is
// cut off (the machine dies, the network drops) would otherwise stay a session on the server for as long as the
// server's own keepalive takes (about two hours by default), holding the lock, and no new commander could start.
// set_config is one plain statement, which a connection pooler passes on.
func serverKeepalives(ctx context.Context, c *pgx.Conn) error {
	qctx, cancel := context.WithTimeout(ctx, stmtTimeout)
	defer cancel()
	secs := func(d time.Duration) string { return fmt.Sprint(int(d / time.Second)) }
	_, err := c.Exec(qctx, `SELECT set_config('tcp_keepalives_idle', '`+secs(keepAliveIdle)+`', false), `+
		`set_config('tcp_keepalives_interval', '`+secs(keepAliveInterval)+`', false), `+
		`set_config('tcp_keepalives_count', '`+fmt.Sprint(keepAliveCount)+`', false)`)
	return err
}

// sessionOf asks the server who this connection is: the backend PID and its start time, as the server reports them
// (pg_backend_pid(), pg_stat_activity), not what the connection announced at start-up. Through a connection pooler
// in session mode the two differ, and only the server's answer names the session that holds the advisory lock.
func sessionOf(ctx context.Context, c *pgx.Conn) (lockSession, error) {
	var s lockSession
	var start *time.Time
	if err := c.QueryRow(ctx, `SELECT pg_backend_pid(), (SELECT backend_start FROM pg_stat_activity WHERE pid = pg_backend_pid())`).Scan(&s.pid, &start); err != nil {
		return lockSession{}, err
	}
	if start != nil {
		s.start = *start
	}
	return s, nil
}

// holder looks at the session that holds the instance lock: a session of this process (own: the one it held the lock
// with and those that asked for it since, same PID and same start time) is ended, because after a lost connection the server may keep it for as long as its keepalive takes;
// anybody else's session is another commander and is left alone. A session whose start time is not visible (another
// database user's) or not known (ours) cannot be proven ours: it is somebody else's.
func (p *pgState) holder(ctx context.Context, c *pgx.Conn, own ...lockSession) holderVerdict {
	key := lockKeyExpr("instance")
	var pid *int32
	var start *time.Time
	err := c.QueryRow(ctx, `SELECT l.pid, (SELECT a.backend_start FROM pg_stat_activity a WHERE a.pid = l.pid) FROM pg_locks l `+
		`WHERE l.locktype='advisory' AND l.granted AND l.objsubid=1 AND `+
		`l.classid = ((`+key+` >> 32) & 4294967295)::oid AND l.objid = (`+key+` & 4294967295)::oid LIMIT 1`).Scan(&pid, &start)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return holderGone // released between the two queries
	case err != nil || pid == nil:
		return holderUnknown
	case start == nil:
		return holderOther
	}
	var old lockSession
	for _, s := range own {
		if s.pid != 0 && !s.start.IsZero() && s.pid == *pid && s.start.Equal(*start) {
			old = s
		}
	}
	if old.pid == 0 {
		return holderOther
	}
	// the check and the end in one statement: a PID the server gave to another session meanwhile is not ended
	var done bool
	switch err := c.QueryRow(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE pid = $1 AND backend_start = $2`, old.pid, old.start).Scan(&done); {
	case errors.Is(err, pgx.ErrNoRows):
		return holderGone // the session ended by itself
	case err != nil || !done:
		return holderUnknown
	}
	log.Printf("the old lock session (PostgreSQL process %d) of this commander was ended so that the lock can be taken again", old.pid)
	return holderGone
}

// holderState is what the holder value in the settings says when the lock is taken again.
type holderState int

const (
	holderSame       holderState = iota // the value this process wrote: nobody else used the database
	holderChanged                       // another value, or none: another commander ran, or the database was restored
	holderUnreadable                    // the read failed: ask again
)

// holderSetting is the settings key of the holder value.
const holderSetting = "instance_holder"

// recordHolder writes a new random holder value when the lock is taken at the start and remembers it. Another
// commander that takes the lock later writes its own, and a database restored from a backup holds an older one: the
// value tells this process after an outage whether the database is still the one it left.
func (s *Store) recordHolder(ctx context.Context) error {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return err
	}
	v := hex.EncodeToString(b[:])
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, holderSetting, v); err != nil {
		return err
	}
	s.pg.mu.Lock()
	s.pg.holderValue = v
	s.pg.mu.Unlock()
	return nil
}

// stillTheSameDatabase compares the holder value on the server with the one this process wrote. A process that wrote
// none (the lock without a start through OpenPostgres) has nothing to compare.
func (p *pgState) stillTheSameDatabase(ctx context.Context, c *pgx.Conn) holderState {
	p.mu.Lock()
	want := p.holderValue
	p.mu.Unlock()
	if want == "" {
		return holderSame
	}
	qctx, cancel := context.WithTimeout(ctx, stmtTimeout)
	defer cancel()
	var got string
	switch err := c.QueryRow(qctx, `SELECT value FROM settings WHERE key = $1`, holderSetting).Scan(&got); {
	case errors.Is(err, pgx.ErrNoRows):
		return holderChanged
	case err != nil:
		return holderUnreadable
	case got != want:
		return holderChanged
	}
	return holderSame
}

// watchInstance keeps the lock connection alive and takes the lock again when the connection is lost.
func (p *pgState) watchInstance(ctx context.Context, lost func(error)) {
	t := time.NewTicker(lockPing)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		p.mu.Lock()
		conn, old := p.instance, p.session
		p.mu.Unlock()
		if conn == nil {
			return
		}
		pctx, cancel := context.WithTimeout(ctx, lockPingTimeout)
		err := conn.Ping(pctx) // a session lock is held as long as its connection lives
		cancel()
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		// from here on a second commander may hold the lock: no writes until it is ours again
		p.lost.Store(true)
		if isTimeout(err) { // the connection is there and nothing comes back: nobody should wait for that
			p.down.Store(true)
		}
		log.Printf("the lock connection to PostgreSQL at %s was lost; writes are refused until the lock is taken again", p.desc)
		cctx, ccancel := context.WithTimeout(context.Background(), 2*time.Second)
		conn.Close(cctx)
		ccancel()
		// an outage is not a lost lock: only somebody else holding it stops the program. While the database is
		// away, writes stay refused and the commander goes on enforcing bans from memory.
		var nc *pgx.Conn
		var nsess lockSession
		for ctx.Err() == nil {
			rctx, rcancel := context.WithTimeout(ctx, lockRetry)
			var aerr error
			nc, nsess, aerr = p.acquireInstance(rctx, lockRetry, p.endOwn(old))
			rcancel()
			if aerr == nil {
				switch p.stillTheSameDatabase(ctx, nc) {
				case holderChanged:
					nc.Close(context.Background())
					log.Printf("%v", errStateChanged)
					lost(errStateChanged)
					return
				case holderUnreadable: // the database went away again: not an answer
					nc.Close(context.Background())
					nc = nil
					select {
					case <-ctx.Done():
					case <-time.After(lockPing):
					}
					continue
				}
				break
			}
			if errors.Is(aerr, errInstanceHeld) {
				log.Printf("cannot take the lock again: %v", aerr)
				lost(aerr)
				return
			}
			if IsConnectError(aerr) { // cannot even connect: the database is away
				p.down.Store(true)
			}
			log.Printf("cannot take the lock again yet: %v", aerr)
			select {
			case <-ctx.Done():
			case <-time.After(lockPing):
			}
		}
		if nc == nil {
			return
		}
		p.mu.Lock()
		p.instance, p.session, p.tried = nc, nsess, nil
		p.mu.Unlock()
		p.down.Store(false)
		p.lost.Store(false)
		log.Printf("the lock on PostgreSQL at %s is held again", p.desc)
	}
}

// release stops the watcher first, then closes the lock connection (the watcher reads it).
func (p *pgState) release() {
	p.mu.Lock()
	cancel, done := p.stopLock, p.lockDone
	p.stopLock, p.lockDone = nil, nil
	p.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
	p.mu.Lock()
	conn := p.instance
	p.instance = nil
	p.mu.Unlock()
	if conn != nil {
		cctx, ccancel := context.WithTimeout(context.Background(), 2*time.Second)
		conn.Close(cctx)
		ccancel()
	}
}

// KeyCheck is the short check value of a key: HMAC-SHA256 of a fixed text under the key, cut to 16 bytes. It tells
// whether a key file is the one the stored values were sealed with, without revealing the key.
func KeyCheck(key []byte) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("firestorm-rcon-commander key check v1"))
	return hex.EncodeToString(m.Sum(nil)[:16])
}
