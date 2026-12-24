// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package erase

import (
	"context"
	"database/sql"
	"fmt"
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
	// DropFromMemory removes the people with these author keys from the conversations in memory; the function it returns
	// puts them back (an erasure that did not happen).
	DropFromMemory(keys []string) (restore func())
	// Configured says whether a service was ever set up; without one no deletion is queued.
	Configured() bool
	// RemoveChecks deletes checks in the caller's transaction and queues the deletion of those the service may hold.
	RemoveChecks(tx *sql.Tx, at time.Time, ids []string, queue bool) (int, error)
}

// DefaultSettleWait is how long erasing waits for the queued events and log lines to be written.
const DefaultSettleWait = 15 * time.Second

// Options build a Service.
type Options struct {
	DB    *store.Store
	Keyer *privacy.Keyer
	// Chat is the chat moderation (nil: there are no chat rows and nothing at a service).
	Chat Chat
	// FlushLog writes the moderation log lines queued so far (history.Recorder.FlushLog); nil: nothing to wait for.
	FlushLog func(context.Context) error
	// Settle returns once the player events queued so far (joins, leaves, new names) are written
	// (history.Recorder.Settle); nil: nothing to wait for. Looking before they are written would miss a session.
	Settle func(context.Context) error
	// SettleWait is how long Settle and FlushLog may take together; 15 seconds by default.
	SettleWait time.Duration
	// Online says whether a player on one of the servers holds identifiers that satisfy match (fleet.Fleet.AnyIdent): a
	// person who is on a server is not erased, whatever the history says yet.
	Online func(match func(hwid, uuid, steam string) bool) bool
	// ForgetLines removes lines from the log rings of the servers (fleet.Fleet.ForgetLines); nil: no rings.
	ForgetLines func(match func(serverID string, ts time.Time, kind, text string) bool) int
	// BansDeleted is called after bans were deleted, with their ids (bans.Service.Forget): they stop holding at once.
	BansDeleted func(ids []int64)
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
}

