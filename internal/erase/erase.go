// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package erase

import (
	"context"
	"database/sql"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/chatmod"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// Chat is the chat moderation service as erasing needs it (*chatmod.Service).
type Chat interface {
	// Hold stops the sender and the intake until the returned function is called.
	Hold() (release func())
	// DropFromMemory removes the people with these author keys from the conversations in memory.
	DropFromMemory(keys []string)
	// Configured says whether a service was ever set up; without one no deletion is queued.
	Configured() bool
	// RemoveChecks deletes checks in the caller's transaction and queues the deletion of those the service may hold.
	RemoveChecks(tx *sql.Tx, at time.Time, ids []string, queue bool) (int, error)
}

// Options build a Service.
type Options struct {
	DB    *store.Store
	Keyer *privacy.Keyer
	// Chat is the chat moderation (nil: there are no chat rows and nothing at a service).
	Chat Chat
	// FlushLog writes the moderation log lines queued so far (history.Recorder.FlushLog); nil: nothing to wait for.
	FlushLog func(context.Context) error
	// ForgetLines removes lines from the log rings of the servers (fleet.Fleet.ForgetLines); nil: no rings.
	ForgetLines func(match func(serverID string, ts time.Time, kind, text string) bool) int
	// BansChanged is called after bans were deleted (bans.Service.Reload); its error is logged and returned in Result.
	BansChanged func() error
	// Now is the clock; time.Now by default.
	Now func() time.Time
}

// Service removes people.
type Service struct {
	o  Options
	mu sync.Mutex // one erasure or preview at a time
}

// New returns the service.
func New(o Options) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Service{o: o}
}

// Preview is what a person's erasure would take away, and who that person is.
type Preview struct {
	Identities []Identity `json:"identities"`
	// Online: a session of the selection is open; the erasure is refused while it is.
	Online bool   `json:"online"`
	Counts Counts `json:"counts"`
	Token  string `json:"token"`
}

// Result is what an erasure did.
type Result struct {
	Counts
	// Deletions is the number of deletions queued for the chat moderation service.
	Deletions int `json:"deletions"`
	// RingLines is the number of lines removed from the log rings in memory.
	RingLines int `json:"ringLines"`
	// BansStale is set when the bans were deleted but the list in memory could not be read again: the program must be
	// restarted for the person to be free of them.
	BansStale bool `json:"bansStale,omitempty"`
}

// sessionsOf returns the sessions of a selection: every session that holds a selected identity, and the start row when it
// holds no identity at all (nothing links it to anything, and it is the one thing the administrator pointed at).
func (s *Service) sessionsOf(q querier, g *graph, sel map[idk]bool) ([]sess, error) {
	var refs []idk
	for r := range sel {
		refs = append(refs, r)
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].kind != refs[j].kind {
			return refs[i].kind < refs[j].kind
		}
		return refs[i].canon < refs[j].canon
	})
	out, err := loadBy(q, refs, maxSessions)
	if err != nil {
		return nil, err
	}
	have := map[int64]bool{}
	for _, x := range out {
		have[x.id] = true
	}
	if g.start.SessionID != 0 {
		if x, ok, err := loadByID(q, g.start.SessionID); err != nil {
			return nil, err
		} else if ok && len(x.idents()) == 0 && !have[x.id] {
			out = append(out, x)
		}
	}
	return out, nil
}

