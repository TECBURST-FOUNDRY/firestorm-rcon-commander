// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package chatmod is the optional chat moderation: it sends what players write in the chat, with the messages around it, to
// a scoring service the operator runs, shows people the messages the service wants looked at, and sends their decision
// back. The commander works the same without it; a score never punishes anyone.
//
// The pieces: Observe takes a message in without ever waiting (a bounded queue), the intake goroutine builds the
// conversation and writes the check to the database, the sender (one request at a time) delivers deletions, verdicts and
// checks, and an hourly job keeps the rows as long as the rules say and no longer. The protocol is the one the
// service documents: POST a check, PUT a verdict, delete a check or all of a person's, GET the status.
package chatmod

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/secretbox"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// Limits of the service on our side.
const (
	// QueueSize is the intake queue: when it is full a message is dropped and counted.
	QueueSize = 1024
	// MaxUnsent is the most checks that wait to be sent (waiting or ready); beyond it new messages are dropped and counted.
	MaxUnsent = 2000
	// MaxKeysPerDeletion is what the service takes in one deletion.
	MaxKeysPerDeletion = 64
	// GiveUp is how long a check is tried before it is given up.
	GiveUp = 10 * time.Minute
	// ProbeEvery is how often a stopped sender asks the service whether it works again.
	ProbeEvery = 5 * time.Minute
	// MaxAnswer is the most of an answer that is read.
	MaxAnswer = 1 << 20
)

// States of the connection that the settings page shows.
const (
	StateOff           = "off"
	StateNotReady      = "not_ready" // switched on, but address or key are missing
	StateConnecting    = "connecting"
	StateOK            = "ok"
	StateUnavailable   = "unavailable" // the service does not answer or is busy; sending goes on by itself
	StateUnauthorized  = "unauthorized"
	StateWrongAddress  = "wrong_address"
	StateOtherClient   = "other_client"
	StateKeyUnreadable = "key_unreadable"
)

// Options build a Service.
type Options struct {
	DB    *store.Store
	Box   *secretbox.Box
	Keyer *privacy.Keyer
	// Clock is the time of everything; time.Now by default (tests set their own and never sleep).
	Clock func() time.Time
	// HTTP is the client of the sender; the default follows no redirect and gives up after thirty seconds.
	HTTP *http.Client
	// RetentionDays is the retention of identifiers in days (0: none); rows are kept no longer than that.
	RetentionDays func() int
}

type item struct {
	id string
	sn Snapshot
	p  Player
}

type config struct {
	settings Settings
	key      string // the key of the service, opened
	keyLost  bool   // the sealed key does not open (its key file was replaced)
	keySet   bool
	base     *url.URL
	origin   string
	client   string // the name of the service's key, known after the first success
}

func (c config) ready() bool { return c.base != nil && c.key != "" && !c.keyLost }

// Service is the chat moderation.
//
// Locks, always taken in this order and never the other way round: sendMu (the sender's step, and whoever must keep it
// from sending: Hold, Save, Test), then opMu (the intake and what changes the rows with it), then mu (the settings and the
// state of the connection, held for a moment only). Take them through lockSend, not by hand, so that a request in flight is
// cancelled and does not make the one who waits wait for its timeout.
type Service struct {
	db    *store.Store
	box   *secretbox.Box
	keyer *privacy.Keyer
	now   func() time.Time
	hc    *http.Client
	ret   func() int

	on      atomic.Bool
	full    atomic.Bool
	dropped atomic.Int64
	skipped atomic.Int64
	in      chan item
	// intake wakes the intake goroutine: Observe sends one (never waits) after it queued an item. Items leave `in` only under
	// opMu, so that Hold and the other holders of opMu see every item that was observed before them.
	intake chan struct{}

	// opMu orders the intake: items, discard, removal of a server, erasing. convs belongs to it.
	opMu  sync.Mutex
	convs map[convKey]*conversation

	// mu guards the configuration and the state of the connection. Observe never takes it.
	mu         sync.Mutex
	cfg        config
	state      string // why the sender is stopped ("" = it is not)
	stopped    string
	since      time.Time
	lastOK     bool // a request worked since the settings were saved
	lastFailed bool
	pauseUntil time.Time
	nextProbe  time.Time
	backoff    map[string]*backoff
	cancelReq  context.CancelFunc
	// verified: the service behind the saved address and key answered with the name the checks belong to. False after
	// New and after every save that changes the key or the address: until it is true the sender asks GET /v1/status and
	// sends nothing else.
	verified bool
	// used is the origin a check was last sent to ("" while none was): the mark that a service holds something, never
	// cleared. reviewed is the origin a verdict was last delivered to, "" after the operator chose a new service.
	used, reviewed string
	// waiters counts those who wait for sendMu (lockSend); a request that starts meanwhile is cancelled at once.
	waiters int

	// sendMu is held by the sender for the length of one step, and by Hold, Save and Test.
	sendMu sync.Mutex
	wake   chan struct{}

	startOnce sync.Once
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	closed    atomic.Bool
}

