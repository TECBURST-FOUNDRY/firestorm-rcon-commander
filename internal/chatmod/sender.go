// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// The waits of the sender.
const (
	firstBackoff   = 5 * time.Second
	maxBackoff     = 5 * time.Minute
	defaultBusy    = 30 * time.Second
	maxRetryAfter  = time.Hour
	idleWake       = 30 * time.Second
	requestTimeout = 30 * time.Second
)

// response is the answer to one request: the status, the header, the code of the error body, and an error when there was
// no answer.
type response struct {
	status int
	header http.Header
	body   []byte
	code   string
	err    error
}

var codeRe = regexp.MustCompile(`^[a-z_]{1,32}$`)

// call sends one request to the address that was saved, with the key that was saved. The origin of the request is
// the saved one by construction and no redirect is followed (the client refuses), so the key goes to no other
// host. Only the status and the code of an error are used: its text may quote the message.
func (s *Service) call(ctx context.Context, cfg config, method, path string, body []byte) response {
	u := *cfg.base
	u.Path = strings.TrimRight(cfg.base.Path, "/") + path
	if Origin(&u) != cfg.origin {
		return response{err: errors.New("origin")}
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	s.mu.Lock()
	s.cancelReq = cancel
	if s.waiters > 0 { // Hold, Save or Test wait for this step: do not make them wait for a request
		cancel()
	}
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		s.cancelReq = nil
		s.mu.Unlock()
	}()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return response{err: err}
	}
	req.Header.Set("Authorization", "Bearer "+cfg.key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.hc.Do(req)
	if err != nil {
		return response{err: errors.New(reasonOf(err))}
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxAnswer))
	r := response{status: resp.StatusCode, header: resp.Header, body: b}
	if err != nil && resp.StatusCode < 300 {
		r.err = errors.New("read")
		return r
	}
	var e struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(b, &e) == nil && codeRe.MatchString(e.Code) {
		r.code = e.Code
	}
	return r
}

// reasonOf says in a word why there was no answer. The error itself names the address and could quote more.
func reasonOf(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		if ue.Timeout() {
			return "timeout"
		}
		if errors.Is(ue.Err, context.Canceled) {
			return "canceled"
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "no connection"
}

// ---- the sender ----

func (s *Service) sendLoop(ctx context.Context) {
	for {
		did := s.step(ctx)
		if ctx.Err() != nil {
			return
		}
		if did {
			continue
		}
		wait := idleWake
		if d := s.untilNext(); d > 0 && d < wait {
			wait = d
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-s.wake:
		case <-t.C:
		}
		t.Stop()
	}
}

// untilNext is how long until the sender has something to do again: the end of a pause or of a backoff, a probe.
func (s *Service) untilNext() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var next time.Time
	pick := func(t time.Time) {
		if t.After(now) && (next.IsZero() || t.Before(next)) {
			next = t
		}
	}
	pick(s.pauseUntil)
	if s.stopped != "" {
		pick(s.nextProbe)
	}
	for _, b := range s.backoff {
		pick(b.next)
	}
	if next.IsZero() {
		return 0
	}
	return next.Sub(now) + time.Millisecond
}

// Step does one thing the sender has to do (one request) and says whether it did anything. The loop calls it; tests call
// it with their clock.
func (s *Service) Step(ctx context.Context) bool { return s.step(ctx) }

func (s *Service) step(ctx context.Context) bool {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	s.mu.Lock()
	cfg, stopped, verified := s.cfg, s.stopped, s.verified
	pause := s.pauseUntil
	s.mu.Unlock()
	now := s.now()
	if !cfg.ready() {
		return false
	}
	if stopped != "" {
		return s.probeIfDue(ctx, cfg, now)
	}
	if now.Before(pause) {
		return false
	}
	if !verified { // nothing but the name of the service is asked until it is the one the checks belong to
		if !s.due(statusKey, now) {
			return false
		}
		return s.probe(ctx, cfg, now, "")
	}
	// a list that cannot be read ends the step: the sender looks again at its next wake, and sends nothing in the meantime
	did, err := s.sendDeletion(ctx, cfg, now)
	if err != nil || did {
		return did
	}
	if did, err = s.sendVerdict(ctx, cfg, now); err != nil || did {
		return did
	}
	if !s.on.Load() {
		return false
	}
	return s.sendCheck(ctx, cfg, now)
}

