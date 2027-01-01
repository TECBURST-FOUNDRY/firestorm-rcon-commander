// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package rcon implements the Renegade X / Firestorm RCON line protocol:
// banner, auth, subscribe, one command in flight, keepalive and reconnect.
package rcon

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
)

// State is the connection state.
type State string

const (
	StateConnecting State = "connecting"
	StateOnline     State = "online"
	StateOffline    State = "offline"
	StateAuthFailed State = "auth_failed"
)

// Errors returned by Exec.
var (
	ErrNotConnected = errors.New("rcon: not connected")
	ErrTimeout      = errors.New("rcon: timeout")
)

// GameError is an error row ('e') the game sent for a command.
type GameError struct{ Message string }

func (e *GameError) Error() string { return "rcon: " + e.Message }

// Banner is what the server announces on connect.
type Banner struct {
	Proto       string
	Build       int // 0 if unknown
	VersionName string
}

// Options configure a Client.
type Options struct {
	Addr     string
	Password func() (string, error)
	// OnLine receives every log line (fields unescaped). Called from the read loop.
	OnLine func(fields []string)
	// OnState is called on every state change.
	OnState func(State, Banner)

	DialTimeout    time.Duration // default 5s
	CommandTimeout time.Duration // default 8s
	Keepalive      time.Duration // default 25s
	BackoffMin     time.Duration // default 1s
	BackoffMax     time.Duration // default 30s
	AuthRetry      time.Duration // wait after a rejected password, default 30s
	// ViolationBackoff is the wait after the server broke a limit (a line or an answer too long), default 5m
	ViolationBackoff time.Duration
	// StableAfter is how long a connection must have been online before the reconnect backoff starts again at
	// BackoffMin; a server that accepts the login and hangs up at once keeps its growing wait. Default 30s.
	StableAfter time.Duration
	// OnProblem is called when the reason why the client is not online changes (not on every retry): the cause
	// is a short category without any address, path or password; detail is the error with them, for the
	// program log only, never for people who may not see the connection settings.
	OnProblem func(cause Cause, detail error)
}

// Cause says in a word why the client is not online.
type Cause string

const (
	CausePassword  Cause = "password_unreadable" // the password file cannot be read or is not one line, or the stored password cannot be opened
	CauseResolve   Cause = "name_lookup"         // the host name does not resolve
	CauseRefused   Cause = "refused"             // nothing listens on the port
	CauseTimeout   Cause = "timeout"             // no answer in time
	CauseNetwork   Cause = "unreachable"         // another error while connecting
	CauseLost      Cause = "connection_lost"     // the connection ended after the login
	CauseNoLogin   Cause = "no_login_answer"     // the server hung up or stayed silent before it accepted the login
	CauseViolation Cause = "protocol_violation"  // a line or an answer too long
)

// classify turns a connect error into a cause.
func classify(err error) Cause {
	var dns *net.DNSError
	var to interface{ Timeout() bool }
	switch {
	case errors.As(err, &dns):
		return CauseResolve
	case errors.Is(err, syscall.ECONNREFUSED):
		return CauseRefused
	case errors.As(err, &to) && to.Timeout():
		return CauseTimeout
	}
	return CauseNetwork
}

func (o *Options) defaults() {
	if o.DialTimeout == 0 {
		o.DialTimeout = 5 * time.Second
	}
	if o.CommandTimeout == 0 {
		o.CommandTimeout = 8 * time.Second
	}
	if o.Keepalive == 0 {
		o.Keepalive = 25 * time.Second
	}
	if o.BackoffMin == 0 {
		o.BackoffMin = time.Second
	}
	if o.BackoffMax == 0 {
		o.BackoffMax = 30 * time.Second
	}
	if o.AuthRetry == 0 {
		o.AuthRetry = 30 * time.Second
	}
	if o.ViolationBackoff == 0 {
		o.ViolationBackoff = 5 * time.Minute
	}
	if o.StableAfter == 0 {
		o.StableAfter = 30 * time.Second
	}
}