type backoff struct {
	fails int
	next  time.Time
}

// New makes the service from the stored settings. A database that does not answer is an error: nothing may read it as
// "off".
func New(o Options) (*Service, error) {
	s := &Service{db: o.DB, box: o.Box, keyer: o.Keyer, now: o.Clock, hc: o.HTTP, ret: o.RetentionDays,
		in: make(chan item, QueueSize), intake: make(chan struct{}, 1), convs: map[convKey]*conversation{}, backoff: map[string]*backoff{}, wake: make(chan struct{}, 1)}
	if s.now == nil {
		s.now = time.Now
	}
	if s.hc == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		s.hc = &http.Client{Transport: tr, Timeout: 30 * time.Second,
			// the key goes to the address that was saved and to no other: an answer that sends us elsewhere is an error
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	if err := s.loadConfig(); err != nil {
		return nil, err
	}
	s.on.Store(s.cfg.settings.Enabled)
	s.since = s.now()
	return s, nil
}

// loadConfig reads the settings from the database.
func (s *Service) loadConfig() error {
	var c config
	raw, found, err := s.db.SettingErr(SettingKey)
	if err != nil {
		return err
	}
	if found {
		if err := jsonUnmarshal(raw, &c.settings); err != nil {
			return fmt.Errorf("chatmod: the stored settings are not readable: %w", err)
		}
	}
	if u, err := ParseURL(c.settings.URL); err == nil {
		c.base, c.origin = u, Origin(u)
	}
	enc, found, err := s.db.SettingErr(KeySetting)
	if err != nil {
		return err
	}
	if found && enc != "" {
		c.keySet = true
		if key, err := s.box.Open(enc, KeyAAD); err != nil {
			c.keyLost = true
		} else {
			c.key = key
		}
	}
	if c.client, _, err = s.db.SettingErr(ClientSetting); err != nil {
		return err
	}
	used, _, err := s.db.SettingErr(UsedSetting)
	if err != nil {
		return err
	}
	reviewed, _, err := s.db.SettingErr(ReviewedSetting)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cfg, s.used, s.reviewed, s.verified = c, used, reviewed, false
	s.mu.Unlock()
	return nil
}

// Enabled says whether messages are taken in: one atomic read.
func (s *Service) Enabled() bool { return s.on.Load() }

// Dropped is how many messages were lost because the queue or the list of unsent checks was full.
func (s *Service) Dropped() int64 { return s.dropped.Load() }

// Skipped is how many messages were refused since the start because the names of the players were not known yet (the list of
// the players of the server was not read once).
func (s *Service) Skipped() int64 { return s.skipped.Load() }

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:], nil
}

// Observe takes one chat message in and returns the id of its check, or "" when it is not taken (switched off, the
// writer is not clearly the player with that number, he has no UUID, hardware id or SteamID, the queue is full).
// It never waits: one atomic read and one send that does not block. It holds no lock of the service and calls nothing
// of the instance; the work is done by the intake goroutine.
func (s *Service) Observe(sn Snapshot) string {
	if !s.on.Load() {
		return ""
	}
	if sn.Channel != gamelog.ChannelAll && sn.Channel != gamelog.ChannelTeam || !nonBlank(sn.Text) {
		return ""
	}
	if sn.NamesUnknown {
		s.skipped.Add(1)
		return ""
	}
	p, ok := sn.author()
	if !ok {
		return ""
	}
	if s.full.Load() {
		s.dropped.Add(1)
		return ""
	}
	id, err := newID()
	if err != nil {
		return ""
	}
	select {
	case s.in <- item{id: id, sn: sn, p: p}:
		select { // one token is enough: whoever takes it drains the queue after it
		case s.intake <- struct{}{}:
		default:
		}
		return id
	default:
		s.dropped.Add(1)
		return ""
	}
}

