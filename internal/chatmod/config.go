// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// SaveInput is a change of the settings. Key nil leaves the key as it is; a pointer to "" removes it.
type SaveInput struct {
	Enabled bool
	URL     string
	Key     *string
	// NewService confirms that the address moves to another origin although the service holds checks or reviewed messages
	// that stay there: verdicts and deletions reach only the new service from then on.
	NewService bool
}

// Settings returns what is stored and whether a key is set. The key itself never leaves the service.
func (s *Service) Settings() (Settings, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.settings, s.cfg.keySet
}

// outstanding counts the deletions the service has not confirmed: waiting ones and refused ones (the person is still
// stored there).
func (s *Service) outstanding() (int, error) {
	return s.countOne(`SELECT COUNT(*) FROM chat_deletions WHERE done_at=''`)
}

// holdsSomething says whether the service behind the saved address holds checks or reviewed messages: a check that was
// scored and is still counted here, one that was tried and may be stored there, a verdict still to be sent, or a verdict
// that was delivered (reviewed messages are kept there for good).
func (s *Service) holdsSomething(reviewed string) (bool, error) {
	if reviewed != "" {
		return true, nil
	}
	n, err := s.countOne(`SELECT COUNT(*) FROM chat_checks WHERE state=? OR verdict<>'' OR (state=? AND first_try_at<>'')`, CheckScored, CheckReady)
	return n > 0, err
}

// Confirms says whether saving this address without a key confirms a service that answered under another name (state
// other_client): the same address, no key. A save that brings a key does not confirm anything: it is checked against the
// name that was stored.
func (s *Service) Confirms(rawURL string, key *string) bool {
	if key != nil && strings.TrimSpace(*key) != "" {
		return false
	}
	u, err := ParseURL(rawURL)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped == StateOtherClient && err == nil && Origin(u) == s.cfg.origin
}

