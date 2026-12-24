// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// States of a check row.
const (
	CheckWaiting = "waiting" // taken in, the later messages are still to come
	CheckReady   = "ready"   // complete, to be sent
	CheckScored  = "scored"  // the service answered
	CheckFailed  = "failed"  // given up after GiveUp
)

// States of a verdict.
const (
	VerdictNone   = ""
	VerdictQueued = "queued"
	VerdictSent   = "sent"
	VerdictGone   = "gone" // the service no longer has the check
)

// Kinds of a deletion.
const (
	DeleteAuthors = "authors"
	DeleteCheck   = "check"
)

// sourceOf returns the random name the service knows a server by (made at the first message of the server).
func (s *Service) sourceOf(serverID string) (string, error) {
	var src string
	err := s.db.DB.QueryRow(`SELECT source FROM chat_sources WHERE server_id=?`, serverID).Scan(&src)
	if err == nil {
		return src, nil
	}
	if err != sql.ErrNoRows {
		return "", err
	}
	id, err := newID()
	if err != nil {
		return "", err
	}
	src = "s-" + strings.ReplaceAll(id, "-", "")[:16]
	if _, err := s.db.DB.Exec(`INSERT INTO chat_sources(server_id,source) VALUES(?,?) ON CONFLICT DO NOTHING`, serverID, src); err != nil {
		return "", err
	}
	err = s.db.DB.QueryRow(`SELECT source FROM chat_sources WHERE server_id=?`, serverID).Scan(&src)
	return src, err
}

func shownJSON(b built) string {
	j, _ := json.Marshal(b.shown)
	return string(j)
}

// insertWaiting writes the row of a message that was taken in, with the context it has so far.
func (s *Service) insertWaiting(sn Snapshot, m *message, b built) (err error) {
	tx, err := s.db.DB.Begin()
	if err != nil {
		return err
	}
	defer rollbackOn(tx, &err)
	if _, err = tx.Exec(`INSERT INTO chat_checks(id,server_id,ts,channel,state,request,messages) VALUES(?,?,?,?,?,?,?)`,
		m.checkID, sn.ServerID, store.Time(m.at), sn.Channel, CheckWaiting, string(b.body), shownJSON(b)); err != nil {
		return err
	}
	if err = insertAuthors(tx, m.checkID, b.authors); err != nil {
		return err
	}
	return tx.Commit()
}

func insertAuthors(tx *sql.Tx, id string, authors []authorKey) error {
	for _, a := range authors {
		if _, err := tx.Exec(`INSERT INTO chat_check_authors(check_id,author,author_key) VALUES(?,?,?) ON CONFLICT DO NOTHING`, id, a.number, a.key); err != nil {
			return err
		}
	}
	return nil
}

// makeReady freezes the request of a check: from now on exactly this text is sent, however often (a changed one would be
// refused as another content under the same id).
func (s *Service) makeReady(m *message, b built) (err error) {
	tx, err := s.db.DB.Begin()
	if err != nil {
		return err
	}
	defer rollbackOn(tx, &err)
	res, err := tx.Exec(`UPDATE chat_checks SET state=?, request=?, messages=? WHERE id=? AND state=?`, CheckReady, string(b.body), shownJSON(b), m.checkID, CheckWaiting)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 { // discarded in the meantime: nothing to make ready
		return tx.Commit()
	}
	if _, err = tx.Exec(`DELETE FROM chat_check_authors WHERE check_id=?`, m.checkID); err != nil {
		return err
	}
	if err = insertAuthors(tx, m.checkID, b.authors); err != nil {
		return err
	}
	return tx.Commit()
}

// restart makes the checks that were waiting when the program stopped ready: they are sent with what they have.
func (s *Service) restart() {
	if _, err := s.db.DB.Exec(`UPDATE chat_checks SET state=? WHERE state=?`, CheckReady, CheckWaiting); err != nil {
		return
	}
	s.kick()
}

// queuer is a database or a transaction.
type queuer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// QueueAuthorDeletion writes the deletion of author keys at the service, in the transaction of the caller (so the local rows
// and the deletion go together or not at all). More than MaxKeysPerDeletion keys become several deletions. The sender
// repeats each until it worked.
func QueueAuthorDeletion(q queuer, keys []string, at time.Time) error {
	for len(keys) > 0 {
		n := min(len(keys), MaxKeysPerDeletion)
		payload, _ := json.Marshal(keys[:n])
		if _, err := q.Exec(`INSERT INTO chat_deletions(kind,payload,created_at) VALUES(?,?,?)`, DeleteAuthors, string(payload), store.Time(at)); err != nil {
			return err
		}
		keys = keys[n:]
	}
	return nil
}