// Start runs the intake and the sender until Close. Without it nothing is taken from the queue, which is how the tests drive the
// pieces one step at a time.
func (s *Service) Start(ctx context.Context) {
	s.startOnce.Do(func() {
		ctx, s.cancel = context.WithCancel(ctx)
		s.restart()
		s.wg.Add(3)
		go func() { defer s.wg.Done(); s.intakeLoop(ctx) }()
		go func() { defer s.wg.Done(); s.sendLoop(ctx) }()
		go func() { defer s.wg.Done(); s.keepLoop(ctx) }()
	})
}

// Close stops the goroutines (a request in flight is cancelled) and writes what is still queued: the queue is
// drained into the database before it returns. Call it after the instances were stopped and before the database is closed.
func (s *Service) Close() {
	if !s.closed.CompareAndSwap(false, true) {
		return
	}
	s.cancelInflight()
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
	s.opMu.Lock()
	s.drainLocked()
	s.opMu.Unlock()
}

func (s *Service) kick() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Wake makes the sender look for work now.
func (s *Service) Wake() { s.kick() }

func (s *Service) cancelInflight() {
	s.mu.Lock()
	c := s.cancelReq
	s.mu.Unlock()
	if c != nil {
		c()
	}
}

// lockSend takes sendMu for somebody who must keep the sender from sending (Hold, Save, Test). The request in flight is
// cancelled, and a request that starts while somebody waits is cancelled as it starts (call looks at waiters), so the wait
// is never as long as a request. Release with sendMu.Unlock.
func (s *Service) lockSend() {
	s.mu.Lock()
	s.waiters++
	c := s.cancelReq
	s.mu.Unlock()
	if c != nil {
		c()
	}
	s.sendMu.Lock()
	s.mu.Lock()
	s.waiters--
	s.mu.Unlock()
}

// Hold stops the sender (the request in flight is cancelled) and the intake until release is called: what a person's
// erasure needs, so that nothing is sent or taken in between. Hold waits for a step that is running to end.
func (s *Service) Hold() (release func()) {
	s.lockSend()
	s.opMu.Lock()
	s.drainLocked()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.opMu.Unlock()
			s.sendMu.Unlock()
			s.kick()
		})
	}
}

// DropFromMemory removes every message of the given author keys from the conversations in memory, and the checks that
// wait for their later messages, so that the last message of a person never goes out as somebody else's context. It
// belongs to Hold: call it while it is held (it takes no lock itself). The function it returns puts back what was
// removed, for an erasure that did not happen: call it before the hold is released.
func (s *Service) DropFromMemory(keys []string) (restore func()) {
	gone := map[string]bool{}
	for _, k := range keys {
		gone[k] = true
	}
	type saved struct {
		ck      convKey
		c       *conversation
		msgs    []*message
		waiting []*message
	}
	var before []saved
	for ck, c := range s.convs {
		before = append(before, saved{ck, c, append([]*message(nil), c.msgs...), append([]*message(nil), c.waiting...)})
		hit := func(m *message) bool {
			for _, k := range m.keys {
				if gone[k] {
					return true
				}
			}
			return false
		}
		msgs := c.msgs[:0]
		for _, m := range c.msgs {
			if !hit(m) {
				msgs = append(msgs, m)
			}
		}
		c.msgs = msgs
		w := c.waiting[:0]
		for _, m := range c.waiting {
			if !hit(m) {
				w = append(w, m)
			}
		}
		c.waiting = w
		if len(c.msgs) == 0 && len(c.waiting) == 0 {
			delete(s.convs, ck)
		}
	}
	return func() {
		for _, sv := range before {
			sv.c.msgs, sv.c.waiting = sv.msgs, sv.waiting
			s.convs[sv.ck] = sv.c
		}
	}
}

// Configured says whether a service may hold something about people: a check was sent to one (a mark that is never
// cleared, so clearing the address and the key does not make it "never set up"), or an address, a key or a name of a
// service is set. Without any of these no deletion is queued (nobody holds anything about the person).
func (s *Service) Configured() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.used != "" || s.cfg.settings.URL != "" || s.cfg.client != "" || s.cfg.keySet
}

func jsonUnmarshal(s string, v any) error { return jsonDecode([]byte(s), v) }

// ---- intake ----

func (s *Service) intakeLoop(ctx context.Context) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.intake:
			// nothing leaves the queue before opMu is held: an item in this goroutine's hand would be missed by Hold's drain
			s.opMu.Lock()
			s.drainLocked()
			s.opMu.Unlock()
		case <-tick.C:
			s.opMu.Lock()
			s.drainLocked()
			s.sweep(s.now())
			s.opMu.Unlock()
		}
	}
}

