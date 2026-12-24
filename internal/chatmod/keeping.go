// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"context"
	"database/sql"
	"log"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// How long things are kept.
const (
	day = 24 * time.Hour
	// ServiceKeeps is how long the service keeps what is not reviewed; the local copy ends with it.
	ServiceKeeps = 30 * day
	// DeletionsKept is how long a deletion that went through is remembered (a restored backup of the service brings
	// back what was deleted since it was made, and the operator sends those again).
	DeletionsKept = 30 * day
	// UnsentKept is how long a check that cannot be sent (the sender is stopped) is kept.
	UnsentKept = day
	keepEvery  = time.Hour
)

// keepRow is what the rules of keeping need to know about a row.
type keepRow struct {
	ts, scoredAt, expiresAt, verdictAt time.Time
	state, review, verdict, vstate     string
}

// ends says whether a row has to go, by the rules:
//   - waiting or ready: they go when the sender is stopped or the feature is off for a day, and at the latest when the
//     retention says (a verdict on a failed check queues it again; while off it is never sent);
//   - failed: 30 days after the message;
//   - scored, flagged and undecided: never by time, whatever the retention says (a person has to decide);
//   - scored, not flagged: until the service lets go of it (expires_at), at least a day after a verdict;
//   - scored, flagged and decided: 30 days after it was scored, at least a day after the verdict;
//   - a verdict that is still queued while the sender is stopped holds a row for a day.
//
// A retention of identifiers in days that is shorter ends everything but the open flagged ones earlier. A row
// that was decided is kept at least a day after the verdict.
func (r keepRow) ends(now time.Time, retentionDays int, checksDown, verdictsDown bool) bool {
	limit := time.Time{} // the latest end the retention allows
	if retentionDays > 0 {
		limit = r.ts.Add(time.Duration(retentionDays) * day)
	}
	var end time.Time
	switch r.state {
	case CheckWaiting, CheckReady:
		// a day from the later of the message and the verdict that queued it again: an old check that a person decided on
		// must not vanish within the hour
		since := r.ts
		if r.verdictAt.After(since) {
			since = r.verdictAt
		}
		if checksDown && !now.Before(since.Add(UnsentKept)) {
			return true
		}
		return !limit.IsZero() && !now.Before(limit)
	case CheckFailed:
		end = r.ts.Add(ServiceKeeps)
	case CheckScored:
		if r.verdict == "" && r.review == "flagged" {
			return false
		}
		if r.vstate == VerdictQueued && verdictsDown && !now.Before(r.verdictAt.Add(UnsentKept)) {
			return true
		}
		switch {
		case r.review == "flagged": // decided
			end = r.scoredAt.Add(ServiceKeeps)
		case !r.expiresAt.IsZero():
			end = r.expiresAt
		default:
			end = r.scoredAt.Add(ServiceKeeps)
		}
	default:
		return false
	}
	if !limit.IsZero() && limit.Before(end) {
		end = limit
	}
	if r.verdict != "" && end.Before(r.verdictAt.Add(day)) {
		end = r.verdictAt.Add(day)
	}
	return !now.Before(end)
}

// byTheServiceItself says whether the service lets go of this row at this moment anyway (its own thirty days are
// over), so that no deletion is needed.
func (r keepRow) byTheServiceItself(now time.Time) bool {
	switch r.state {
	case CheckFailed:
		return !now.Before(r.ts.Add(ServiceKeeps))
	case CheckScored:
		return r.verdict == "" && !r.expiresAt.IsZero() && !now.Before(r.expiresAt)
	}
	return false
}

func (s *Service) retentionDays() int {
	if s.ret == nil {
		return 0
	}
	return s.ret()
}

// senderDown says whether nothing can be sent now (stopped, or address or key missing): a queued verdict then holds its row
// for a day at most. Checks are down also while it is switched off: only verdicts and deletions still go out then.
func (s *Service) senderDown() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped != "" || !s.cfg.ready()
}

// checksUnsendable says whether no check can be sent now: the sender is down, or the service was not verified and the last
// question for its name failed (a start while it does not answer: the sender never gets as far as a check). A service that
// was not asked yet does not count, so the first run after a long outage keeps what is queued.
func (s *Service) checksUnsendable() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.verified && s.lastFailed
}

