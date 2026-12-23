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
	cfg, stopped := s.cfg, s.stopped
	pause := s.pauseUntil
	s.mu.Unlock()
	now := s.now()
	if !cfg.ready() {
		return s.housekeeping(now)
	}
	if stopped != "" {
		return s.probeIfDue(ctx, cfg, now)
	}
	if now.Before(pause) {
		return false
	}
	if cfg.client == "" {
		return s.learnClient(ctx, cfg, now)
	}
	return s.sendDeletion(ctx, cfg, now) || s.sendVerdict(ctx, cfg, now) || s.on.Load() && s.sendCheck(ctx, cfg, now)
}

// housekeeping is what the sender does while it cannot send: nothing.
func (s *Service) housekeeping(time.Time) bool { return false }

// due says whether an item may be tried now, and records a failure with a growing wait.
func (s *Service) due(key string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.backoff[key]
	return b == nil || !now.Before(b.next)
}

func (s *Service) fail(key string, now time.Time) {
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
	s.lastFailed = true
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

// probe asks GET /v1/status. A service that answers with the name we know ends the stop. Another name stops sending
// until the operator saves again (the checks belong to the name of the key). reason is the state while stopped.
func (s *Service) probe(ctx context.Context, cfg config, now time.Time, reason string) bool {
	a, r, valid := s.getStatus(ctx, cfg)
	s.mu.Lock()
	s.nextProbe = now.Add(ProbeEvery)
	s.mu.Unlock()
	switch {
	case valid:
		return s.acceptClient(cfg, a.Client, now, reason)
	case r.err == nil && r.status == 401:
		s.setStopped(StateUnauthorized, now)
	case r.err == nil && (r.status == 404 || r.status >= 300 && r.status < 400 || r.status >= 200 && r.status < 300):
		s.setStopped(StateWrongAddress, now)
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

// acceptClient compares the name the service gave with the one stored at the first success.
func (s *Service) acceptClient(cfg config, name string, now time.Time, reason string) bool {
	switch {
	case cfg.client == "":
		if err := s.db.SetSetting(ClientSetting, name); err != nil {
			return true // the name is learned again at the next try
		}
		s.mu.Lock()
		s.cfg.client = name
		s.mu.Unlock()
		s.recover(now)
	case cfg.client == name:
		if reason != StateOtherClient {
			s.recover(now)
		}
	default:
		s.setStopped(StateOtherClient, now)
		log.Printf("chat moderation: the service answers under another name than before: stopped until the settings are saved again")
	}
	return true
}

// learnClient asks for the name of the service before anything is sent to it.
func (s *Service) learnClient(ctx context.Context, cfg config, now time.Time) bool {
	return s.probe(ctx, cfg, now, "")
}

// ---- deletions ----

type deletion struct {
	id      int64
	kind    string
	payload string
}

func (s *Service) sendDeletion(ctx context.Context, cfg config, now time.Time) bool {
	rows, err := s.db.DB.Query(`SELECT id, kind, payload FROM chat_deletions WHERE done_at='' AND refused='' ORDER BY id LIMIT 50`)
	if err != nil {
		return false
	}
	var list []deletion
	for rows.Next() {
		var d deletion
		if rows.Scan(&d.id, &d.kind, &d.payload) == nil {
			list = append(list, d)
		}
	}
	rows.Close()
	for _, d := range list {
		key := "d:" + strconv.FormatInt(d.id, 10)
		if !s.due(key, now) {
			continue
		}
		var r response
		switch d.kind {
		case DeleteCheck:
			r = s.call(ctx, cfg, http.MethodDelete, "/v1/checks/"+url.PathEscape(d.payload), nil)
		default:
			var keys []string
			if json.Unmarshal([]byte(d.payload), &keys) != nil || len(keys) == 0 {
				s.refuse(d.id, 0, "bad_payload", now)
				return true
			}
			body, _ := json.Marshal(map[string]any{"keys": keys})
			r = s.call(ctx, cfg, http.MethodPost, "/v1/authors/delete", body)
		}
		oc, why := s.judge(r, now)
		switch oc {
		case done:
			deleted, ok := 0, true
			if d.kind == DeleteAuthors {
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
				return true
			}
			s.db.DB.Exec(`UPDATE chat_deletions SET done_at=?, deleted=? WHERE id=?`, store.Time(now), deleted, d.id)
			s.succeed(key)
		case dropIt: // refused: the person is still stored there; it stays in the list and the operator sees it
			s.refuse(d.id, r.status, r.code, now)
			s.forget(key)
		case stopAll:
			s.stop(why, now)
		case tryAgain:
			s.fail(key, now)
		}
		return true
	}
	return false
}

// refuse keeps a deletion the service refuses, with the status and the code, where the operator sees it.
func (s *Service) refuse(id int64, status int, code string, now time.Time) {
	j, _ := json.Marshal(Refusal{At: now.UTC(), Status: status, Code: code})
	s.db.DB.Exec(`UPDATE chat_deletions SET refused=? WHERE id=?`, string(j), id)
}

// Refusal is a deletion the service refused.
type Refusal struct {
	At     time.Time `json:"at"`
	Status int       `json:"status"`
	Code   string    `json:"code"`
}

// ---- verdicts ----

func (s *Service) sendVerdict(ctx context.Context, cfg config, now time.Time) bool {
	rows, err := s.db.DB.Query(`SELECT id, verdict FROM chat_checks WHERE verdict_state=? AND state=? ORDER BY verdict_at, id LIMIT 50`, VerdictQueued, CheckScored)
	if err != nil {
		return false
	}
	type v struct{ id, verdict string }
	var list []v
	for rows.Next() {
		var x v
		if rows.Scan(&x.id, &x.verdict) == nil {
			list = append(list, x)
		}
	}
	rows.Close()
	for _, x := range list {
		key := "v:" + x.id
		if !s.due(key, now) {
			continue
		}
		body, _ := json.Marshal(map[string]string{"verdict": x.verdict})
		r := s.call(ctx, cfg, http.MethodPut, "/v1/checks/"+url.PathEscape(x.id)+"/review", body)
		set := func(state string) {
			// only the verdict that was sent: one changed in the meantime stays queued
			s.db.DB.Exec(`UPDATE chat_checks SET verdict_state=? WHERE id=? AND verdict=? AND verdict_state=?`, state, x.id, x.verdict, VerdictQueued)
		}
		switch {
		case r.err == nil && r.status == http.StatusNotFound && r.code == "not_found":
			set(VerdictGone)
			s.forget(key)
			return true
		}
		oc, why := s.judge(r, now)
		switch oc {
		case done:
			if r.status != http.StatusNoContent {
				s.stop(StateWrongAddress, now)
				return true
			}
			set(VerdictSent)
			s.succeed(key)
		case dropIt: // the service will not take it: it is not retried for ever
			set(VerdictGone)
			s.forget(key)
		case stopAll:
			s.stop(why, now)
		case tryAgain:
			s.fail(key, now)
		}
		return true
	}
	return false
}

// ---- checks ----

type pending struct {
	id, request, tried string
}

func (s *Service) sendCheck(ctx context.Context, cfg config, now time.Time) bool {
	rows, err := s.db.DB.Query(`SELECT id, request, first_try_at FROM chat_checks WHERE state=? ORDER BY ts, id LIMIT 50`, CheckReady)
	if err != nil {
		return false
	}
	var list []pending
	for rows.Next() {
		var p pending
		if rows.Scan(&p.id, &p.request, &p.tried) == nil {
			list = append(list, p)
		}
	}
	rows.Close()
	acted := false
	for _, p := range list {
		if t := store.ParseTime(p.tried); p.tried != "" && now.Sub(t) >= GiveUp {
			s.giveUp(p.id, now)
			s.forget("c:" + p.id)
			acted = true
			continue
		}
		key := "c:" + p.id
		if !s.due(key, now) {
			continue
		}
		if p.tried == "" {
			res, err := s.db.DB.Exec(`UPDATE chat_checks SET first_try_at=? WHERE id=? AND state=?`, store.Time(now), p.id, CheckReady)
			if err != nil {
				return acted
			}
			if n, _ := res.RowsAffected(); n == 0 {
				continue
			}
		}
		r := s.call(ctx, cfg, http.MethodPost, "/v1/checks", []byte(p.request))
		oc, why := s.judge(r, now)
		switch oc {
		case done:
			if !s.scored(p.id, r.body, now) {
				s.restoreTry(p.id, p.tried)
				s.stop(StateWrongAddress, now)
				return true
			}
			s.succeed(key)
		case dropIt:
			s.dropCheck(p.id)
			s.forget(key)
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

func (s *Service) restoreTry(id, tried string) {
	s.db.DB.Exec(`UPDATE chat_checks SET first_try_at=? WHERE id=? AND state=?`, tried, id, CheckReady)
}

// giveUp ends a check that was tried for ten minutes: it is failed, and the service may hold it, so its deletion is queued.
func (s *Service) giveUp(id string, now time.Time) {
	tx, err := s.db.DB.Begin()
	if err != nil {
		return
	}
	res, err := tx.Exec(`UPDATE chat_checks SET state=? WHERE id=? AND state=?`, CheckFailed, id, CheckReady)
	if err != nil {
		tx.Rollback()
		return
	}
	if n, _ := res.RowsAffected(); n > 0 {
		var verdict string
		tx.QueryRow(`SELECT verdict FROM chat_checks WHERE id=?`, id).Scan(&verdict)
		if verdict == "" {
			QueueCheckDeletion(tx, id, now)
		}
	}
	tx.Commit()
	log.Printf("chat moderation: a check was given up after %s", GiveUp)
}

// dropCheck removes a check the service refuses: it was not stored there.
func (s *Service) dropCheck(id string) {
	tx, err := s.db.DB.Begin()
	if err != nil {
		return
	}
	tx.Exec(`DELETE FROM chat_check_authors WHERE check_id=?`, id)
	tx.Exec(`DELETE FROM chat_checks WHERE id=? AND state=?`, id, CheckReady)
	tx.Commit()
	log.Printf("chat moderation: a check was refused by the service and dropped")
}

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

// scored stores the answer of the service. It says false for an answer that is not one (a proxy's page).
func (s *Service) scored(id string, body []byte, now time.Time) bool {
	var a verdictAnswer
	if json.Unmarshal(body, &a) != nil || !strings.EqualFold(a.ID, id) || a.Abuse == nil {
		return false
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
	s.db.DB.Exec(`UPDATE chat_checks SET state=?, scored_at=?, review=?, expires_at=?, language=?, scores=?, model=?, request='' WHERE id=? AND state=?`,
		CheckScored, store.Time(now), review, expires, cutText(a.Language.Code, 16), string(scores), cutText(a.Model, 64), id, CheckReady)
	return true
}

func cutText(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

var _ = sql.ErrNoRows