// QueueCheckDeletion writes the deletion of one check at the service.
func QueueCheckDeletion(q queuer, id string, at time.Time) error {
	_, err := q.Exec(`INSERT INTO chat_deletions(kind,payload,created_at) VALUES(?,?,?)`, DeleteCheck, id, store.Time(at))
	return err
}

// removeRows deletes the checks selected by where, and their author rows. For each check that nobody decided and
// that the service may hold (it was tried, or it was answered) a deletion of that check is queued in the same transaction. A
// check that was never tried needs none; one that waits with a verdict may have been tried and given up before.
func (s *Service) removeRows(tx *sql.Tx, at time.Time, where string, args ...any) (int, error) {
	return s.removeRowsQuiet(tx, at, false, where, args...)
}

// removeRowsQuiet is removeRows that, when quiet is set, queues no deletion: the service lets go of these checks by
// itself at this moment.
func (s *Service) removeRowsQuiet(tx *sql.Tx, at time.Time, quiet bool, where string, args ...any) (int, error) {
	rows, err := tx.Query(`SELECT id, verdict, verdict_state, state, first_try_at FROM chat_checks WHERE `+where, args...)
	if err != nil {
		return 0, err
	}
	var ids, deletes []string
	for rows.Next() {
		var id, verdict, vstate, state, tried string
		if err := rows.Scan(&id, &verdict, &vstate, &state, &tried); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
		if !quiet && (verdict == "" || vstate == VerdictQueued) && (tried != "" || state == CheckScored || state == CheckReady && verdict != "") {
			deletes = append(deletes, id)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}
	for _, id := range deletes {
		if err := QueueCheckDeletion(tx, id, at); err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(`DELETE FROM chat_check_authors WHERE check_id IN (SELECT id FROM chat_checks WHERE `+where+`)`, args...); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM chat_checks WHERE `+where, args...); err != nil {
		return 0, err
	}
	return len(ids), nil
}

// CheckRef names a check of an author key.
type CheckRef struct {
	ID    string
	State string
}

// ChecksOfAuthors returns the checks in which one of the author keys stands (as the writer or in the context), decided ones too.
func ChecksOfAuthors(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, keys []string) ([]CheckRef, error) {
	var out []CheckRef
	for len(keys) > 0 {
		n := min(len(keys), 100)
		marks := strings.TrimSuffix(strings.Repeat("?,", n), ",")
		args := make([]any, n)
		for i, k := range keys[:n] {
			args[i] = k
		}
		rows, err := q.Query(`SELECT c.id, c.state FROM chat_checks c WHERE c.id IN (SELECT check_id FROM chat_check_authors WHERE author_key IN (`+marks+`)) ORDER BY c.id`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var r CheckRef
			if err := rows.Scan(&r.ID, &r.State); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, r)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		keys = keys[n:]
	}
	return out, nil
}

// KeysBeside returns the author keys that stand next to one of keys for the same author in a check (the key of a UUID and
// the key of the SteamID of one person), not the keys themselves. A person who was sent under one key at one time and
// under two at another is found whole.
func KeysBeside(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, keys []string) ([]string, error) {
	have := map[string]bool{}
	for _, k := range keys {
		have[k] = true
	}
	var out []string
	for len(keys) > 0 {
		n := min(len(keys), 100)
		args := make([]any, 0, 2*n)
		for _, k := range keys[:n] {
			args = append(args, k)
		}
		rows, err := q.Query(`SELECT DISTINCT b.author_key FROM chat_check_authors a JOIN chat_check_authors b ON b.check_id=a.check_id AND b.author=a.author WHERE a.author_key IN (`+placeholders(n)+`) ORDER BY b.author_key`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				rows.Close()
				return nil, err
			}
			if !have[k] {
				have[k] = true
				out = append(out, k)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		keys = keys[n:]
	}
	return out, nil
}

// RemoveChecks deletes the checks with these ids, whatever their state or verdict, and their author rows, in the
// transaction of the caller (erasing a person). When queue is set, a deletion at the service is queued for each of them
// that the service may hold and nobody decided. It says how many rows went.
func (s *Service) RemoveChecks(tx *sql.Tx, at time.Time, ids []string, queue bool) (int, error) {
	total := 0
	for len(ids) > 0 {
		n := min(len(ids), 200)
		k, err := s.removeRowsQuiet(tx, at, !queue, `id IN (`+placeholders(n)+`)`, anys(ids[:n])...)
		if err != nil {
			return 0, err
		}
		total += k
		ids = ids[n:]
	}
	return total, nil
}