// statusKey is the backoff key of the question for the name of the service.
const statusKey = "status"

// due says whether an item may be tried now.
func (s *Service) due(key string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.backoff[key]
	return b == nil || !now.Before(b.next)
}

// fail records the failure of an item with a growing wait: the service did not answer or answered with something that
// does not help.
func (s *Service) fail(key string, now time.Time) {
	s.holdOff(key, now)
	s.mu.Lock()
	s.lastFailed = true
	s.mu.Unlock()
}

// holdOff makes an item wait with a growing wait without saying the service is away: a write to our own database failed
// after the service had answered. Without the wait the same request would go out again at once, for ever.
func (s *Service) holdOff(key string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.backoff[key]
	if b == nil {
		b = &backoff{}
		s.backoff[key] = b
	}
	b.fails++
	d := firstBackoff << min(b.fails-1, 10)
	if d > maxBackoff {
		d = maxBackoff
	}
	b.next = now.Add(d)
}

func (s *Service) succeed(key string) {
	s.mu.Lock()
	delete(s.backoff, key)
	s.lastOK, s.lastFailed = true, false
	s.mu.Unlock()
}

func (s *Service) forget(key string) {
	s.mu.Lock()
	delete(s.backoff, key)
	s.mu.Unlock()
}

// prune drops the waits of the items of one kind (the prefix of their key) that are no longer in ids: their row is gone.
func (s *Service) prune(prefix string, ids []string) {
	live := make(map[string]bool, len(ids))
	for _, id := range ids {
		live[prefix+id] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.backoff {
		if strings.HasPrefix(k, prefix) && !live[k] {
			delete(s.backoff, k)
		}
	}
}

// listIDs reads the first column of a query as text: the items of one kind, all of them, so that the first one that is due
// is found whatever the ones before it are doing (a list cut at some number would be blocked by items that wait).
func (s *Service) listIDs(q string, args ...any) ([]string, error) {
	rows, err := s.db.DB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// outcome is what an answer means for the item that was sent.
type outcome int

const (
	done      outcome = iota // it worked
	dropIt                   // the service refuses this item for good
	stopAll                  // the address or the key is wrong: everything stops
	pauseAll                 // busy: everything waits
	tryAgain                 // not now: this item waits longer each time
	badAnswer                // a success status with something that is no answer of the service: a proxy
)

// judge reads an answer by the table of errors of the contract. notFoundIsAnswer: the item is a verdict, for which 404 with
// the code not_found is an answer (the check is gone); for everything else a 404 means that the address is wrong.
func (s *Service) judge(r response, now time.Time) (outcome, string) {
	if r.err != nil {
		return tryAgain, ""
	}
	switch {
	case r.status >= 200 && r.status < 300:
		return done, ""
	case r.status >= 300 && r.status < 400:
		return stopAll, StateWrongAddress
	case r.status == 401:
		return stopAll, StateUnauthorized
	case r.status == 404:
		return stopAll, StateWrongAddress
	case r.status == 429 || r.status == 503:
		s.mu.Lock()
		s.pauseUntil = now.Add(retryAfter(r.header, now))
		s.lastFailed = true
		s.mu.Unlock()
		return pauseAll, ""
	case r.status == 400 || r.status == 409 || r.status == 410 || r.status == 413 || r.status == 415 || r.status == 422:
		return dropIt, ""
	}
	return tryAgain, ""
}

// retryAfter reads Retry-After: seconds or a date; between a second and an hour, thirty seconds when it is missing.
func retryAfter(h http.Header, now time.Time) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return defaultBusy
	}
	var d time.Duration
	if n, err := strconv.Atoi(v); err == nil {
		d = time.Duration(n) * time.Second
	} else if t, err := http.ParseTime(v); err == nil {
		d = t.Sub(now)
	} else {
		return defaultBusy
	}
	return max(time.Second, min(d, maxRetryAfter))
}

// stop stops the sender with a reason the settings page shows; probing starts.
func (s *Service) stop(reason string, now time.Time) {
	s.mu.Lock()
	s.stopped = reason
	s.since = now
	s.nextProbe = now.Add(ProbeEvery)
	s.lastOK = false
	s.mu.Unlock()
	log.Printf("chat moderation: stopped sending: %s", reason)
}

