// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package bans keeps the panel's own ban list and matches players against it.
// The game's KickBan is never used: it cannot be undone over RCON.
package bans

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/textsafe"
)

// Reach of a ban.
const (
	ReachServer = "server"
	ReachTags   = "tags"
	ReachAll    = "all"
)

// ErrNotFound is returned for an unknown ban id.
var ErrNotFound = errors.New("bans: not found")

// ErrBadReach is returned for a reach without its server or tags.
var ErrBadReach = errors.New("bans: bad reach")

// ErrNoIdentifier is returned when a ban names nobody.
var ErrNoIdentifier = errors.New("bans: no identifier")

// Ban is a ban as the API shows it.
type Ban struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	HWID      string     `json:"hwid"`
	SteamID   string     `json:"steamId"`
	UUID      string     `json:"uuid"`
	IP        string     `json:"ip"`
	MatchIP   bool       `json:"matchIp"`
	Reason    string     `json:"reason"`
	ServerID  *string    `json:"serverId"`  // reach server: its id, else null
	Reach     string     `json:"reach"`     // server | tags | all
	Tags      []string   `json:"tags"`      // reach tags
	CreatedBy string     `json:"createdBy"` // user name
	LiftedBy  string     `json:"liftedBy"`
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt *time.Time `json:"expiresAt"`
	Active    bool       `json:"active"`
	LiftedAt  *time.Time `json:"liftedAt"`
	Hits      int        `json:"hits"`
	LastHitAt *time.Time `json:"lastHitAt"`
	// Known says which identifiers the ban holds; sent instead of the values
	// (and instead of any key: a key of a typed value would confirm a guess,
	// a key of a value from another server would confirm it there) to
	// principals who may not see the values.
	Known *Kinds `json:"known,omitempty"`
	// Sources are the servers the identifier values came from: the server of
	// the history session or live player, of every alias session. Typed
	// values have none (empty, known). SourcesUnknown marks a ban from before
	// sources were stored; its values need players.view_identifiers on every
	// server. Neither is sent.
	Sources        []string `json:"-"`
	SourcesUnknown bool     `json:"-"`
}

// Kinds says which identifier kinds a ban holds.
type Kinds struct {
	IP      bool `json:"ip,omitempty"`
	HWID    bool `json:"hwid,omitempty"`
	UUID    bool `json:"uuid,omitempty"`
	SteamID bool `json:"steamId,omitempty"`
}

// Redacted hides what a principal without players.view_identifiers must not
// read: the identifier values (the kinds stay visible as Known, no keys) and
// identifiers in the free text. redact is Keyer.RedactLine.
func (b Ban) Redacted(redact func(string) string) Ban {
	b.Known = &Kinds{IP: b.IP != "", HWID: b.HWID != "", UUID: b.UUID != "", SteamID: b.SteamID != ""}
	b.HWID, b.SteamID, b.UUID, b.IP = "", "", "", ""
	b.Name, b.Reason = redact(b.Name), redact(b.Reason)
	return b
}

// AppliesTo reports whether the ban holds on a server with these current tags.
func (b *Ban) AppliesTo(serverID string, tags []string) bool {
	switch b.Reach {
	case ReachServer:
		return b.ServerID != nil && *b.ServerID == serverID
	case ReachTags:
		for _, t := range b.Tags {
			for _, u := range tags {
				if t == u {
					return true
				}
			}
		}
		return false
	}
	return true
}

// Identity is what the panel knows about a player.
type Identity struct {
	HWID, SteamID, UUID, IP string
}

// Input creates a ban.
type Input struct {
	Name     string
	Identity Identity
	MatchIP  bool
	Reason   string
	Reach    string   // server | tags | all; "" = server if ServerID is set, else all
	ServerID string   // reach server
	Tags     []string // reach tags
	Duration time.Duration
	// CreatedBy is the actor's user name.
	CreatedBy string
	// Sources are the servers the identity came from (see Ban.Sources).
	Sources []string
}

// AllServers as Filter.ServerID selects the bans that hold on every server.
const AllServers = "*"

// Filter selects bans for List.
type Filter struct {
	Q        string
	Active   string // "true", "false", "all"/""
	ServerID string
	// Allow, if set, drops bans the caller may not see.
	Allow func(*Ban) bool
	// Identifiers, if set, says whether the caller may match q against the
	// identifier values of a ban; if not set, q matches them (internal use).
	Identifiers func(*Ban) bool
	// Redact, if set, is applied to name and reason before q is matched
	// against them when the caller may not see the identifiers of the ban.
	Redact func(string) string
}