// Client is one RCON connection that reconnects by itself.
type Client struct {
	opt Options
	sem chan struct{} // one command at a time; acquiring respects the caller's context

	mu      sync.Mutex
	conn    net.Conn
	online  bool
	state   State
	banner  Banner
	pending chan []string
	buf     []string
	bufSize int          // bytes in buf
	lastErr time.Time    // when the game last answered a command with an error row
	dials   atomic.Int32 // connections made so far (tests)

	droppedByUs bool   // the current connection was closed by abort (our own command timeout); mu
	lastProblem string // what OnProblem was last called with; cleared after a stable connection
}

// Limits on what a game server may send. A server that breaks one is dropped and waits ViolationBackoff before the
// next try.
const (
	// MaxLine is the longest line of any kind the reader accepts.
	MaxLine = 64 << 10
	// MaxLogLine is the longest log line passed on: a longer one is cut.
	MaxLogLine = 4096
	// MaxAnswer is the most bytes of one command's answer.
	MaxAnswer = 4 << 20
)

// errGrace is how long Exec waits after an error row before it sends the
// next command: some servers follow 'e' with a stray 'c', which must not
// complete that next command.
const errGrace = 150 * time.Millisecond

// New creates a client; call Run to connect.
func New(opt Options) *Client {
	opt.defaults()
	return &Client{opt: opt, state: StateOffline, sem: make(chan struct{}, 1)}
}

// State returns the current state and banner.
func (c *Client) State() (State, Banner) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state, c.banner
}

func (c *Client) setState(s State) {
	c.mu.Lock()
	changed := c.state != s
	c.state = s
	b := c.banner
	c.mu.Unlock()
	if changed && c.opt.OnState != nil {
		c.opt.OnState(s, b)
	}
}