func (s *Service) recover(now time.Time) {
	s.mu.Lock()
	was := s.stopped
	s.stopped = ""
	s.since = now
	s.lastOK, s.lastFailed = true, false
	s.pauseUntil = time.Time{}
	s.mu.Unlock()
	if was != "" {
		log.Printf("chat moderation: sending again")
	}
}

// ---- probe and the name of the service ----

type statusAnswer struct {
	Client       string `json:"client"`
	ContextReady bool   `json:"context_ready"`
}

// getStatus asks GET /v1/status. ok: the answer is the service's. A 2xx that is no such answer is a proxy.
func (s *Service) getStatus(ctx context.Context, cfg config) (a statusAnswer, r response, valid bool) {
	r = s.call(ctx, cfg, http.MethodGet, "/v1/status", nil)
	if r.err == nil && r.status == 200 && json.Unmarshal(r.body, &a) == nil && a.Client != "" {
		return a, r, true
	}
	return a, r, false
}

// probeIfDue asks the service whether it works again, every ProbeEvery while stopped.
func (s *Service) probeIfDue(ctx context.Context, cfg config, now time.Time) bool {
	s.mu.Lock()
	due, reason := !now.Before(s.nextProbe), s.stopped
	s.mu.Unlock()
	if !due {
		return false
	}
	return s.probe(ctx, cfg, now, reason)
}

// probe asks GET /v1/status. A service that answers with the name we know is the one the checks belong to: sending
// goes on and the service counts as verified. Another name stops sending until the operator saves again. reason is the
// state while stopped, "" when the sender is not stopped and only asks for the name. An answer that is none, a service
// that does not answer or is busy makes the next question wait longer each time.
func (s *Service) probe(ctx context.Context, cfg config, now time.Time, reason string) bool {
	a, r, valid := s.getStatus(ctx, cfg)
	s.mu.Lock()
	s.nextProbe = now.Add(ProbeEvery)
	s.mu.Unlock()
	if valid {
		return s.acceptClient(cfg, a.Client, now, reason)
	}
	oc, why := s.judge(r, now)
	switch {
	case oc == stopAll:
		s.setStopped(why, now)
	case oc == done: // a 2xx that is not the answer of the service: a proxy
		s.setStopped(StateWrongAddress, now)
	case oc == pauseAll: // busy: judge set the pause
	default:
		s.fail(statusKey, now)
	}
	return true
}

func (s *Service) setStopped(reason string, now time.Time) {
	s.mu.Lock()
	changed := s.stopped != reason
	s.stopped = reason
	if changed {
		s.since = now
	}
	s.nextProbe = now.Add(ProbeEvery)
	s.mu.Unlock()
}

// acceptClient compares the name the service gave with the one stored at the first success. The same name makes the
// service verified; another name stops sending until the settings are saved again; a first name is stored.
func (s *Service) acceptClient(cfg config, name string, now time.Time, reason string) bool {
	switch {
	case cfg.client == "":
		if err := s.db.SetSetting(ClientSetting, name); err != nil {
			s.holdOff(statusKey, now) // the name is learned again at the next try
			return true
		}
		s.mu.Lock()
		s.cfg.client = name
		s.verified = true
		s.mu.Unlock()
		s.succeed(statusKey)
		s.recover(now)
	case cfg.client == name:
		if reason != StateOtherClient {
			s.mu.Lock()
			s.verified = true
			s.mu.Unlock()
			s.succeed(statusKey)
			s.recover(now)
		}
	default:
		s.setStopped(StateOtherClient, now)
		log.Printf("chat moderation: the service answers under another name than before: stopped until the settings are saved again")
	}
	return true
}

// ---- deletions ----