// Service is the ban store.
type Service struct {
	db  *store.Store
	Now func() time.Time

	mu   sync.RWMutex
	bans []*Ban // all bans, oldest first

	// wmu serialises the writes that must not hold mu: mu is what Match (the enforcement of every server) needs, and
	// a database that does not answer must never make it wait.
	wmu sync.Mutex
	// dirtyHits are the bans whose hit counter waits to be written; one goroutine writes them (hitsFlushing).
	hitMu        sync.Mutex
	dirtyHits    map[int64]struct{}
	hitsFlushing bool
	hitsWriting  chan struct{} // closed when the write under way ends; nil: none (writeHits)
}

// New loads the bans from the database.
func New(db *store.Store) (*Service, error) {
	s := &Service{db: db, Now: time.Now}
	return s, s.Reload()
}

// Reload reads all bans from the database again (tests, tools).
//
// The list in memory is what enforces bans: it is replaced only by a complete read, never emptied first (a failed
// read keeps the last known list).
func (s *Service) Reload() error {
	var loaded []*Ban
	rows, err := s.db.DB.Query(`SELECT id,name,hwid,steam_id,uuid,ip,match_ip,reason,server_id,created_at,expires_at,lifted_at,hits,last_hit_at,reach,tags,created_by,lifted_by,sources FROM bans ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var b Ban
		var sid, exp, lifted, last, srcs sql.NullString
		var created, tags string
		var m int
		if err := rows.Scan(&b.ID, &b.Name, &b.HWID, &b.SteamID, &b.UUID, &b.IP, &m, &b.Reason, &sid, &created, &exp, &lifted, &b.Hits, &last,
			&b.Reach, &tags, &b.CreatedBy, &b.LiftedBy, &srcs); err != nil {
			return err
		}
		// a ban stored before the text was cleaned (SQLite took a NUL) is compared in its cleaned form
		c := store.CleanText
		b.Name, b.HWID, b.SteamID, b.UUID, b.IP, b.Reason = c(b.Name), c(b.HWID), c(b.SteamID), c(b.UUID), c(b.IP), c(b.Reason)
		b.Sources = []string{}
		if srcs.Valid {
			if err := store.ReadJSON(srcs.String, &b.Sources); err != nil {
				log.Printf("bans: the origin of ban %d is unknown (bans.sources): %v", b.ID, err)
				b.Sources, b.SourcesUnknown = []string{}, true
			}
		} else {
			b.SourcesUnknown = true
		}
		var terr error
		if b.Tags, terr = store.ReadStrings(tags); terr != nil {
			log.Printf("bans: ban %d applies to the tags %q only, the rest of its tags (bans.tags) is lost: %v. Ban the player again with the right tags, then lift this ban", b.ID, b.Tags, terr)
		}
		if b.Tags == nil {
			b.Tags = []string{}
		}
		b.MatchIP = m != 0
		b.CreatedAt = store.ParseTime(created)
		if sid.Valid {
			v := sid.String
			b.ServerID = &v
		}
		b.ExpiresAt = optTime(exp)
		b.LiftedAt = optTime(lifted)
		b.LastHitAt = optTime(last)
		loaded = append(loaded, &b)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	s.bans = loaded
	s.mu.Unlock()
	return nil
}

func optTime(n sql.NullString) *time.Time {
	if !n.Valid {
		return nil
	}
	t := store.ParseTime(n.String)
	return &t
}

func nullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return store.Time(*t)
}

func active(b *Ban, now time.Time) bool {
	if b.LiftedAt != nil {
		return false
	}
	return b.ExpiresAt == nil || b.ExpiresAt.After(now)
}

// view returns a copy with Active filled in.
func (s *Service) view(b *Ban) Ban {
	c := *b
	c.Active = active(b, s.Now())
	return c
}

// Create stores a ban. An IP-only ban always matches on the IP.
func (s *Service) Create(in Input) (Ban, error) {
	// every text field is cleaned (store.CleanText): PostgreSQL refuses NUL and invalid UTF-8, and the identifiers
	// must be the values the history and the live identity hold, which are cleaned where the game log is read
	c := store.CleanText
	id := Identity{
		HWID: strings.TrimSpace(c(in.Identity.HWID)), SteamID: strings.TrimSpace(c(in.Identity.SteamID)),
		UUID: strings.TrimSpace(c(in.Identity.UUID)), IP: strings.TrimSpace(c(in.Identity.IP)),
	}
	if id.HWID == "" && id.SteamID == "" && id.UUID == "" && id.IP == "" {
		return Ban{}, ErrNoIdentifier
	}
	matchIP := in.MatchIP
	if id.HWID == "" && id.SteamID == "" && id.UUID == "" {
		matchIP = true
	}
	now := s.Now().UTC().Truncate(time.Second)
	reach := in.Reach
	if reach == "" {
		reach = ReachAll
		if in.ServerID != "" {
			reach = ReachServer
		}
	}
	b := &Ban{Name: c(in.Name), HWID: id.HWID, SteamID: id.SteamID, UUID: id.UUID, IP: id.IP,
		MatchIP: matchIP, Reason: c(in.Reason), CreatedAt: now, Reach: reach, Tags: []string{}, CreatedBy: c(in.CreatedBy),
		Sources: normSources(in.Sources)}
	switch reach {
	case ReachServer:
		if in.ServerID == "" {
			return Ban{}, ErrBadReach
		}
		v := c(in.ServerID)
		b.ServerID = &v
	case ReachTags:
		for _, t := range in.Tags {
			if t = strings.TrimSpace(c(t)); t != "" {
				b.Tags = append(b.Tags, t)
			}
		}
		if len(b.Tags) == 0 {
			return Ban{}, ErrBadReach
		}
	case ReachAll:
	default:
		return Ban{}, ErrBadReach
	}
	if in.Duration > 0 {
		e := now.Add(in.Duration)
		b.ExpiresAt = &e
	}
	var sid any
	if b.ServerID != nil {
		sid = *b.ServerID
	}
	tagsJSON, _ := json.Marshal(b.Tags)
	srcJSON, _ := json.Marshal(b.Sources)
	var err error
	b.ID, err = store.InsertID(s.db.DB, `INSERT INTO bans(name,hwid,steam_id,uuid,ip,match_ip,reason,server_id,created_at,expires_at,reach,tags,created_by,sources) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		b.Name, b.HWID, b.SteamID, b.UUID, b.IP, boolInt(b.MatchIP), b.Reason, sid, store.Time(now), nullTime(b.ExpiresAt), b.Reach, string(tagsJSON), b.CreatedBy, string(srcJSON))
	if err != nil {
		return Ban{}, err
	}
	s.mu.Lock()
	s.bans = append(s.bans, b)
	out := s.view(b)
	s.mu.Unlock()
	return out, nil
}