// Run connects and keeps reconnecting with backoff until ctx ends.
func (c *Client) Run(ctx context.Context) {
	backoff := c.opt.BackoffMin
	for ctx.Err() == nil {
		c.setState(StateConnecting)
		res := c.session(ctx)
		c.mu.Lock()
		c.conn, c.online = nil, false
		c.failPending()
		ours := c.droppedByUs
		c.droppedByUs = false
		c.mu.Unlock()
		if res.authFailed {
			c.setState(StateAuthFailed)
		} else {
			c.setState(StateOffline)
		}
		if ctx.Err() != nil {
			return
		}
		if !res.authFailed {
			c.problem(res.cause, res.err)
		}
		wait := backoff
		if res.authFailed {
			wait = c.opt.AuthRetry
		}
		if res.violation {
			log.Printf("rcon %s: the server broke a limit (line or answer too long): next try in %v", c.opt.Addr, c.opt.ViolationBackoff)
			res.wasOnline, wait = false, c.opt.ViolationBackoff
			backoff = c.opt.BackoffMax
		}
		if ours && !res.violation && !res.authFailed {
			// We dropped it ourselves (a command ran out of time): the server did nothing wrong, so the wait
			// neither grows nor counts as a stable connection.
		} else if res.wasOnline && res.onlineFor >= c.opt.StableAfter {
			c.mu.Lock()
			c.lastProblem = "" // it was well again: the next trouble is news
			c.mu.Unlock()
			backoff = c.opt.BackoffMin
			wait = backoff
		} else if backoff *= 2; backoff > c.opt.BackoffMax {
			backoff = c.opt.BackoffMax
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// problem reports why the client is offline when that differs from the last report.
func (c *Client) problem(cause Cause, err error) {
	if cause == "" || c.opt.OnProblem == nil {
		return
	}
	key := string(cause) // the text of a network error carries a changing port: only the cause counts
	if cause == CausePassword && err != nil {
		key += "|" + err.Error()
	}
	c.mu.Lock()
	same := c.lastProblem == key
	c.lastProblem = key
	c.mu.Unlock()
	if !same {
		c.opt.OnProblem(cause, err)
	}
}

// failPending completes a waiting command with a connection error; mu held.
func (c *Client) failPending() {
	if c.pending != nil {
		c.pending <- []string{"!!" + ErrNotConnected.Error()}
		c.pending, c.buf, c.bufSize = nil, nil, 0
	}
}

// sessionResult is how one connection ended.
type sessionResult struct {
	wasOnline, authFailed, violation bool
	onlineFor                        time.Duration
	cause                            Cause
	err                              error
}

func (c *Client) session(ctx context.Context) (res sessionResult) {
	var onlineAt time.Time
	defer func() {
		if !onlineAt.IsZero() {
			res.onlineFor = time.Since(onlineAt)
		}
	}()
	wasOnline := false
	pw, err := c.opt.Password()
	if err != nil {
		return sessionResult{cause: CausePassword, err: err}
	}
	pw = strings.TrimSpace(pw)
	if strings.ContainsAny(pw, "\r\n\x00") { // a line break would start a second command on the server's side
		return sessionResult{authFailed: true}
	}
	d := net.Dialer{Timeout: c.opt.DialTimeout}
	conn, err := d.DialContext(ctx, "tcp", c.opt.Addr)
	if err != nil {
		return sessionResult{cause: classify(err), err: err}
	}
	defer conn.Close()
	c.dials.Add(1)
	c.mu.Lock()
	c.conn = conn
	c.banner = Banner{}
	c.mu.Unlock()

	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { // unblock the read when the context ends
		<-sctx.Done()
		conn.Close()
	}()

	if _, err := fmt.Fprintf(conn, "a%s\n", pw); err != nil {
		return sessionResult{cause: CauseNoLogin, err: err}
	}
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 4096), MaxLine)
	readTimeout := 3 * c.opt.Keepalive
	for {
		_ = conn.SetReadDeadline(time.Now().Add(readTimeout)) // fails on a closed connection, and so does the read
		if !sc.Scan() {
			if errors.Is(sc.Err(), bufio.ErrTooLong) {
				return sessionResult{wasOnline: wasOnline, violation: true, cause: CauseViolation, err: sc.Err()}
			}
			cause := CauseLost
			if !wasOnline {
				cause = CauseNoLogin
			}
			if ctx.Err() != nil {
				cause = ""
			}
			return sessionResult{wasOnline: wasOnline, cause: cause, err: sc.Err()}
		}
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			continue
		}
		body := line[1:]
		switch line[0] {
		case 'v':
			f := strings.Split(body, gamelog.STX)
			b := Banner{Proto: f[0]}
			if len(f) > 1 {
				b.Build, _ = strconv.Atoi(strings.TrimSpace(f[1]))
			}
			if len(f) > 2 {
				b.VersionName = strings.Join(f[2:], " ")
			}
			c.mu.Lock()
			c.banner = b
			c.mu.Unlock()
		case 'a':
			if wasOnline { // once per connection: a second 'a' would start a second keepalive
				continue
			}
			c.mu.Lock()
			c.online = true
			c.mu.Unlock()
			wasOnline = true
			onlineAt = time.Now()
			_, _ = fmt.Fprint(conn, "s\n") // a lost connection shows at the next read
			go c.keepalive(sctx, conn)
			c.setState(StateOnline)
		case 'e':
			c.mu.Lock()
			online := c.online
			c.mu.Unlock()
			if !online {
				return sessionResult{authFailed: true}
			}
			c.finish(&GameError{Message: gamelog.Unescape(body)})
		case 'r':
			c.mu.Lock()
			over := false
			if c.pending != nil {
				if c.bufSize += len(body); c.bufSize > MaxAnswer {
					over = true
				} else {
					c.buf = append(c.buf, body)
				}
			}
			c.mu.Unlock()
			if over {
				return sessionResult{wasOnline: wasOnline, violation: true, cause: CauseViolation, err: errors.New("answer too long")}
			}
		case 'c':
			c.finish(nil)
		case 'l':
			if c.opt.OnLine != nil {
				if len(body) > MaxLogLine {
					body = strings.ToValidUTF8(body[:MaxLogLine], "")
				}
				c.opt.OnLine(gamelog.Split(body))
			}
		}
	}
}

