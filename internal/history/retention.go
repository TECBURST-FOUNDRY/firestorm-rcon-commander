// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package history

import (
	"context"
	"database/sql"
	"log"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// RetentionSetting is the settings key of the identifier retention in days (0 or unset = keep forever).
const RetentionSetting = "identifier_retention_days"

// MaxRetentionDays is the largest retention that can be set (ten years).
const MaxRetentionDays = 3650

// MaxLogText is the longest text of one moderation log line (bytes); a longer one is cut.
const MaxLogText = 2048

// PurgeIdentifiers removes the identifier values (IP, HWID, UUID, SteamID) of finished sessions that ended before
// the cutoff. The row stays (name, team, server, times): only the values go. Sessions still open are left alone,
// and so are bans, which keep their identifiers. The moderation log (table modlog) loses its rows older than the
// cutoff: an earlier version wrote identifiers into it, and what it keeps now is redacted. It returns the number of
// rows that lost a value or were removed, also with an error.
func (r *Recorder) PurgeIdentifiers(before time.Time) (int, error) {
	return r.purge(context.Background(), before)
}

// Both parts of the clean-up work in batches: SQLite has one writer, and a large history must not hold it from the
// first row to the last.
const (
	logPurgeBatch = 1000
	// a visit costs more than a log line: its entry in the index by hardware id lies anywhere on the disk
	identPurgeBatch = 250
	minPurgePause   = 10 * time.Millisecond
	maxPurgePause   = 200 * time.Millisecond
)

// purgePause is the time left to others after a batch that took this long. A writer that waits for SQLite's lock asks
// for it only now and then, every 100 ms at the latest, and gives up after 5 s: on a slow disk it would miss all the
// gaps if they were short beside the batches. The longest pause is one that it cannot miss.
func purgePause(batch time.Duration) time.Duration {
	return min(max(batch, minPurgePause), maxPurgePause)
}

// purgeGrace is how long the statement under way may go on after the context of the clean-up ended (a variable for
// tests).
var purgeGrace = 10 * time.Second

// purge is PurgeIdentifiers until ctx ends. It then stops between two batches and not in one, so that the number it
// returns is what was removed; only a statement that hangs is cut off, after purgeGrace.
func (r *Recorder) purge(ctx context.Context, before time.Time) (int, error) {
	// a purge of years of sessions is a long job: its own deadline, not the short one of an ordinary statement
	stmt, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Minute)
	defer cancel()
	defer context.AfterFunc(ctx, func() { time.AfterFunc(purgeGrace, cancel) })()

	left, id := "", int64(0) // the last visit looked at
	n, err := inBatches(ctx, func() (n int, more bool, err error) {
		var ids []any
		if ids, left, id, err = r.identBatch(stmt, before, left, id); err != nil || len(ids) == 0 {
			return 0, false, err
		}
		n, err = affected(r.db.DB.ExecContext(stmt, clearIdentSQL(len(ids)), ids...))
		return n, len(ids) == identPurgeBatch, err
	})
	if err != nil {
		return n, err
	}
	m, err := inBatches(ctx, func() (int, bool, error) {
		n, err := affected(r.db.DB.ExecContext(stmt, purgeLogSQL, store.Time(before), logPurgeBatch))
		return n, n == logPurgeBatch, err
	})
	return n + m, err
}

// inBatches calls batch until it has no more to do or ctx ends, and returns the sum of the rows, also with an error.
func inBatches(ctx context.Context, batch func() (n int, more bool, err error)) (int, error) {
	for total := 0; ; {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		began := time.Now()
		n, more, err := batch()
		total += n
		if err != nil || !more {
			return total, err
		}
		select {
		case <-ctx.Done():
		case <-time.After(purgePause(time.Since(began))):
		}
	}
}

func affected(res sql.Result, err error) (int, error) {
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// purgeLogSQL deletes the oldest rows of the moderation log, found through the index modlog_ts.
const purgeLogSQL = `DELETE FROM modlog WHERE id IN (SELECT id FROM modlog WHERE ts < ? ORDER BY ts LIMIT ?)`

// identBatchSQL finds the next finished visits that still have an identifier, through the index player_sessions_left.
// It goes on behind the last visit of the batch before: from the start, every batch would read all cleared visits
// again. Many visits can end at the same moment (a server that went away), so the id is part of the position.
const identBatchSQL = `SELECT id, left_at FROM player_sessions
	WHERE left_at IS NOT NULL AND left_at < ? AND (left_at, id) > (?, ?) AND (ip<>'' OR hwid<>'' OR uuid<>'' OR steam_id<>'')
	ORDER BY left_at, id LIMIT ?`

// identBatch returns the ids of the next batch and the position of its last visit.
func (r *Recorder) identBatch(ctx context.Context, before time.Time, left string, id int64) ([]any, string, int64, error) {
	rows, err := r.db.DB.QueryContext(ctx, identBatchSQL, store.Time(before), left, id, identPurgeBatch)
	if err != nil {
		return nil, left, id, err
	}
	defer rows.Close()
	var ids []any
	for rows.Next() {
		if err := rows.Scan(&id, &left); err != nil {
			return nil, left, id, err
		}
		ids = append(ids, id)
	}
	return ids, left, id, rows.Err()
}

// clearIdentSQL clears the identifiers of n visits.
func clearIdentSQL(n int) string {
	return `UPDATE player_sessions SET ip='',hwid='',uuid='',steam_id='' WHERE id IN (?` + strings.Repeat(`,?`, n-1) + `)`
}

// RunRetention purges once at start and then every `every` (a day in production) until ctx ends. days says the
// current retention (0 = keep forever); done is called with the number of rows when a purge removed some,
// also when it failed or ctx ended after that. The program waits for RunRetention before it closes the database.
func (r *Recorder) RunRetention(ctx context.Context, every time.Duration, now func() time.Time, days func() int, done func(rows, days int)) {
	run := func() {
		if ctx.Err() != nil {
			return
		}
		d := days()
		if d <= 0 {
			return
		}
		n, err := r.purge(ctx, now().AddDate(0, 0, -d))
		if err != nil && ctx.Err() != nil {
			log.Printf("history: identifier retention: stopped with the program after %d row(s), the next start does the rest", n)
		} else if err != nil {
			log.Printf("history: identifier retention: %v", err) // what was removed before the error still counts
		}
		if n > 0 && done != nil {
			done(n, d)
		}
	}
	run()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			run()
		}
	}
}
