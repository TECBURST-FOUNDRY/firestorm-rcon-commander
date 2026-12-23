// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package erase

import (
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// Removed replaces a player's name in the audit rows that stay.
const Removed = "[removed]"

// slack is how long after the leave time of a session a line of it may still be written: the leave time and the line are
// stamped by two clocks reads of one moment, and times are kept in whole seconds.
const slack = 2 * time.Second

// sep is how the log shows the fields of a line.
const sep = " | "

// span is the part of a server's log and audit that belongs to one erased session: the structured reference of the player
// (his number and his name or an earlier name of the session) on that server, in the time the session lasted. Nothing
// else is his: not another player with the same number at another time, not another with the same name, not a name that
// contains his.
type span struct {
	server string
	player string
	names  map[string]bool
	from   time.Time
	to     time.Time // zero: still open
}

func (p span) in(ts time.Time) bool {
	return !ts.Before(p.from) && (p.to.IsZero() || !ts.After(p.to))
}

func newSpan(x sess, now time.Time) span {
	p := span{server: x.server, player: x.player, names: map[string]bool{}, from: x.joined}
	for _, n := range []string{x.name, cleanName(x.name)} {
		if n != "" {
			p.names[n] = true
		}
	}
	if x.left != nil {
		p.to = x.left.Add(slack)
	}
	return p
}

// cleanName is a name as the panel writes it into the audit log (no control characters, trimmed).
func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// refEnd reports whether rest begins with the reference "<id>,<name>" of this span followed by end, or by sep (when
// followedBy is empty) or by followedBy.
func (p span) refEnd(rest, followedBy string) bool {
	if !strings.HasPrefix(rest, p.player+",") {
		return false
	}
	rest = rest[len(p.player)+1:]
	for n := range p.names {
		if followedBy != "" {
			if strings.HasPrefix(rest, n+followedBy) {
				return true
			}
			continue
		}
		if rest == n || strings.HasPrefix(rest, n+sep) {
			return true
		}
	}
	return false
}

// teamRest splits "<team>,<rest>" at the first comma of s; the team holds no separator.
func teamRest(s string) (string, bool) {
	i := strings.Index(s, ",")
	if i < 0 || strings.Contains(s[:i], sep) {
		return "", false
	}
	return s[i+1:], true
}

// namesPlayer says whether a moderation log line carries the reference of this span's player where the game puts the
// player of that kind of line. Only the shape of the line decides; the time and the server are the caller's.
func (p span) namesPlayer(kind, text string) bool {
	switch kind {
	case "panel":
		return false // free text of a person: no structured reference
	case "chat":
		for _, pre := range []string{"CHAT" + sep + "Say;" + sep, "CHAT" + sep + "TeamSay;" + sep} {
			if rest, ok := strings.CutPrefix(text, pre); ok {
				if r, ok := teamRest(rest); ok {
					return p.refEnd(r, sep+"said:"+sep)
				}
			}
		}
		return false
	case "player":
		rest, ok := strings.CutPrefix(text, "PLAYER"+sep)
		if !ok {
			return false
		}
		i := strings.Index(rest, sep)
		if i < 0 {
			return false
		}
		verb := rest[:i]
		rest = rest[i+len(sep):]
		if verb == "HWID;" {
			if rest, ok = strings.CutPrefix(rest, "player"+sep); !ok {
				return false
			}
		}
		r, ok := teamRest(rest)
		return ok && p.refEnd(r, "")
	}
	// admin, vote, map: a field that is exactly the reference
	for _, f := range strings.Split(text, sep) {
		if r, ok := teamRest(f); ok && p.refEnd(r, "") {
			return true
		}
	}
	return false
}

// matches says whether a line of the log of a server belongs to the span.
func (p span) matches(server string, ts time.Time, kind, text string) bool {
	return server == p.server && p.in(ts) && p.namesPlayer(kind, text)
}

// aliases adds the earlier names of the player of a session that its ChangeName lines in the same time show: the history
// keeps only the last name of a session.
func (p span) aliases(lines []logRow) {
	for changed := true; changed; {
		changed = false
		for _, l := range lines {
			if l.kind != "player" {
				continue
			}
			rest, ok := strings.CutPrefix(l.text, "PLAYER"+sep+"ChangeName;"+sep)
			if !ok {
				continue
			}
			r, ok := teamRest(rest)
			if !ok || !strings.HasPrefix(r, p.player+",") {
				continue
			}
			r = r[len(p.player)+1:]
			old, now, ok := strings.Cut(r, sep+"to:"+sep)
			if !ok || old == "" || !p.names[now] || p.names[old] {
				continue
			}
			p.names[old] = true
			changed = true
		}
	}
}

// ---- the plan ----

type logRow struct {
	id   int64
	ts   time.Time
	kind string
	text string
}

// edit is an audit row whose detail changes.
type edit struct {
	id     int64
	detail string
}

// plan is what erasing the sessions removes from the log and the audit.
type plan struct {
	spans []span
	// others are the sessions that stay and cover the same player number on the same server in the same time (a number that
	// went to somebody else the moment the person left): what they could claim as well is not touched
	others    []span
	logIDs    []int64
	auditEdit []edit
}

// planFor finds the moderation log lines and the audit rows of the sessions. now is the end of a session that is open.
func planFor(q querier, sessions []sess, now time.Time) (plan, error) {
	var pl plan
	logSeen := map[int64]bool{}
	auditSeen := map[int64]bool{}
	erased := map[int64]bool{}
	for _, x := range sessions {
		erased[x.id] = true
	}
	otherSeen := map[int64]bool{}
	for _, x := range sessions {
		p := newSpan(x, now)
		to := p.to
		if to.IsZero() {
			to = now
		}
		// the sessions that stay and share the number in that time
		orows, err := q.Query(`SELECT `+sessionCols+` FROM player_sessions WHERE server_id=? AND player_id=? AND joined_at<=? AND (left_at IS NULL OR left_at>=?)`,
			x.server, x.player, store.Time(to), store.Time(p.from))
		if err != nil {
			return plan{}, err
		}
		others, err := scanSessions(orows)
		if err != nil {
			return plan{}, err
		}
		for _, o := range others {
			if !erased[o.id] && !otherSeen[o.id] {
				otherSeen[o.id] = true
				pl.others = append(pl.others, newSpan(o, now))
			}
		}
		rows, err := q.Query(`SELECT id, ts, kind, text FROM modlog WHERE server_id=? AND day>=? AND day<=? AND ts>=? AND ts<=? AND kind<>'panel'`,
			x.server, p.from.UTC().Format("2006-01-02"), to.UTC().Format("2006-01-02"), store.Time(p.from), store.Time(to))
		if err != nil {
			return plan{}, err
		}
		var lines []logRow
		for rows.Next() {
			var l logRow
			var ts string
			if err := rows.Scan(&l.id, &ts, &l.kind, &l.text); err != nil {
				rows.Close()
				return plan{}, err
			}
			l.ts = store.ParseTime(ts)
			lines = append(lines, l)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return plan{}, err
		}
		p.aliases(lines)
		for _, l := range lines {
			if !logSeen[l.id] && p.namesPlayer(l.kind, l.text) && !pl.claimed(x.server, l.ts, l.kind, l.text) {
				logSeen[l.id] = true
				pl.logIDs = append(pl.logIDs, l.id)
			}
		}
		arows, err := q.Query(`SELECT id, ts, detail FROM audit WHERE action=? AND server_id=? AND ts>=? AND ts<=?`, audit.PlayerAction, x.server, store.Time(p.from), store.Time(to))
		if err != nil {
			return plan{}, err
		}
		for arows.Next() {
			var id int64
			var ats, detail string
			if err := arows.Scan(&id, &ats, &detail); err != nil {
				arows.Close()
				return plan{}, err
			}
			if d, ok := p.scrub(detail); ok && !auditSeen[id] && !pl.claimedAudit(x.server, store.ParseTime(ats), detail) {
				auditSeen[id] = true
				pl.auditEdit = append(pl.auditEdit, edit{id, d})
			}
		}
		err = arows.Err()
		arows.Close()
		if err != nil {
			return plan{}, err
		}
		pl.spans = append(pl.spans, p)
	}
	return pl, nil
}

// scrub replaces the name in the detail of a player action ("<number> <name>; <outcome>", written for the actions that
// hand out admin rights in the game). A detail that holds only the number names nobody and stays as it is.
func (p span) scrub(detail string) (string, bool) {
	rest, ok := strings.CutPrefix(detail, p.player+" ")
	if !ok {
		return "", false
	}
	for n := range p.names {
		if after, ok := strings.CutPrefix(rest, n); ok && (after == "" || strings.HasPrefix(after, ";")) {
			return p.player + " " + Removed + after, true
		}
	}
	return "", false
}

// forgets says whether a line belongs to any of the spans (the log rings).
func (pl plan) forgets(server string, ts time.Time, kind, text string) bool {
	for _, p := range pl.spans {
		if p.matches(server, ts, kind, text) {
			return !pl.claimed(server, ts, kind, text)
		}
	}
	return false
}

// claimed says whether a session that stays could claim the line as well.
func (pl plan) claimed(server string, ts time.Time, kind, text string) bool {
	for _, o := range pl.others {
		if o.matches(server, ts, kind, text) {
			return true
		}
	}
	return false
}

// claimedAudit is claimed for the detail of an audit row of a player action.
func (pl plan) claimedAudit(server string, ts time.Time, detail string) bool {
	for _, o := range pl.others {
		if o.server == server && o.in(ts) {
			if _, ok := o.scrub(detail); ok {
				return true
			}
		}
	}
	return false
}