// Save changes the settings. It takes the locks like Hold does, after the request in flight was cancelled, so an answer of
// the old host never lands in the new settings. The address and the sealed key are written in one transaction, so a crash
// never leaves the old key with a new host. A new origin needs the key in the same request. While deletions are
// outstanding neither the address nor the key can be cleared, the service cannot move to another origin than the one a check
// was last sent to, and a service of another name cannot be confirmed. A move while the service holds checks or reviewed
// messages needs NewService. After a save that changes the key or the address the sender asks the service for its name
// before it sends anything.
// Switching off drops every check that was not sent yet (and queues the deletion of one that may have arrived).
func (s *Service) Save(in SaveInput) error {
	s.lockSend()
	defer s.sendMu.Unlock()
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.drainLocked()
	s.mu.Lock()
	old, stopped, used, reviewed := s.cfg, s.stopped, s.used, s.reviewed
	s.mu.Unlock()

	raw := strings.TrimSpace(in.URL)
	var base = old.base
	origin := ""
	if raw != "" {
		u, err := ParseURL(raw)
		if err != nil {
			return err
		}
		base, origin = u, Origin(u)
		raw = u.String()
	} else {
		base = nil
	}
	key, keySet, keyGiven := old.key, old.keySet, false
	if in.Key != nil {
		k := strings.TrimSpace(*in.Key)
		key, keySet, keyGiven = k, k != "", k != ""
	}
	if in.Enabled && (raw == "" || !keySet) {
		return ErrIncomplete
	}
	originChanged := origin != old.origin
	if originChanged && raw != "" && !keyGiven {
		return ErrKeyNeeded
	}
	// the origin the data went to: the saved one, and after the address was cleared the last one a check was sent to
	last := old.origin
	if last == "" {
		last = used
	}
	moved := origin != "" && last != "" && origin != last
	clearing := raw == "" && old.settings.URL != "" || in.Key != nil && !keySet && old.keySet
	confirming := stopped == StateOtherClient && !keyGiven && origin == old.origin && raw != ""
	if clearing || confirming || moved {
		n, err := s.outstanding()
		if err != nil {
			return err
		}
		if n > 0 {
			return ErrDeletionsPending
		}
	}
	if moved && !in.NewService {
		held, err := s.holdsSomething(reviewed)
		if err != nil {
			return err
		}
		if held {
			return ErrServiceInUse
		}
	}
	// the name of the service stays when the key or the address is only cleared: what comes next is compared with it. It
	// goes when the operator moves to another service or confirms one, and when nothing was ever sent (nothing is bound to it)
	client := old.client
	if moved || confirming || originChanged && used == "" {
		client = ""
	}
	if moved {
		reviewed = ""
	}
	changesTarget := keyGiven || raw != old.settings.URL || clearing
	sealed := ""
	if keySet {
		if keyGiven {
			var err error
			if sealed, err = s.box.Seal(key, KeyAAD); err != nil {
				return err
			}
		} else if enc, _, err := s.db.SettingErr(KeySetting); err != nil {
			return err
		} else {
			sealed = enc
		}
	}
	now := s.now()
	tx, err := s.db.DB.Begin()
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tx.Rollback()
		}
	}()
	set := func(k, v string) error {
		_, e := tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, k, v)
		return e
	}
	settings := Settings{Enabled: in.Enabled, URL: raw}
	if err = set(SettingKey, encodeSettings(settings)); err != nil {
		return err
	}
	if err = set(KeySetting, sealed); err != nil {
		return err
	}
	if err = set(ClientSetting, client); err != nil {
		return err
	}
	if err = set(ReviewedSetting, reviewed); err != nil {
		return err
	}
	if !in.Enabled { // what was not sent is not sent any more
		if _, err = s.removeRows(tx, now, `state IN ('waiting','ready')`); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if !in.Enabled {
		s.convs = map[convKey]*conversation{}
	}
	s.mu.Lock()
	s.cfg = config{settings: settings, key: key, keySet: keySet, keyLost: old.keyLost && !keyGiven && keySet, base: base, origin: origin, client: client}
	if !keySet {
		s.cfg.key = ""
	}
	s.on.Store(in.Enabled)
	if confirming || changesTarget {
		s.stopped = ""
	}
	if changesTarget || client != old.client {
		s.verified = false
	}
	s.reviewed = reviewed
	s.pauseUntil = time.Time{}
	s.nextProbe = now // a stopped sender asks at once whether it works now
	s.lastOK, s.lastFailed = false, false
	s.since = now
	s.backoff = map[string]*backoff{}
	s.mu.Unlock()
	s.kick()
	return nil
}

// Status is what the settings page shows.
type Status struct {
	Enabled bool
	URL     string
	KeySet  bool
	State   string
	Since   time.Time
	// Dropped counts messages lost because a queue was full.
	Dropped int64
	// Skipped counts messages refused because the list of the players of their server was not read yet.
	Skipped int64
	// Waiting are the checks not sent yet; Open the flagged ones nobody decided.
	Waiting, Open int
	// Pending are deletions on their way, Refused the ones the service refused (they stay in the list).
	Pending int
	Refused []Refusal
}

// Address is the address of the service, as stored.
func (s Status) Address() string { return s.URL }

// Status reads the settings and the state of the connection.
func (s *Service) Status() (Status, error) {
	s.mu.Lock()
	cfg, stopped, since := s.cfg, s.stopped, s.since
	lastOK, lastFailed := s.lastOK, s.lastFailed
	s.mu.Unlock()
	st := Status{Enabled: cfg.settings.Enabled, URL: cfg.settings.URL, KeySet: cfg.keySet, Since: since, Dropped: s.dropped.Load(), Skipped: s.skipped.Load()}
	switch {
	case cfg.keyLost:
		st.State = StateKeyUnreadable
	case stopped != "":
		st.State = stopped
	case !cfg.settings.Enabled:
		st.State = StateOff
	case !cfg.ready():
		st.State = StateNotReady
	case lastFailed:
		st.State = StateUnavailable
	case lastOK:
		st.State = StateOK
	default:
		st.State = StateConnecting
	}
	var err error
	if st.Waiting, err = s.countOne(`SELECT COUNT(*) FROM chat_checks WHERE state IN ('waiting','ready')`); err != nil {
		return st, err
	}
	if st.Open, err = s.countOne(`SELECT COUNT(*) FROM chat_checks WHERE state=? AND review='flagged' AND verdict=''`, CheckScored); err != nil {
		return st, err
	}
	if st.Pending, err = s.countOne(`SELECT COUNT(*) FROM chat_deletions WHERE done_at='' AND refused=''`); err != nil {
		return st, err
	}
	rows, err := s.db.DB.Query(`SELECT refused FROM chat_deletions WHERE done_at='' AND refused<>'' ORDER BY id`)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var j string
		var r Refusal
		if rows.Scan(&j) == nil && jsonUnmarshal(j, &r) == nil {
			st.Refused = append(st.Refused, r)
		}
	}
	return st, rows.Err()
}