func (s *Service) keepLoop(ctx context.Context) {
	t := time.NewTicker(keepEvery)
	defer t.Stop()
	for {
		if _, err := s.Keep(); err != nil {
			log.Printf("chat moderation: keeping rows: the database did not answer")
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Keep removes what the rules say has to go (the hourly job), and says how many checks went. Undecided checks that go before the
// service lets go of them are deleted there too.
func (s *Service) Keep() (int, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.drainLocked()
	now := s.now()
	ret, down := s.retentionDays(), s.senderDown()
	checksDown := down || !s.on.Load() || s.checksUnsendable()
	rows, err := s.db.DB.Query(`SELECT id, ts, state, review, scored_at, expires_at, verdict, verdict_at, verdict_state FROM chat_checks`)
	if err != nil {
		return 0, err
	}
	var ids, quiet []string
	for rows.Next() {
		var id, ts, scoredAt, expires, verdictAt string
		var r keepRow
		if err := rows.Scan(&id, &ts, &r.state, &r.review, &scoredAt, &expires, &r.verdict, &verdictAt, &r.vstate); err != nil {
			rows.Close()
			return 0, err
		}
		r.ts, r.scoredAt, r.expiresAt, r.verdictAt = store.ParseTime(ts), store.ParseTime(scoredAt), store.ParseTime(expires), store.ParseTime(verdictAt)
		if r.ends(now, ret, checksDown, down) {
			if r.byTheServiceItself(now) {
				quiet = append(quiet, id)
			} else {
				ids = append(ids, id)
			}
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, list := range []struct {
		ids   []string
		quiet bool
	}{{ids, false}, {quiet, true}} {
		ids := list.ids
		for len(ids) > 0 {
			k, err := s.inTx(func(tx *sql.Tx) (int, error) {
				c := min(len(ids), 200)
				return s.removeRowsQuiet(tx, now, list.quiet, `id IN (`+placeholders(c)+`)`, anys(ids[:c])...)
			})
			if err != nil {
				return n, err
			}
			n += k
			ids = ids[min(len(ids), 200):]
		}
	}
	// the rows of servers that were removed (a crash or an error may have kept the removal from reaching them)
	k, err := s.inTx(func(tx *sql.Tx) (int, error) {
		k, err := s.removeRows(tx, now, `server_id IN (SELECT id FROM retired_servers)`)
		if err != nil {
			return 0, err
		}
		_, err = tx.Exec(`DELETE FROM chat_sources WHERE server_id IN (SELECT id FROM retired_servers)`)
		return k, err
	})
	if err != nil {
		return n, err
	}
	n += k
	_, err = s.db.DB.Exec(`DELETE FROM chat_deletions WHERE done_at<>'' AND done_at<?`, store.Time(now.Add(-DeletionsKept)))
	return n, err
}

func (s *Service) inTx(f func(*sql.Tx) (int, error)) (int, error) {
	tx, err := s.db.DB.Begin()
	if err != nil {
		return 0, err
	}
	n, err := f(tx)
	if err != nil {
		tx.Rollback()
		return 0, err
	}
	return n, tx.Commit()
}

func placeholders(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

func anys(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

// Discard removes every check nobody decided (the button of the settings page), the flagged ones too, and deletes them at the
// service. It says how many went. What was queued in memory goes with them.
func (s *Service) Discard() (int, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.drainLocked()
	now := s.now()
	n, err := s.inTx(func(tx *sql.Tx) (int, error) { return s.removeRows(tx, now, `verdict=''`) })
	if err == nil {
		s.convs = map[convKey]*conversation{}
		s.kick()
	}
	return n, err
}

// ServerRemoved is called when a server is no longer managed: everything of it goes, undecided checks are deleted at the
// service, and the source name goes.
func (s *Service) ServerRemoved(serverID string) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.drainLocked()
	for k := range s.convs {
		if k.server == serverID {
			delete(s.convs, k)
		}
	}
	now := s.now()
	_, err := s.inTx(func(tx *sql.Tx) (int, error) {
		n, err := s.removeRows(tx, now, `server_id=?`, serverID)
		if err != nil {
			return 0, err
		}
		_, err = tx.Exec(`DELETE FROM chat_sources WHERE server_id=?`, serverID)
		return n, err
	})
	if err != nil {
		log.Printf("chat moderation: the checks of a removed server are removed at the next hourly run: the database did not answer")
		return
	}
	s.kick()
}

// Resend makes the deletions that went through at or after since go out again (the service was restored from a backup). It
// says how many.
func (s *Service) Resend(since time.Time) (int, error) {
	res, err := s.db.DB.Exec(`UPDATE chat_deletions SET done_at='', deleted=0 WHERE done_at<>'' AND done_at>=?`, store.Time(since))
	return s.resent(res, err)
}

// ResendRefused sends the deletions the service refused once more (the operator fixed what it objected to). It says how
// many.
func (s *Service) ResendRefused() (int, error) {
	res, err := s.db.DB.Exec(`UPDATE chat_deletions SET refused='' WHERE done_at='' AND refused<>''`)
	return s.resent(res, err)
}

func (s *Service) resent(res sql.Result, err error) (int, error) {
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	s.mu.Lock()
	s.backoff = map[string]*backoff{}
	s.mu.Unlock()
	s.kick()
	return int(n), nil
}