// keysOf are the author keys of a selection: of every spelling of every selected identity, never of a name or an address.
func keysOf(k *privacy.Keyer, g *graph, sel map[idk]bool) []string {
	set := map[string]bool{}
	for r := range sel {
		n := g.nodes[r]
		forms := map[string]bool{}
		for f := range n.forms {
			forms[f] = true
		}
		for _, f := range spellings(r) {
			forms[f] = true
		}
		for f := range forms {
			if key := k.AuthorKey(r.kind, f); key != "" {
				set[key] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// bansOf returns the ids of the bans that hold a selected hardware id, UUID or SteamID. A ban that holds only a name or an
// address is not the person's: neither links anybody.
func bansOf(q querier, sel map[idk]bool) ([]int64, error) {
	rows, err := q.Query(`SELECT id, hwid, uuid, steam_id FROM bans ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		var hwid, uuid, steam string
		if err := rows.Scan(&id, &hwid, &uuid, &steam); err != nil {
			return nil, err
		}
		for _, p := range []struct{ k, v string }{{privacy.KindHWID, hwid}, {privacy.KindUUID, uuid}, {privacy.KindSteam, steam}} {
			if c := canon(p.k, store.CleanText(p.v)); c != "" && sel[idk{p.k, c}] {
				out = append(out, id)
				break
			}
		}
	}
	return out, rows.Err()
}

func uniq(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// onlineOf marks the identities of the selection that have an open session.
func onlineOf(sessions []sess) map[idk]bool {
	out := map[idk]bool{}
	for _, x := range sessions {
		if x.open() {
			for _, r := range x.idents() {
				out[r] = true
			}
		}
	}
	return out
}

// Preview finds the identities linked to the start and counts what erasing the selection would remove. picks is the
// selection (nil: the identities that are linked through a UUID or SteamID).
func (s *Service) Preview(ctx context.Context, st Start, picks []Ref) (Preview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := build(s.o.DB.DB, st)
	if err != nil {
		return Preview{}, err
	}
	sel := g.defaults()
	if picks != nil {
		if sel, err = g.selection(picks); err != nil {
			return Preview{}, err
		}
	}
	sessions, err := s.sessionsOf(s.o.DB.DB, g, sel)
	if err != nil {
		return Preview{}, err
	}
	pl, err := planFor(s.o.DB.DB, sessions, s.o.Now())
	if err != nil {
		return Preview{}, err
	}
	c := Counts{Sessions: len(sessions), LogLines: len(pl.logIDs), Audit: len(pl.auditEdit)}
	ban, err := bansOf(s.o.DB.DB, sel)
	if err != nil {
		return Preview{}, err
	}
	c.Bans = len(ban)
	if s.o.Chat != nil {
		keys := keysOf(s.o.Keyer, g, sel)
		beside, err := chatmod.KeysBeside(s.o.DB.DB, keys)
		if err != nil {
			return Preview{}, err
		}
		refs, err := chatmod.ChecksOfAuthors(s.o.DB.DB, append(keys, beside...))
		if err != nil {
			return Preview{}, err
		}
		ids := map[string]bool{}
		for _, r := range refs {
			ids[r.ID] = true
		}
		c.Checks = len(ids)
	}
	online := onlineOf(sessions)
	return Preview{Identities: g.view(sel, online), Online: len(online) > 0, Counts: c, Token: g.token()}, nil
}

// Erase removes the picked identities' sessions and the rest of the person's data. token is the one the preview gave; when
// the data changed since, ErrChanged. It refuses while a session is open (ErrPlayerOnline).
//
// The order matters: first the chat moderation is held (nothing is sent, nothing is taken in) and the person is dropped
// from its memory; then ONE transaction queues the deletions at the service and removes the local rows, so they happen
// together or not at all; last the log rings lose the lines. A failed commit leaves every row as it was. What stays
// different then: the memory of the chat moderation has forgotten the person's messages as context for the messages of
// others (they are sent without them), and a request to the service that was under way was cancelled and is sent again.
func (s *Service) Erase(ctx context.Context, st Start, picks []Ref, withBans bool, token string) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := build(s.o.DB.DB, st)
	if err != nil {
		return Result{}, err
	}
	if g.token() != token {
		return Result{}, ErrChanged
	}
	sel, err := g.selection(picks)
	if err != nil {
		return Result{}, err
	}
	sessions, err := s.sessionsOf(s.o.DB.DB, g, sel)
	if err != nil {
		return Result{}, err
	}
	if len(sel) == 0 && len(sessions) == 0 {
		return Result{}, ErrNothingPicked
	}
	if len(onlineOf(sessions)) > 0 || anyOpen(sessions) {
		return Result{}, ErrPlayerOnline
	}
	// lines still queued for the table would be written after the delete
	if s.o.FlushLog != nil {
		if err := s.o.FlushLog(ctx); err != nil {
			return Result{}, err
		}
	}
	keys := keysOf(s.o.Keyer, g, sel)
	queue := false
	if s.o.Chat != nil {
		release := s.o.Chat.Hold()
		defer release()
		beside, err := chatmod.KeysBeside(s.o.DB.DB, keys)
		if err != nil {
			return Result{}, err
		}
		s.o.Chat.DropFromMemory(append(append([]string{}, keys...), beside...))
		queue = s.o.Chat.Configured()
	}

	now := s.o.Now()
	var res Result
	var pl plan
	tx, err := s.o.DB.DB.Begin()
	if err != nil {
		return Result{}, err
	}
	fail := func(err error) (Result, error) {
		tx.Rollback()
		return Result{}, err
	}
	// what the transaction sees must be what the person was shown: the same sessions, none of them open
	again, err := s.sessionsOf(tx, g, sel)
	if err != nil {
		return fail(err)
	}
	if !sameSessions(sessions, again) {
		return fail(ErrChanged)
	}
	if anyOpen(again) {
		return fail(ErrPlayerOnline)
	}
	if pl, err = planFor(tx, again, now); err != nil {
		return fail(err)
	}
	if s.o.Chat != nil {
		beside, err := chatmod.KeysBeside(tx, keys)
		if err != nil {
			return fail(err)
		}
		all := append(append([]string{}, keys...), beside...)
		if len(all) > 0 {
			refs, err := chatmod.ChecksOfAuthors(tx, all)
			if err != nil {
				return fail(err)
			}
			var ids []string
			for _, r := range refs {
				ids = append(ids, r.ID)
			}
			ids = uniq(ids)
			before, err := deletionRows(tx)
			if err != nil {
				return fail(err)
			}
			if res.Checks, err = s.o.Chat.RemoveChecks(tx, now, ids, queue); err != nil {
				return fail(err)
			}
			if queue {
				if err := chatmod.QueueAuthorDeletion(tx, all, now); err != nil {
					return fail(err)
				}
				after, err := deletionRows(tx)
				if err != nil {
					return fail(err)
				}
				res.Deletions = after - before
			}
		}
	}
	if res.LogLines, err = deleteIDs(tx, `DELETE FROM modlog WHERE id IN (`, pl.logIDs); err != nil {
		return fail(err)
	}
	for _, e := range pl.auditEdit {
		if _, err := tx.Exec(`UPDATE audit SET detail=? WHERE id=?`, e.detail, e.id); err != nil {
			return fail(err)
		}
	}
	res.Audit = len(pl.auditEdit)
	if withBans {
		ids, err := bansOf(tx, sel)
		if err != nil {
			return fail(err)
		}
		if res.Bans, err = deleteIDs(tx, `DELETE FROM bans WHERE id IN (`, ids); err != nil {
			return fail(err)
		}
	}
	var sids []int64
	for _, x := range again {
		sids = append(sids, x.id)
	}
	if res.Sessions, err = deleteIDs(tx, `DELETE FROM player_sessions WHERE id IN (`, sids); err != nil {
		return fail(err)
	}
	if err := tx.Commit(); err != nil {
		return Result{}, err
	}
	if s.o.ForgetLines != nil {
		res.RingLines = s.o.ForgetLines(pl.forgets)
	}
	if res.Bans > 0 && s.o.BansChanged != nil {
		if err := s.o.BansChanged(); err != nil {
			log.Printf("erase: the bans were deleted but the list in memory could not be read again: %v", err)
			res.BansStale = true
		}
	}
	return res, nil
}

func anyOpen(ss []sess) bool {
	for _, x := range ss {
		if x.open() {
			return true
		}
	}
	return false
}

func sameSessions(a, b []sess) bool {
	if len(a) != len(b) {
		return false
	}
	m := map[int64]bool{}
	for _, x := range a {
		m[x.id] = true
	}
	for _, x := range b {
		if !m[x.id] {
			return false
		}
	}
	return true
}

// deleteIDs runs a DELETE ... WHERE id IN ( ... ) in chunks and says how many rows went.
func deleteIDs(tx *sql.Tx, stmt string, ids []int64) (int, error) {
	total := 0
	for len(ids) > 0 {
		n := min(len(ids), 200)
		args := make([]any, n)
		for i, id := range ids[:n] {
			args[i] = id
		}
		res, err := tx.Exec(stmt+strings.TrimSuffix(strings.Repeat("?,", n), ",")+`)`, args...)
		if err != nil {
			return 0, err
		}
		k, _ := res.RowsAffected()
		total += int(k)
		ids = ids[n:]
	}
	return total, nil
}

func deletionRows(tx *sql.Tx) (int, error) {
	var n int
	err := tx.QueryRow(`SELECT COUNT(*) FROM chat_deletions`).Scan(&n)
	return n, err
}
