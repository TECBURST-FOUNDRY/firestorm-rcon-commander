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
// rows that lost a value or were removed.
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
	res, err = r.db.DB.ExecContext(ctx, `DELETE FROM modlog WHERE ts < ?`, store.Time(before))
	if err != nil {
		return int(n), err
	}
	m, _ := res.RowsAffected()
	return int(n + m), nil
}

// RunRetention purges once at start and then every `every` (a day in production) until ctx ends. days says the
// current retention (0 = keep forever); done is called with the number of rows when a purge removed some.
func (r *Recorder) RunRetention(ctx context.Context, every time.Duration, now func() time.Time, days func() int, done func(rows, days int)) {
	run := func() {
		d := days()
		if d <= 0 {
			return
		}
		n, err := r.PurgeIdentifiers(now().AddDate(0, 0, -d))
		if err != nil {
			log.Printf("history: identifier retention: %v", err)
			return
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