// PageVisible says whether the review page stays reachable: switched on, or flagged messages wait for a decision (a
// verdict still goes out when it is switched off).
func (s *Service) PageVisible() (bool, error) { return s.PageVisibleIn(nil) }

// PageVisibleIn is PageVisible for a person who may review only some servers: flagged messages count only there. nil
// means every server.
func (s *Service) PageVisibleIn(servers []string) (bool, error) {
	if s.on.Load() {
		return true, nil
	}
	if servers != nil && len(servers) == 0 {
		return false, nil
	}
	q, args := `SELECT COUNT(*) FROM chat_checks WHERE state=? AND review='flagged' AND verdict=''`, []any{CheckScored}
	if servers != nil {
		q += ` AND server_id IN (` + placeholders(len(servers)) + `)`
		args = append(args, anys(servers)...)
	}
	n, err := s.countOne(q, args...)
	return n > 0, err
}

// The codes of a connection test (TestResult.Code): what is wrong, in a word. They never carry text of the service.
const (
	TestUnauthorized    = "unauthorized"      // the service refused the key
	TestWrongAddress    = "wrong_address"     // something answers, but it is not the service (or there is a redirect)
	TestNoConnection    = "no_connection"     // nobody answered (refused, no route, a certificate that does not fit)
	TestTimeout         = "timeout"           // it took too long
	TestRateLimited     = "rate_limited"      // the service asks to wait
	TestServiceError    = "service_error"     // the service itself is in trouble (a 5xx)
	TestUnexpected      = "unexpected_answer" // any other answer
	TestOtherClient     = "other_client"      // the key belongs to another name than the one the checks were sent under
	TestContextNotReady = "context_not_ready" // it works, but cannot score the context of a conversation yet
)

// ConnectionTestWait is how long a connection test waits for the service.
const ConnectionTestWait = 20 * time.Second

// TestResult is the answer of a connection test. OK says the service answered as the service and took the key; Code is
// "" or what is wrong (context_not_ready comes with OK: the connection works, scoring is not ready yet).
type TestResult struct {
	OK           bool
	ContextReady bool
	Code         string
}

// Test asks the service now, without sending anything: for the "test" button. It never stores a key: it uses the key and
// address it is given, or the stored ones. A key without an address, or an address of another origin than the stored one
// without a key, is refused (ErrKeyNeeded): the stored key does not go to a new host. Its answer is a code, never the
// text of the service.
func (s *Service) Test(ctx context.Context, rawURL, key string) (TestResult, error) {
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	use := cfg
	if strings.TrimSpace(rawURL) != "" {
		u, perr := ParseURL(rawURL)
		if perr != nil {
			return TestResult{}, perr
		}
		use.base, use.origin = u, Origin(u)
		if use.origin != cfg.origin && strings.TrimSpace(key) == "" {
			return TestResult{}, ErrKeyNeeded
		}
	}
	if k := strings.TrimSpace(key); k != "" {
		use.key, use.keyLost = k, false
	}
	if !use.ready() {
		return TestResult{}, ErrIncomplete
	}
	// a request of the sender that hangs must not eat the time of the test: it is cancelled (it is tried again later), and the
	// time of the test starts when it has the turn
	s.lockSend()
	defer s.sendMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, ConnectionTestWait)
	defer cancel()
	a, r, valid := s.getStatus(ctx, use)
	switch {
	case r.err != nil:
		switch r.err.Error() {
		case "timeout":
			return TestResult{Code: TestTimeout}, nil
		default:
			return TestResult{Code: TestNoConnection}, nil
		}
	case valid:
		res := TestResult{OK: true, ContextReady: a.ContextReady}
		switch {
		case use.origin == cfg.origin && cfg.client != "" && a.Client != cfg.client:
			res.Code = TestOtherClient
		case !a.ContextReady:
			res.Code = TestContextNotReady
		}
		return res, nil
	case r.status == 401 || r.status == 403:
		return TestResult{Code: TestUnauthorized}, nil
	case r.status == 404 || r.status >= 200 && r.status < 400:
		return TestResult{Code: TestWrongAddress}, nil
	case r.status == 429:
		return TestResult{Code: TestRateLimited}, nil
	case r.status >= 500:
		return TestResult{Code: TestServiceError}, nil
	}
	return TestResult{Code: TestUnexpected}, nil
}

