// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package history

import (
	"context"
	"log"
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
	// a purge of years of sessions is a long job: its own deadline, not the short one of an ordinary statement
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	res, err := r.db.DB.ExecContext(ctx, `UPDATE player_sessions SET ip='',hwid='',uuid='',steam_id=''
		WHERE left_at IS NOT NULL AND left_at < ? AND (ip<>'' OR hwid<>'' OR uuid<>'' OR steam_id<>'')`, store.Time(before))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	m, err := r.purgeLog(ctx, before)
	return int(n) + m, err
}

// logPurgeBatch is how many rows of the moderation log one statement of the clean-up deletes (some milliseconds), and
// logPurgePause the time it leaves to others after it: a writer that waits for SQLite's lock asks for it only every now
// and then, so without a pause it could miss every gap.
const (
	logPurgeBatch = 1000
	logPurgePause = 10 * time.Millisecond
)

// purgeLogSQL deletes the oldest rows of the moderation log, found through the index modlog_ts.
const purgeLogSQL = `DELETE FROM modlog WHERE id IN (SELECT id FROM modlog WHERE ts < ? ORDER BY ts LIMIT ?)`

// purgeLog deletes the rows of the moderation log older than the cutoff, in batches: SQLite has one writer, and a large
// log must not hold it from the first row to the last. It returns the number of rows deleted, also with an error.
func (r *Recorder) purgeLog(ctx context.Context, before time.Time) (int, error) {
	total := 0
	for {
		res, err := r.db.DB.ExecContext(ctx, purgeLogSQL, store.Time(before), logPurgeBatch)
		if err != nil {
			return total, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, err
		}
		total += int(n)
		if n < logPurgeBatch {
			return total, nil
		}
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		case <-time.After(logPurgePause):
		}
	}
}

// RunRetention purges once at start and then every `every` (a day in production) until ctx ends. days says the
// current retention (0 = keep forever); done is called with the number of rows when a purge removed some,
// also when it failed after that.
func (r *Recorder) RunRetention(ctx context.Context, every time.Duration, now func() time.Time, days func() int, done func(rows, days int)) {
	run := func() {
		d := days()
		if d <= 0 {
			return
		}
		n, err := r.PurgeIdentifiers(now().AddDate(0, 0, -d))
		if err != nil {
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