// drainLocked takes in what is queued now; opMu is held.
func (s *Service) drainLocked() {
	for {
		select {
		case it := <-s.in:
			s.handleItem(it)
		default:
			return
		}
	}
}

// Sync takes in what is queued now and moves the conversations on (the tick of the intake): tests call it instead of
// waiting for the goroutine.
func (s *Service) Sync() {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.drainLocked()
	s.sweep(s.now())
}

func (s *Service) handleItem(it item) {
	if !s.on.Load() {
		return
	}
	n, err := s.countOne(`SELECT COUNT(*) FROM chat_checks WHERE state IN ('waiting','ready')`)
	if err != nil {
		log.Printf("chat moderation: a message was dropped: the database did not answer")
		return
	}
	s.full.Store(n >= MaxUnsent)
	if n >= MaxUnsent {
		s.dropped.Add(1)
		return
	}
	m := newMessage(it.id, it.sn, it.p, s.keyer)
	if len(m.keys) == 0 {
		return
	}
	ck := keyOf(it.sn)
	c := s.convs[ck]
	if c == nil {
		c = &conversation{server: ck.server, channel: ck.channel, team: ck.team}
		s.convs[ck] = c
	}
	c.msgs = append(c.msgs, m)
	if len(c.msgs) > bufferSize {
		c.msgs = append([]*message(nil), c.msgs[len(c.msgs)-bufferSize:]...)
	}
	source, err := s.sourceOf(ck.server)
	if err == nil {
		list, _ := c.around(m, s.now())
		err = s.insertWaiting(it.sn, m, build(source, list, m, ck.channel))
	}
	if err != nil {
		c.msgs = c.msgs[:len(c.msgs)-1]
		s.dropped.Add(1)
		log.Printf("chat moderation: a message was dropped: the database did not take it")
		return
	}
	c.waiting = append(c.waiting, m)
	s.advance(c, s.now())
}

// sweep makes the checks ready whose conversation is over, forgets conversations nobody writes in, counts the unsent
// checks again (a full intake opens when they went) and picks up waiting rows that nothing in memory advances.
func (s *Service) sweep(now time.Time) {
	if n, err := s.countOne(`SELECT COUNT(*) FROM chat_checks WHERE state IN ('waiting','ready')`); err == nil {
		s.full.Store(n >= MaxUnsent)
	}
	s.adoptOrphans()
	for ck, c := range s.convs {
		s.advance(c, now)
		if len(c.waiting) == 0 && (len(c.msgs) == 0 || now.Sub(c.msgs[len(c.msgs)-1].at) > Gap) {
			delete(s.convs, ck)
		}
	}
}

// advance makes every waiting check of the conversation ready whose context is complete.
func (s *Service) advance(c *conversation, now time.Time) {
	rest := c.waiting[:0]
	for _, m := range c.waiting {
		list, complete := c.around(m, now)
		if !complete {
			rest = append(rest, m)
			continue
		}
		source, err := s.sourceOf(c.server)
		if err == nil {
			err = s.makeReady(m, build(source, list, m, c.channel))
		}
		if err != nil { // try again at the next step
			rest = append(rest, m)
			continue
		}
		s.kick()
	}
	c.waiting = rest
}

// adoptOrphans makes ready the rows that wait in the table but in no conversation in memory (the answer of a commit was
// lost, or making them ready failed at the start): they go out with the context they have. opMu is held, so nothing in
// memory is half made.
func (s *Service) adoptOrphans() {
	inMemory := map[string]bool{}
	for _, c := range s.convs {
		for _, m := range c.waiting {
			inMemory[m.checkID] = true
		}
	}
	rows, err := s.db.DB.Query(`SELECT id FROM chat_checks WHERE state=?`, CheckWaiting)
	if err != nil {
		return
	}
	var orphans []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil && !inMemory[id] {
			orphans = append(orphans, id)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return
	}
	for _, id := range orphans {
		if res, err := s.db.DB.Exec(`UPDATE chat_checks SET state=? WHERE id=? AND state=?`, CheckReady, id, CheckWaiting); err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				s.kick()
			}
		}
	}
}

var errUnavailable = errors.New("chatmod: the database did not answer")

func (s *Service) countOne(q string, args ...any) (int, error) {
	var n int
	err := s.db.DB.QueryRow(q, args...).Scan(&n)
	return n, err
}

func rollbackOn(tx *sql.Tx, err *error) {
	if *err != nil {
		tx.Rollback()
	}
}