// Probe is Test for callers that want an error: it says whether the service works and whether it can score context.
func (s *Service) Probe(rawURL, key string) (ok, contextReady bool, err error) {
	res, err := s.Test(contextBackground(), rawURL, key)
	if err != nil {
		return false, false, err
	}
	if res.Code != "" && res.Code != TestContextNotReady && res.Code != TestOtherClient {
		return false, false, errors.New(res.Code)
	}
	return res.OK, res.ContextReady, nil
}

// ---- checks as a person sees them ----

// Check is a stored check.
type Check struct {
	ID, ServerID, Channel, State string
	TS                           time.Time
	Messages                     []Message
	Review                       string
	ScoredAt, ExpiresAt          time.Time
	Language, Model              string
	Scores                       *Scores
	Verdict, VerdictBy           string
	VerdictAt                    time.Time
	VerdictState                 string
}

const checkCols = `id,server_id,ts,channel,state,messages,review,scored_at,expires_at,language,scores,model,verdict,verdict_by,verdict_at,verdict_state`

func scanCheck(r interface{ Scan(...any) error }) (Check, error) {
	var c Check
	var ts, msgs, scoredAt, expires, scores, verdictAt string
	if err := r.Scan(&c.ID, &c.ServerID, &ts, &c.Channel, &c.State, &msgs, &c.Review, &scoredAt, &expires, &c.Language, &scores, &c.Model, &c.Verdict, &c.VerdictBy, &verdictAt, &c.VerdictState); err != nil {
		return c, err
	}
	c.TS, c.ScoredAt, c.ExpiresAt, c.VerdictAt = store.ParseTime(ts), store.ParseTime(scoredAt), store.ParseTime(expires), store.ParseTime(verdictAt)
	jsonUnmarshal(msgs, &c.Messages)
	if scores != "" {
		var sc Scores
		if jsonUnmarshal(scores, &sc) == nil {
			c.Scores = &sc
		}
	}
	return c, nil
}

// ErrNoCheck: there is no such check on that server (or it is gone).
var ErrNoCheck = errors.New("chatmod: no such check")

// ErrBadVerdict: the verdict is none of abuse, spam, neither, unsure.
var ErrBadVerdict = errors.New("chatmod: the verdict is none of abuse, spam, neither, unsure")

// Get returns one check of a server.
func (s *Service) Get(serverID, id string) (Check, error) {
	c, err := scanCheck(s.db.DB.QueryRow(`SELECT `+checkCols+` FROM chat_checks WHERE id=? AND server_id=?`, id, serverID))
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNoCheck
	}
	return c, err
}