// sendDeletion sends the first deletion that is due. It says whether it did something; an error is a list that could not
// be read.
func (s *Service) sendDeletion(ctx context.Context, cfg config, now time.Time) (bool, error) {
	ids, err := s.listIDs(`SELECT id FROM chat_deletions WHERE done_at='' AND refused='' ORDER BY id`)
	if err != nil {
		return false, err
	}
	s.prune("d:", ids)
	for _, sid := range ids {
		key := "d:" + sid
		if !s.due(key, now) {
			continue
		}
		var kind, payload string
		if err := s.db.DB.QueryRow(`SELECT kind, payload FROM chat_deletions WHERE id=? AND done_at='' AND refused=''`, sid).Scan(&kind, &payload); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return false, err
		}
		var r response
		switch kind {
		case DeleteCheck:
			r = s.call(ctx, cfg, http.MethodDelete, "/v1/checks/"+url.PathEscape(payload), nil)
		default:
			var keys []string
			if json.Unmarshal([]byte(payload), &keys) != nil || len(keys) == 0 {
				if err := s.refuse(sid, 0, "bad_payload", now); err != nil {
					s.holdOff(key, now)
				}
				return true, nil
			}
			body, _ := json.Marshal(map[string]any{"keys": keys})
			r = s.call(ctx, cfg, http.MethodPost, "/v1/authors/delete", body)
		}
		oc, why := s.judge(r, now)
		switch oc {
		case done:
			deleted, ok := 0, true
			if kind == DeleteAuthors {
				var a struct {
					Deleted *int `json:"deleted"`
				}
				ok = json.Unmarshal(r.body, &a) == nil && a.Deleted != nil
				if ok {
					deleted = *a.Deleted
				}
			} else {
				ok = r.status == http.StatusNoContent
			}
			if !ok { // a 2xx that is not the answer of the service: it did not arrive
				s.stop(StateWrongAddress, now)
				return true, nil
			}
			if _, err := s.db.DB.Exec(`UPDATE chat_deletions SET done_at=?, deleted=? WHERE id=?`, store.Time(now), deleted, sid); err != nil {
				s.holdOff(key, now) // it is asked again after a wait: deleting twice is harmless
				return true, nil
			}
			s.succeed(key)
		case dropIt: // refused: the person is still stored there; it stays in the list and the operator sees it
			if err := s.refuse(sid, r.status, r.code, now); err != nil {
				s.holdOff(key, now)
				return true, nil
			}
			s.forget(key)
		case stopAll:
			s.stop(why, now)
		case tryAgain:
			s.fail(key, now)
		}
		return true, nil
	}
	return false, nil
}

// refuse keeps a deletion the service refuses, with the status and the code, where the operator sees it.
func (s *Service) refuse(id string, status int, code string, now time.Time) error {
	j, _ := json.Marshal(Refusal{At: now.UTC(), Status: status, Code: code})
	_, err := s.db.DB.Exec(`UPDATE chat_deletions SET refused=? WHERE id=?`, string(j), id)
	return err
}

// Refusal is a deletion the service refused.
type Refusal struct {
	At     time.Time `json:"at"`
	Status int       `json:"status"`
	Code   string    `json:"code"`
}

// ---- verdicts ----

// sendVerdict sends the first verdict that is due.
func (s *Service) sendVerdict(ctx context.Context, cfg config, now time.Time) (bool, error) {
	ids, err := s.listIDs(`SELECT id FROM chat_checks WHERE verdict_state=? AND state=? ORDER BY verdict_at, id`, VerdictQueued, CheckScored)
	if err != nil {
		return false, err
	}
	s.prune("v:", ids)
	for _, id := range ids {
		key := "v:" + id
		if !s.due(key, now) {
			continue
		}
		var verdict string
		if err := s.db.DB.QueryRow(`SELECT verdict FROM chat_checks WHERE id=? AND verdict_state=? AND state=?`, id, VerdictQueued, CheckScored).Scan(&verdict); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return false, err
		}
		body, _ := json.Marshal(map[string]string{"verdict": verdict})
		r := s.call(ctx, cfg, http.MethodPut, "/v1/checks/"+url.PathEscape(id)+"/review", body)
		// only the verdict that was sent: one changed in the meantime stays queued
		set := func(state string) error {
			_, err := s.db.DB.Exec(`UPDATE chat_checks SET verdict_state=? WHERE id=? AND verdict=? AND verdict_state=?`, state, id, verdict, VerdictQueued)
			return err
		}
		if r.err == nil && r.status == http.StatusNotFound && r.code == "not_found" {
			if err := set(VerdictGone); err != nil {
				s.holdOff(key, now)
				return true, nil
			}
			s.forget(key)
			return true, nil
		}
		oc, why := s.judge(r, now)
		switch oc {
		case done:
			if r.status != http.StatusNoContent {
				s.stop(StateWrongAddress, now)
				return true, nil
			}
			// the service keeps what it was told for good: remember where, before the verdict counts as sent
			if err := s.markReviewed(cfg.origin); err != nil {
				s.holdOff(key, now)
				return true, nil
			}
			if err := set(VerdictSent); err != nil {
				s.holdOff(key, now)
				return true, nil
			}
			s.succeed(key)
		case dropIt: // the service will not take it: it is not retried for ever
			if err := set(VerdictGone); err != nil {
				s.holdOff(key, now)
				return true, nil
			}
			s.forget(key)
		case stopAll:
			s.stop(why, now)
		case tryAgain:
			s.fail(key, now)
		}
		return true, nil
	}
	return false, nil
}