func (c *Client) keepalive(ctx context.Context, conn net.Conn) {
	t := time.NewTicker(c.opt.Keepalive)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		c.mu.Lock()
		same := c.conn == conn
		c.mu.Unlock()
		if !same {
			return
		}
		_, _ = c.Exec(ctx, "Ping keepalive") // a lost connection shows at the read
	}
}

// finish completes the pending command.
func (c *Client) finish(gerr *GameError) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == nil {
		return
	}
	lines := c.buf
	if gerr != nil {
		lines = append([]string{"!" + gerr.Message}, lines...)
	}
	if gerr != nil {
		c.lastErr = time.Now()
	}
	c.pending <- lines
	c.pending, c.buf, c.bufSize = nil, nil, 0
}

// Exec sends one command and returns the result rows, fields split on STX
// and unescaped.
func (c *Client) Exec(ctx context.Context, cmd string) ([][]string, error) {
	if strings.ContainsAny(cmd, "\r\n") {
		return nil, errors.New("rcon: newline in command")
	}
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	held := true // the slot goes back when Exec returns, unless a goroutine took it over (see below)
	defer func() {
		if held {
			<-c.sem
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	wait := errGrace - time.Since(c.lastErr)
	c.mu.Unlock()
	if wait > 0 {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	c.mu.Lock()
	if !c.online || c.conn == nil {
		c.mu.Unlock()
		return nil, ErrNotConnected
	}
	ch := make(chan []string, 1)
	c.pending, c.buf, c.bufSize = ch, nil, 0
	conn := c.conn
	c.mu.Unlock()
	if _, err := fmt.Fprintf(conn, "c%s\n", cmd); err != nil {
		c.clearPending(ch)
		return nil, ErrNotConnected
	}
	sent := time.Now()
	t := time.NewTimer(c.opt.CommandTimeout)
	defer t.Stop()
	select {
	case lines := <-ch:
		var rows [][]string
		for _, l := range lines {
			if strings.HasPrefix(l, "!!") {
				return nil, ErrNotConnected
			}
			if strings.HasPrefix(l, "!") {
				return nil, &GameError{Message: l[1:]}
			}
			rows = append(rows, gamelog.Split(l))
		}
		return rows, nil
	case <-t.C:
		c.abort(conn, ch)
		return nil, ErrTimeout
	case <-ctx.Done():
		// The caller goes at once, but the command is on the wire: its reply is still to come and the protocol has
		// no ids to tell it from the next command's. The command keeps the slot (and the pending reply) until the
		// reply, the timeout or the end of the connection; only the timeout drops the connection. The goroutine is
		// therefore bounded by CommandTimeout, and failPending ends it when the connection goes.
		held = false
		rest := c.opt.CommandTimeout - time.Since(sent)
		go c.drain(conn, ch, rest)
		return nil, ctx.Err()
	}
}

// drain keeps the slot of a command whose caller gave up until its reply came, the connection ended or the time
// ran out (then the connection is dropped, as the late reply could not be told from the next one's).
func (c *Client) drain(conn net.Conn, ch chan []string, rest time.Duration) {
	defer func() { <-c.sem }()
	t := time.NewTimer(max(rest, 0))
	defer t.Stop()
	select {
	case <-ch:
	case <-t.C:
		c.abort(conn, ch)
	}
}

// abort gives up on a command whose reply may still arrive. The protocol has
// no command ids, so a late reply would be taken for the answer to the next
// command: drop the connection instead; Run reconnects.
func (c *Client) abort(conn net.Conn, ch chan []string) {
	c.mu.Lock()
	if c.conn == conn { // not a connection that has ended already: it would taint the next one
		c.droppedByUs = true
	}
	c.mu.Unlock()
	c.clearPending(ch)
	conn.Close()
}

func (c *Client) clearPending(ch chan []string) {
	c.mu.Lock()
	if c.pending == ch {
		c.pending, c.buf, c.bufSize = nil, nil, 0
	}
	c.mu.Unlock()
}