// SetVerdict records what a person decided; it is sent as soon as the check is scored (a person can be faster than
// the service), and again when it is changed. A check that was given up is queued again, for another ten minutes.
// who is the user who decided. Nothing of it is logged here.
func (s *Service) SetVerdict(serverID, id, verdict, who string) (Check, error) {
	switch verdict {
	case "abuse", "spam", "neither", "unsure":
	default:
		return Check{}, ErrBadVerdict
	}
	now := s.now()
	tx, err := s.db.DB.Begin()
	if err != nil {
		return Check{}, err
	}
	defer tx.Rollback()
	// a check that was given up is queued again by a verdict; while switched off no check is sent, so the verdict would wait
	// until the row is kept no longer: it is refused instead
	var state string
	if err := tx.QueryRow(`SELECT state FROM chat_checks WHERE id=? AND server_id=?`, id, serverID).Scan(&state); errors.Is(err, sql.ErrNoRows) {
		return Check{}, ErrNoCheck
	} else if err != nil {
		return Check{}, err
	}
	if state == CheckFailed && !s.on.Load() {
		return Check{}, ErrOff
	}
	res, err := tx.Exec(`UPDATE chat_checks SET verdict=?, verdict_by=?, verdict_at=?, verdict_state=? WHERE id=? AND server_id=?`,
		verdict, who, store.Time(now), VerdictQueued, id, serverID)
	if err != nil {
		return Check{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Check{}, ErrNoCheck
	}
	res, err = tx.Exec(`UPDATE chat_checks SET state=?, first_try_at='' WHERE id=? AND state=?`, CheckReady, id, CheckFailed)
	if err != nil {
		return Check{}, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		// the new ten minutes start with the next try, not now: nothing may be sendable at the moment. The service may hold
		// the check from the tries before; removeRows knows such a row by its verdict. The deletion that was queued when the
		// check was given up must not take it away again; one that went out already has made the service refuse the id for a
		// while, and the check is then dropped with the answer 410
		if _, err = tx.Exec(`DELETE FROM chat_deletions WHERE kind=? AND payload=? AND done_at='' AND refused=''`, DeleteCheck, id); err != nil {
			return Check{}, err
		}
	}
	// read the row before the commit: a read that fails afterwards would answer "nothing was changed" for a verdict that is stored
	c, err := scanCheck(tx.QueryRow(`SELECT `+checkCols+` FROM chat_checks WHERE id=? AND server_id=?`, id, serverID))
	if err != nil {
		return Check{}, err
	}
	if err = tx.Commit(); err != nil {
		return Check{}, err
	}
	s.forget("v:" + id)
	s.kick()
	return c, nil
}

// Filter selects checks for the review page.
type Filter struct {
	// View is "open" (flagged, no verdict), "other" (the rest without a verdict) or "done" (a verdict).
	View string
	// Servers limits the servers; nil means all (the caller passes what the person may see).
	Servers       []string
	Limit, Offset int
}

// List returns scored checks of a view, newest first, and how many there are in it. open is the number of flagged
// checks nobody decided in the servers (for the badge).
func (s *Service) List(f Filter) (items []Check, total, open int, err error) {
	where := `state=?`
	args := []any{CheckScored}
	switch f.View {
	case "open":
		where += ` AND verdict='' AND review='flagged'`
	case "other":
		where += ` AND verdict='' AND review<>'flagged'`
	case "done":
		where += ` AND verdict<>''`
	}
	scope := ""
	if f.Servers != nil {
		if len(f.Servers) == 0 {
			return nil, 0, 0, nil
		}
		scope = ` AND server_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(f.Servers)), ",") + `)`
		for _, id := range f.Servers {
			args = append(args, id)
		}
	}
	if total, err = s.countOne(`SELECT COUNT(*) FROM chat_checks WHERE `+where+scope, args...); err != nil {
		return nil, 0, 0, err
	}
	oargs := []any{CheckScored}
	if f.Servers != nil {
		oargs = append(oargs, args[1:]...)
	}
	if open, err = s.countOne(`SELECT COUNT(*) FROM chat_checks WHERE state=? AND verdict='' AND review='flagged'`+scope, oargs...); err != nil {
		return nil, 0, 0, err
	}
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.DB.Query(`SELECT `+checkCols+` FROM chat_checks WHERE `+where+scope+` ORDER BY ts DESC, id DESC LIMIT ? OFFSET ?`, append(args, limit, max(f.Offset, 0))...)
	if err != nil {
		return nil, 0, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		c, err := scanCheck(rows)
		if err != nil {
			return nil, 0, 0, err
		}
		items = append(items, c)
	}
	return items, total, open, rows.Err()
}