// markReviewed remembers the origin a verdict was delivered to.
func (s *Service) markReviewed(origin string) error {
	s.mu.Lock()
	same := s.reviewed == origin
	s.mu.Unlock()
	if same {
		return nil
	}
	if err := s.db.SetSetting(ReviewedSetting, origin); err != nil {
		return err
	}
	s.mu.Lock()
	s.reviewed = origin
	s.mu.Unlock()
	return nil
}

// markUsed remembers the origin a check is about to be sent to (before the first one goes there: a crash must not leave a
// service that holds a check but is not known to).
func (s *Service) markUsed(origin string) error {
	s.mu.Lock()
	same := s.used == origin
	s.mu.Unlock()
	if same {
		return nil
	}
	if err := s.db.SetSetting(UsedSetting, origin); err != nil {
		return err
	}
	s.mu.Lock()
	s.used = origin
	s.mu.Unlock()
	return nil
}

// ---- checks ----

// sendCheck sends the first check that is due, and gives up the ones that were tried for too long.
func (s *Service) sendCheck(ctx context.Context, cfg config, now time.Time) bool {
	rows, err := s.db.DB.Query(`SELECT id, first_try_at FROM chat_checks WHERE state=? ORDER BY ts, id`, CheckReady)
	if err != nil {
		return false
	}
	type pending struct{ id, tried string }
	var list []pending
	var ids []string
	for rows.Next() {
		var p pending
		if rows.Scan(&p.id, &p.tried) != nil {
			rows.Close()
			return false
		}
		list = append(list, p)
		ids = append(ids, p.id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return false
	}
	s.prune("c:", ids)
	s.prune("g:", ids)
	acted := false
	for _, p := range list {
		key := "c:" + p.id
		// giving up does not wait for the pause of a request that failed; it waits only for itself, when the database
		// would not take it
		if t := store.ParseTime(p.tried); p.tried != "" && now.Sub(t) >= GiveUp {
			gkey := "g:" + p.id
			if !s.due(gkey, now) {
				continue
			}
			if err := s.giveUp(p.id, now); err != nil {
				s.holdOff(gkey, now)
				continue
			}
			s.forget(gkey)
			s.forget(key)
			acted = true
			continue
		}
		if !s.due(key, now) {
			continue
		}
		var request string
		if err := s.db.DB.QueryRow(`SELECT request FROM chat_checks WHERE id=? AND state=?`, p.id, CheckReady).Scan(&request); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return acted
		}
		// the service will hold something from this request on: the mark comes first
		if err := s.markUsed(cfg.origin); err != nil {
			s.holdOff(key, now)
			return true
		}
		if p.tried == "" {
			res, err := s.db.DB.Exec(`UPDATE chat_checks SET first_try_at=? WHERE id=? AND state=?`, store.Time(now), p.id, CheckReady)
			if err != nil {
				s.holdOff(key, now)
				return true
			}
			if n, _ := res.RowsAffected(); n == 0 {
				continue
			}
		}
		r := s.call(ctx, cfg, http.MethodPost, "/v1/checks", []byte(request))
		oc, why := s.judge(r, now)
		switch oc {
		case done:
			ok, err := s.scored(p.id, r.body, now)
			switch {
			case err != nil: // the service has it; what it said is stored when the database works, by asking again
				s.holdOff(key, now)
			case !ok:
				s.restoreTry(p.id, p.tried)
				s.stop(StateWrongAddress, now)
			default:
				s.succeed(key)
			}
		case dropIt:
			if err := s.dropCheck(p.id); err != nil {
				s.holdOff(key, now)
			} else {
				s.forget(key)
			}
		case stopAll:
			s.restoreTry(p.id, p.tried) // it was not stored there: the ten minutes start again after the stop
			s.stop(why, now)
		case tryAgain:
			s.fail(key, now)
		case pauseAll:
		}
		return true
	}
	return acted
}