// normSources sorts and deduplicates server ids (never nil).
func normSources(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, id := range in {
		id = store.CleanText(id)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Lift ends a ban at once; it stays in the list as inactive. by is the
// actor's user name. The database is written first and without the lock Match needs.
func (s *Service) Lift(id int64, by string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.mu.RLock()
	var found, lifted bool
	for _, b := range s.bans {
		if b.ID == id {
			found, lifted = true, b.LiftedAt != nil
			break
		}
	}
	s.mu.RUnlock()
	if !found {
		return ErrNotFound
	}
	if lifted {
		return nil
	}
	now := s.Now().UTC().Truncate(time.Second)
	if _, err := s.db.DB.Exec(`UPDATE bans SET lifted_at=?, lifted_by=? WHERE id=?`, store.Time(now), by, id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range s.bans {
		if b.ID == id {
			b.LiftedAt = &now
			b.LiftedBy = by
		}
	}
	return nil
}

// Get returns one ban.
func (s *Service) Get(id int64) (Ban, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, b := range s.bans {
		if b.ID == id {
			return s.view(b), nil
		}
	}
	return Ban{}, ErrNotFound
}

// List returns bans, newest first. The rows are copied under the lock and filtered after it is released: the
// callbacks of the filter (rights, redaction of a long text) never hold up Match, which enforces the bans.
func (s *Service) List(f Filter) []Ban {
	if !store.Storable(f.Q) { // stored text is cleaned: nothing holds such a value
		return []Ban{}
	}
	q := textsafe.NewNeedle(f.Q)
	s.mu.RLock()
	rows := make([]Ban, 0, len(s.bans))
	for i := len(s.bans) - 1; i >= 0; i-- {
		rows = append(rows, s.view(s.bans[i]))
	}
	s.mu.RUnlock()
	out := []Ban{}
	for i := range rows {
		b := &rows[i]
		v := *b
		switch f.Active {
		case "true":
			if !v.Active {
				continue
			}
		case "false":
			if v.Active {
				continue
			}
		}
		if f.Allow != nil && !f.Allow(b) {
			continue
		}
		if f.ServerID == AllServers && b.Reach != ReachAll {
			continue
		}
		if f.ServerID != "" && f.ServerID != AllServers && (b.Reach != ReachServer || *b.ServerID != f.ServerID) {
			continue
		}
		if q.Text != "" {
			hay := b.Name + " " + b.Reason
			if f.Identifiers == nil || f.Identifiers(b) {
				hay += " " + b.HWID + " " + b.SteamID + " " + b.UUID + " " + b.IP
			} else if f.Redact != nil {
				hay = f.Redact(b.Name) + " " + f.Redact(b.Reason)
			}
			if !q.In(hay) { // after Redact, which has to see the text as it is
				continue
			}
		}
		out = append(out, v)
	}
	return out
}

// Match returns the first active ban that applies to the player on a server
// with these current tags (tag bans are live). HWID, SteamID and UUID match
// when non-empty; IP only when the ban has matchIp.
func (s *Service) Match(serverID string, tags []string, id Identity) *Ban {
	now := s.Now()
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, b := range s.bans {
		if !active(b, now) {
			continue
		}
		if !b.AppliesTo(serverID, tags) {
			continue
		}
		if matches(b, id) {
			c := *b
			c.Active = true
			return &c
		}
	}
	return nil
}

func matches(b *Ban, id Identity) bool {
	eq := func(a, c string) bool { return a != "" && c != "" && strings.EqualFold(a, c) }
	return eq(b.HWID, id.HWID) || eq(b.SteamID, id.SteamID) || eq(b.UUID, id.UUID) ||
		(b.MatchIP && eq(b.IP, id.IP))
}

// RecordHit counts a banned person who came back and was removed.
func (s *Service) RecordHit(id int64) {
	s.mu.Lock()
	found := false
	for _, b := range s.bans {
		if b.ID == id {
			now := s.Now().UTC().Truncate(time.Second)
			b.Hits++
			b.LastHitAt = &now
			found = true
			break
		}
	}
	s.mu.Unlock()
	if !found {
		return
	}
	// a counter for the list only; the ban holds whatever the database does. Enforcement never waits for the write:
	// one goroutine writes the counters of the bans that were hit, and a database that hangs delays only that.
	s.hitMu.Lock()
	if s.dirtyHits == nil {
		s.dirtyHits = map[int64]struct{}{}
	}
	s.dirtyHits[id] = struct{}{}
	start := !s.hitsFlushing
	s.hitsFlushing = true
	s.hitMu.Unlock()
	if start {
		go s.flushHits()
	}
}

// flushLimit is how long FlushHits (the shutdown) spends on the counters that still wait.
var flushLimit = 5 * time.Second

// FlushHits writes the waiting hit counters now (shutdown, tests), for flushLimit at most: the limit ends a statement
// that hangs too. A write that is under way already is waited for: its counters are on no list any more.
func (s *Service) FlushHits() {
	ctx, cancel := context.WithTimeout(context.Background(), flushLimit)
	defer cancel()
	s.writeHits(ctx)
}

func (s *Service) flushHits() {
	for {
		time.Sleep(200 * time.Millisecond) // hits of a burst of joins go out together
		s.hitMu.Lock()
		if len(s.dirtyHits) == 0 {
			s.hitsFlushing = false
			s.hitMu.Unlock()
			return
		}
		s.hitMu.Unlock()
		s.writeHits(context.Background())
	}
}

// writeHits writes the waiting counters until ctx ends (the rest is logged as not written).
func (s *Service) writeHits(ctx context.Context) {
	s.hitMu.Lock()
	for s.hitsWriting != nil {
		busy := s.hitsWriting
		s.hitMu.Unlock()
		select {
		case <-busy:
		case <-ctx.Done():
			log.Printf("bans: the hit counters were not written: the database took too long")
			return
		}
		s.hitMu.Lock()
	}
	ids, done := s.dirtyHits, make(chan struct{})
	s.dirtyHits, s.hitsWriting = nil, done
	s.hitMu.Unlock()
	defer func() {
		s.hitMu.Lock()
		s.hitsWriting = nil
		s.hitMu.Unlock()
		close(done)
	}()
	skipped := 0
	for id := range ids {
		if ctx.Err() != nil {
			skipped++
			continue
		}
		s.mu.RLock()
		var hits int
		var last *time.Time
		for _, b := range s.bans {
			if b.ID == id {
				hits, last = b.Hits, b.LastHitAt
			}
		}
		s.mu.RUnlock()
		if last == nil {
			continue
		}
		if _, err := s.db.DB.ExecContext(ctx, `UPDATE bans SET hits=?, last_hit_at=? WHERE id=?`, hits, store.Time(*last), id); err != nil {
			log.Printf("bans: the hit counter of ban #%d was not written: %v", id, err)
		}
	}
	if skipped > 0 {
		log.Printf("bans: %d hit counter(s) were not written: the database took too long", skipped)
	}
}
