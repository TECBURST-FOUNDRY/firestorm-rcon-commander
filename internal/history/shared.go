// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package history

import (
	"context"
	"strconv"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// maxSharedRows bounds the sessions of one SharedHardware page: a page holds at most MaxLimit computers, and somebody
// who changes the name at every visit must not make it grow without end.
const maxSharedRows = 5000

// SharedQuery selects computers that played under more than one name.
type SharedQuery struct {
	// HWIDs limits to these hardware ids; All asks for every computer instead.
	HWIDs []string
	All   bool
	// Allowed are the servers the caller may see. Only their sessions count, so a second name used elsewhere stays
	// hidden.
	Allowed       []string
	Limit, Offset int // of computers
}

// SharedHardware lists the computers (hardware ids) that played under more than one name, the one seen last first:
// the newest session of each name on each server, newest first, and the number of all such computers. Names that
// differ only in the case of ASCII letters are one name.
func (r *Recorder) SharedHardware(ctx context.Context, qy SharedQuery) ([]Session, int, error) {
	out := []Session{}
	if !qy.All && len(qy.HWIDs) == 0 {
		return out, 0, nil
	}
	limit := qy.Limit
	if limit <= 0 {
		limit = DefaultLimit
	}
	limit = min(limit, MaxLimit)
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	count, page, newest := sharedSQL(r.db, qy.All)
	args := []any{jsonList(qy.Allowed)}
	if !qy.All {
		args = append(args, jsonList(qy.HWIDs))
	}
	total := 0
	if err := r.db.DB.QueryRowContext(ctx, count, args...).Scan(&total); err != nil || total == 0 {
		return out, 0, err
	}
	ids, err := r.strings(ctx, page, append(args, limit, max(qy.Offset, 0))...)
	if err != nil || len(ids) == 0 {
		return out, total, err
	}
	rows, err := r.db.DB.QueryContext(ctx, newest, jsonList(qy.Allowed), jsonList(ids), maxSharedRows)
	if err != nil {
		return out, total, err
	}
	defer rows.Close()
	for rows.Next() {
		s, err := scan(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, s)
	}
	return out, total, rows.Err()
}

// sharedSQL is the text of the three statements of SharedHardware: the number of computers, the hardware ids of a page,
// and the newest session of each name on each server of these. All find a computer through the index
// player_sessions_hwid, which holds lower(hwid) of the rows with a hardware id: the conditions are written the way the
// index has them. The empty text after server_id keeps SQLite, which has no statistics here, from taking the index by
// server instead. A computer has more than one name when its first and its last differ: that needs no sorting.
func sharedSQL(db *store.Store, all bool) (count, page, newest string) {
	in := func(expr, value string) string {
		return ` AND ` + expr + ` IN (SELECT ` + value + ` FROM ` + db.JSONEach(`?`) + `)`
	}
	from := ` FROM player_sessions WHERE lower(hwid)<>''` + in(`server_id||''`, `value`)
	computers := from
	if !all {
		computers += in(`lower(hwid)`, `lower(value)`)
	}
	computers += ` GROUP BY lower(hwid) HAVING MIN(lower(name))<>MAX(lower(name))`
	return `SELECT COUNT(*) FROM (SELECT MIN(lower(hwid)) AS h` + computers + `) AS c`,
		`SELECT MIN(lower(hwid)) AS h` + computers + ` ORDER BY MAX(joined_at) DESC, h LIMIT ? OFFSET ?`,
		`SELECT ` + cols + ` FROM player_sessions WHERE id IN (SELECT MAX(id)` + from + in(`lower(hwid)`, `value`) + `
			GROUP BY lower(hwid), lower(name), server_id) ORDER BY joined_at DESC, id DESC LIMIT ?`
}

// RedactedShared is the session as one of a computer that was also seen on a server whose identifiers the caller may not
// read. Its keys match nothing outside this list: a normal key next to the session's value, which the caller may read
// elsewhere, would tell the value behind the same key on the other server. The hardware key is the same for the whole
// computer; the others only say that the identifier is known.
func (s Session) RedactedShared(k *privacy.Keyer) Session {
	known := func(kind, v string) string {
		if v == "" {
			return ""
		}
		return k.Key("shared/"+kind, strconv.FormatInt(s.ID, 10))
	}
	s.Keys = &privacy.Keys{IP: known(privacy.KindIP, s.IP), HWID: k.Key("shared/"+privacy.KindHWID, s.HWID),
		UUID: known(privacy.KindUUID, s.UUID), SteamID: known(privacy.KindSteam, s.SteamID)}
	s.IP, s.HWID, s.UUID, s.SteamID = "", "", "", ""
	return s
}

func (r *Recorder) strings(ctx context.Context, q string, args ...any) ([]string, error) {
	rows, err := r.db.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