// restoreTry puts the time of the first try back after a stop. When that fails the check is given up a little early at
// worst, which the service tolerates (it is then deleted there), so the error is not acted on.
func (s *Service) restoreTry(id, tried string) {
	_, _ = s.db.DB.Exec(`UPDATE chat_checks SET first_try_at=? WHERE id=? AND state=?`, tried, id, CheckReady)
}

// giveUp ends a check that was tried for ten minutes: it is failed, and the service may hold it, so its deletion is queued.
func (s *Service) giveUp(id string, now time.Time) (err error) {
	tx, err := s.db.DB.Begin()
	if err != nil {
		return err
	}
	defer rollbackOn(tx, &err)
	res, err := tx.Exec(`UPDATE chat_checks SET state=? WHERE id=? AND state=?`, CheckFailed, id, CheckReady)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		// whatever a person decided meanwhile: the service may hold the check, and the verdict never reaches it
		if err = QueueCheckDeletion(tx, id, now); err != nil {
			return err
		}
		// a decision on a check that is no longer there is not "queued" for ever; deciding again queues it anew
		if _, err = tx.Exec(`UPDATE chat_checks SET verdict_state=? WHERE id=? AND verdict_state=?`, VerdictGone, id, VerdictQueued); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	log.Printf("chat moderation: a check was given up after %s", GiveUp)
	return nil
}

// dropCheck removes a check the service refuses: it was not stored there.
func (s *Service) dropCheck(id string) (err error) {
	tx, err := s.db.DB.Begin()
	if err != nil {
		return err
	}
	defer rollbackOn(tx, &err)
	if _, err = tx.Exec(`DELETE FROM chat_check_authors WHERE check_id=?`, id); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM chat_checks WHERE id=? AND state=?`, id, CheckReady); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	log.Printf("chat moderation: a check was refused by the service and dropped")
	return nil
}

// Rating is the score of one kind of message, the threshold of the service and whether the score reached it.
type Rating = rating

type rating struct {
	Score     float64 `json:"score"`
	Threshold float64 `json:"threshold"`
	Flagged   bool    `json:"flagged"`
}

type verdictAnswer struct {
	ID        string  `json:"id"`
	ExpiresAt *string `json:"expires_at"`
	Review    *string `json:"review"`
	Language  struct {
		Code string `json:"code"`
	} `json:"language"`
	Abuse *rating `json:"abuse"`
	Spam  *rating `json:"spam"`
	Model string  `json:"model"`
}

// Scores are what the service said about a message (shown after a person decided).
type Scores struct {
	Abuse *rating `json:"abuse"`
	Spam  *rating `json:"spam"`
}

// scored stores the answer of the service. ok is false for an answer that is not one (a proxy's page); err is a database
// that did not take it.
func (s *Service) scored(id string, body []byte, now time.Time) (ok bool, err error) {
	var a verdictAnswer
	if json.Unmarshal(body, &a) != nil || !strings.EqualFold(a.ID, id) || a.Abuse == nil {
		return false, nil
	}
	review := ""
	if a.Review != nil {
		review = *a.Review
	}
	switch review {
	case "", "flagged", "borderline", "sample":
	default:
		review = ""
	}
	expires := ""
	if a.ExpiresAt != nil {
		if t, err := time.Parse(time.RFC3339, *a.ExpiresAt); err == nil {
			expires = store.Time(t)
		}
	}
	scores, _ := json.Marshal(Scores{Abuse: a.Abuse, Spam: a.Spam})
	// only a check that is still ready: one that was discarded in the meantime stays gone (its deletion is queued)
	_, err = s.db.DB.Exec(`UPDATE chat_checks SET state=?, scored_at=?, review=?, expires_at=?, language=?, scores=?, model=?, request='' WHERE id=? AND state=?`,
		CheckScored, store.Time(now), review, expires, cutText(a.Language.Code, 16), string(scores), cutText(a.Model, 64), id, CheckReady)
	return err == nil, err
}

func cutText(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