// settle waits until what the servers reported before this moment is in the tables: player events and moderation log
// lines. When that does not happen in time nothing is looked at, and ErrNotSettled says so.
func (s *Service) settle(ctx context.Context) error {
	wait := s.o.SettleWait
	if wait <= 0 {
		wait = DefaultSettleWait
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	if s.o.Settle != nil {
		if err := s.o.Settle(ctx); err != nil {
			return fmt.Errorf("%w: %v", ErrNotSettled, err)
		}
	}
	// lines still queued for the table would be written after the delete
	if s.o.FlushLog != nil {
		if err := s.o.FlushLog(ctx); err != nil {
			return fmt.Errorf("%w: %v", ErrNotSettled, err)
		}
	}
	return nil
}

// onServer says whether a player who is on a server now is the person the selection names, by what the servers hold in
// memory: the history learns of a join a moment later.
func (s *Service) onServer(sel map[idk]bool) bool {
	if s.o.Online == nil {
		return false
	}
	return s.o.Online(func(hwid, uuid, steam string) bool { return decide(identsOfBan(hwid, uuid, steam), sel) })
}

// identOnServer marks the identities of the graph that a player on a server holds.
func (s *Service) identOnServer(g *graph, online map[idk]bool) {
	if s.o.Online == nil {
		return
	}
	for r := range g.nodes {
		r := r
		if s.o.Online(func(hwid, uuid, steam string) bool {
			for _, h := range identsOfBan(hwid, uuid, steam) {
				if h == r {
					return true
				}
			}
			return false
		}) {
			online[r] = true
		}
	}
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
	all, err := loadBy(q, refs, maxSessions)
	if err != nil {
		return nil, err
	}
	var out []sess
	for _, x := range all {
		if decide(x.idents(), sel) {
			out = append(out, x)
		}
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

// bansOf returns the ids of the bans that belong to the selection (decide): a ban that holds only a name or an address is not
// the person's, as neither links anybody.
func bansOf(q querier, sel map[idk]bool) ([]int64, error) {
	bs, err := readBans(q)
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, b := range bs {
		if decide(b.held, sel) {
			out = append(out, b.id)
		}
	}
	return out, nil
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
	if err := s.settle(ctx); err != nil {
		return Preview{}, err
	}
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
	s.identOnServer(g, online)
	return Preview{Identities: g.view(sel, online), Online: anyOpen(sessions) || s.onServer(sel), Counts: c, Token: g.token()}, nil
}

// Erase removes the picked identities' sessions and the rest of the person's data. token is the one the preview gave; when
// the data changed since, ErrChanged. It refuses while a session is open (ErrPlayerOnline). record, when set, writes the
// audit row of the erasure in the same transaction (it gets the counts; the row must hold no name and no identifier).
//
// The order matters: first the chat moderation is held (nothing is sent, nothing is taken in) and the person is dropped
// from its memory; then ONE transaction queues the deletions at the service and removes the rows here, so they happen
// together or not at all; last the log rings and the ban list in memory lose the person. When the transaction fails, every
// row is as it was and the memory of the chat moderation is put back. When the answer of the commit is lost and the rows
// show it went through, the erasure counts as done; when nothing shows which it was, ErrOutcomeUnknown (preview again: the
// sessions are gone if it went through).
func (s *Service) Erase(ctx context.Context, st Start, picks []Ref, withBans bool, token string, record func(tx *sql.Tx, r Result) error) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.settle(ctx); err != nil {
		return Result{}, err
	}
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
	// a person who is on a server is not erased, whether or not the history has the join yet. This comes before the hold of
	// the chat moderation, which takes in what was handed over before it: whoever is off the servers now wrote their last
	// message before they left, so it is taken in by then, and the rows are there to remove.
	if anyOpen(sessions) || s.onServer(sel) {
		return Result{}, ErrPlayerOnline
	}
	keys := keysOf(s.o.Keyer, g, sel)
	queue := false
	undo := func() {}
	if s.o.Chat != nil {
		release := s.o.Chat.Hold()
		defer release()
		if s.onServer(sel) { // came back while the hold was taken
			return Result{}, ErrPlayerOnline
		}
		beside, err := chatmod.KeysBeside(s.o.DB.DB, keys)
		if err != nil {
			return Result{}, err
		}
		restore := s.o.Chat.DropFromMemory(append(append([]string{}, keys...), beside...))
		undo = restore
		defer func() { undo() }() // runs before the release: an erasure that did not happen leaves the memory as it was
		queue = s.o.Chat.Configured()
	}

	now := s.o.Now()
	var res Result
	var pl plan
	var banIDs []int64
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
	var sids []int64
	for _, x := range again {
		sids = append(sids, x.id)
	}
	if err := checkStartRemoved(g, sel, sids); err != nil {
		return fail(err)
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
		if banIDs, err = bansOf(tx, sel); err != nil {
			return fail(err)
		}
		if res.Bans, err = deleteIDs(tx, `DELETE FROM bans WHERE id IN (`, banIDs); err != nil {
			return fail(err)
		}
	}
	if res.Sessions, err = deleteIDs(tx, `DELETE FROM player_sessions WHERE id IN (`, sids); err != nil {
		return fail(err)
	}
	if record != nil {
		if err := record(tx, res); err != nil {
			return fail(err)
		}
	}
	if err := tx.Commit(); err != nil {
		// the answer of the commit may be lost: the sessions say what happened
		left, cerr := countSessions(s.o.DB.DB, sids)
		switch {
		case cerr != nil || len(sids) == 0:
			undo = func() {} // nobody knows: the memory stays as it is
			return Result{}, fmt.Errorf("%w: %v", ErrOutcomeUnknown, err)
		case left > 0:
			return Result{}, err
		}
		log.Printf("erase: the answer of the commit was lost, the rows show that it went through")
	}
	undo = func() {}
	if s.o.ForgetLines != nil {
		res.RingLines = s.o.ForgetLines(pl.forgets)
	}
	if len(banIDs) > 0 && s.o.BansDeleted != nil {
		s.o.BansDeleted(banIDs)
	}
	return res, nil
}

// checkStartRemoved fails when a session the start names belongs to the selection and is not among the ones that are
// removed. A typed hardware id also starts from the sessions of other people who show it: those stay, and that is no error.
func checkStartRemoved(g *graph, sel map[idk]bool, removed []int64) error {
	have := make(map[int64]bool, len(removed))
	for _, id := range removed {
		have[id] = true
	}
	for _, id := range g.startSessions {
		x, ok := g.sessions[id]
		if !ok || have[id] {
			continue
		}
		if held := x.idents(); len(held) == 0 || decide(held, sel) {
			return ErrStartNotRemoved
		}
	}
	return nil
}

// countSessions says how many of the sessions are still in the table.
func countSessions(q querier, ids []int64) (int, error) {
	n := 0
	for len(ids) > 0 {
		k := min(len(ids), 200)
		args := make([]any, k)
		for i, id := range ids[:k] {
			args[i] = id
		}
		rows, err := q.Query(`SELECT COUNT(*) FROM player_sessions WHERE id IN (`+marks(k)+`)`, args...)
		if err != nil {
			return 0, err
		}
		c := 0
		if rows.Next() {
			if err := rows.Scan(&c); err != nil {
				rows.Close()
				return 0, err
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return 0, err
		}
		n += c
		ids = ids[k:]
	}
	return n, nil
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
