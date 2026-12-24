// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package erase removes one person's data for good: their sessions in the player history, the lines of the moderation log
// and the rows of the audit log that name them by a structured player reference, their bans if asked, the chat checks in
// which they take part, and at the chat moderation service everything that was sent under their author keys.
//
// Who the person is, is never decided alone. Preview starts from one history row or one typed value and lists every
// identity (a UUID, a hardware id, a SteamID) that shares a session with it, with what links it; the same UUID or SteamID
// is selected, a link through a hardware id is not (a player can send any text as hardware id). Erase takes exactly the
// identities the administrator picked and a token over what the preview showed: when the data changed since, it
// refuses. A name or an IP address never links anybody, and a part of a name never matches a line.
package erase

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// Errors of Preview and Erase; the API maps each to a code.
var (
	ErrNotFound      = errors.New("erase: no such history row")
	ErrBadStart      = errors.New("erase: the start is neither a history row nor a typed value of a known kind")
	ErrBadPick       = errors.New("erase: a picked identity is not one the preview lists")
	ErrNothingPicked = errors.New("erase: nothing is picked")
	ErrPlayerOnline  = errors.New("erase: the player is online")
	ErrChanged       = errors.New("erase: the data changed since the preview")
	// ErrStartNotRemoved: a session of the start that belongs to the selection is not among those the erasure would remove. Nothing is changed.
	ErrStartNotRemoved = errors.New("erase: a session of the start is not among those removed")
	ErrTooMany         = errors.New("erase: too many sessions to look at at once")
	// ErrNotSettled: the events the servers reported were not written in time, so the history may lack a session: nothing
	// was looked at and nothing changed. Try again.
	ErrNotSettled = errors.New("erase: the queued player events were not written in time")
	// ErrOutcomeUnknown: the answer of the commit was lost and the rows do not show whether it went through.
	ErrOutcomeUnknown = errors.New("erase: it is not known whether the erasure was done")
)

// Limits that keep one request small. A hardware id that many sessions share is shown, with its count, but not followed.
const (
	maxShared   = 100   // sessions of one hardware id that are followed
	maxSessions = 20000 // sessions of one erasure
	maxNames    = 5
)

// Ref names one identity: Kind is privacy.KindUUID, KindHWID or KindSteam.
type Ref struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// Start is where an erasure begins: a history row (SessionID) or one typed value (Kind and Value).
type Start struct {
	SessionID int64  `json:"sessionId,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Value     string `json:"value,omitempty"`
}

// Link says what ties an identity to the start: Via is "start", or the kind of the identifier both share (UUID, hardware
// id, SteamID) and Value is that identifier.
type Link struct {
	Via   string `json:"via"`
	Value string `json:"value,omitempty"`
}

// Identity is one UUID, hardware id or SteamID found in the history.
type Identity struct {
	Kind      string     `json:"kind"`
	Value     string     `json:"value"`
	Names     []string   `json:"names"`
	Visits    int        `json:"visits"`
	Servers   []string   `json:"servers"`
	FirstSeen *time.Time `json:"firstSeen"`
	LastSeen  *time.Time `json:"lastSeen"`
	// Links says what ties it to the start; empty for the start itself ("start" is then the only link).
	Links []Link `json:"links"`
	// Selected: it is in the selection this answer counts (the preselected identities when no picks were given).
	Selected bool `json:"selected"`
	// Shared: so many sessions hold this identifier that it is not followed to others (a made-up hardware id).
	Shared bool `json:"shared"`
	// Online: a session of it is open.
	Online bool `json:"online"`
}

// Counts are what an erasure of the selection removes (Audit: rows in which the name is replaced).
type Counts struct {
	Sessions int `json:"sessions"`
	LogLines int `json:"logLines"`
	Checks   int `json:"checks"`
	Bans     int `json:"bans"`
	Audit    int `json:"audit"`
}

// idk is one identity: its kind and its canonical value.
type idk struct{ kind, canon string }

// sess is a row of player_sessions.
type sess struct {
	id                   int64
	server, player, name string
	hwid, uuid, steam    string
	joined               time.Time
	left                 *time.Time
}

func (x sess) open() bool { return x.left == nil }

// idents are the identities a session holds.
func (x sess) idents() []idk {
	var out []idk
	for _, p := range []struct{ k, v string }{{privacy.KindUUID, x.uuid}, {privacy.KindHWID, x.hwid}, {privacy.KindSteam, x.steam}} {
		if c := canon(p.k, p.v); c != "" {
			out = append(out, idk{p.k, c})
		}
	}
	return out
}

// canon is the form in which two values of a kind are the same: lower case and trimmed (as the keys are made), and for a
// SteamID the form of the game whatever the spelling.
func canon(kind, v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if kind == privacy.KindSteam {
		if n, ok := gamelog.NormalizeSteamID(v); ok {
			return strings.ToLower(n)
		}
	}
	return strings.ToLower(v)
}

// spellings are the values to look for in the history for one identity: a SteamID is stored as the game wrote it, with or
// without leading zeros.
func spellings(r idk) []string {
	if r.kind != privacy.KindSteam {
		return []string{r.canon}
	}
	out := []string{r.canon}
	if h := strings.TrimLeft(strings.TrimPrefix(r.canon, "0x"), "0"); strings.HasPrefix(r.canon, "0x") && h != "" {
		out = append(out, "0x"+h)
	}
	return out
}

// node is an identity found while following the links.
type node struct {
	ref      idk
	forms    map[string]bool // the lower-case trimmed forms stored in the history (what the author keys are made of)
	display  string
	sessions map[int64]bool
	links    map[Link]bool
	trusted  bool // linked through a UUID or SteamID only: selected by default
	shared   bool
	count    int // visits of a shared identifier (the sessions are not loaded)
	isStart  bool
}

// graph is everything one Preview or Erase found out.
type graph struct {
	start    Start
	startRef *idk // a typed start
	nodes    map[idk]*node
	sessions map[int64]sess
	// startSessions are the sessions the start names (a row; or the sessions that hold the typed value)
	startSessions []int64
	// banIDs are the bans that hold any identity of the graph: what the token covers of them
	banIDs []int64
}

type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

const sessionCols = `id, server_id, player_id, name, hwid, uuid, steam_id, joined_at, left_at`

func scanSessions(rows *sql.Rows) ([]sess, error) {
	defer rows.Close()
	var out []sess
	for rows.Next() {
		var x sess
		var joined string
		var left sql.NullString
		if err := rows.Scan(&x.id, &x.server, &x.player, &x.name, &x.hwid, &x.uuid, &x.steam, &joined, &left); err != nil {
			return nil, err
		}
		x.joined = store.ParseTime(joined)
		if left.Valid {
			t := store.ParseTime(left.String)
			x.left = &t
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func kindColumn(kind string) string {
	switch kind {
	case privacy.KindUUID:
		return "uuid"
	case privacy.KindHWID:
		return "hwid"
	}
	return "steam_id"
}

// loadBy returns the sessions that hold one of the identities, at most limit (limit+1 rows are read, so the caller can tell
// that there are more). Each kind is a statement of its own, in chunks, so no statement carries many values. The databases
// fold only ASCII in lower() (SQLite everywhere, PostgreSQL by the locale of the database) while Go folds more (the dotted
// capital I and the Kelvin sign become ASCII letters): a stored "HW-Ä1" is not the lower-case form "hw-ä1" in any statement,
// and a stored "HW-K1" (Kelvin sign) is not "hw-k1". So the rows of the kind that hold a letter outside ASCII are always
// read and compared in Go as well (wide); a row that is all ASCII is found by the statement. An erasure that did not find
// the session would report success.
func loadBy(q querier, refs []idk, limit int) ([]sess, error) {
	seen := map[int64]bool{}
	var out []sess
	for _, kind := range []string{privacy.KindUUID, privacy.KindHWID, privacy.KindSteam} {
		var vals []any
		wide := map[string]bool{}
		for _, r := range refs {
			switch {
			case r.kind != kind:
			default:
				wide[r.canon] = true
				if isASCII(r.canon) {
					for _, v := range spellings(r) {
						vals = append(vals, v)
					}
				}
			}
		}
		for len(vals) > 0 {
			n := min(len(vals), 200)
			rows, err := q.Query(`SELECT `+sessionCols+` FROM player_sessions WHERE LOWER(TRIM(`+kindColumn(kind)+`)) IN (`+marks(n)+`) ORDER BY id LIMIT ?`,
				append(append([]any{}, vals[:n]...), limit+1)...)
			if err != nil {
				return nil, err
			}
			got, err := scanSessions(rows)
			if err != nil {
				return nil, err
			}
			for _, x := range got {
				if !seen[x.id] {
					seen[x.id] = true
					out = append(out, x)
				}
			}
			if len(out) > limit {
				return nil, ErrTooMany
			}
			vals = vals[n:]
		}
		if len(wide) > 0 {
			got, err := loadWide(q, kind, wide)
			if err != nil {
				return nil, err
			}
			for _, x := range got {
				if !seen[x.id] {
					seen[x.id] = true
					out = append(out, x)
				}
			}
			if len(out) > limit {
				return nil, ErrTooMany
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out, nil
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// loadWide returns the sessions whose value of the kind is one of want in its canonical form, comparing in Go. Only rows
// that hold a letter outside ASCII are read (more bytes than characters, the same test on both databases): an all-ASCII value
// is folded alike by the databases and by Go, and the statements of loadBy and countOf find it.
func loadWide(q querier, kind string, want map[string]bool) ([]sess, error) {
	col := kindColumn(kind)
	rows, err := q.Query(`SELECT ` + sessionCols + ` FROM player_sessions WHERE ` + col + ` <> '' AND octet_length(` + col + `) <> length(` + col + `) ORDER BY id`)
	if err != nil {
		return nil, err
	}
	all, err := scanSessions(rows)
	if err != nil {
		return nil, err
	}
	var out []sess
	for _, x := range all {
		for _, r := range x.idents() {
			if r.kind == kind && want[r.canon] {
				out = append(out, x)
				break
			}
		}
	}
	return out, nil
}

func marks(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

func loadByID(q querier, id int64) (sess, bool, error) {
	rows, err := q.Query(`SELECT `+sessionCols+` FROM player_sessions WHERE id=?`, id)
	if err != nil {
		return sess{}, false, err
	}
	got, err := scanSessions(rows)
	if err != nil || len(got) == 0 {
		return sess{}, false, err
	}
	return got[0], true, nil
}

// countOf is the number of sessions that hold one identity: the rows of all-ASCII values by a statement, the others by
// comparing in Go (see loadBy); the two sets share no row.
func countOf(q querier, r idk) (int, error) {
	got, err := loadWide(q, r.kind, map[string]bool{r.canon: true})
	if err != nil {
		return 0, err
	}
	n := len(got)
	if !isASCII(r.canon) {
		return n, nil
	}
	vals := make([]any, 0, 2)
	for _, v := range spellings(r) {
		vals = append(vals, v)
	}
	col := kindColumn(r.kind)
	rows, err := q.Query(`SELECT COUNT(*) FROM player_sessions WHERE octet_length(`+col+`) = length(`+col+`) AND LOWER(TRIM(`+col+`)) IN (`+marks(len(vals))+`)`, vals...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	c := 0
	if rows.Next() {
		if err := rows.Scan(&c); err != nil {
			return 0, err
		}
	}
	return n + c, rows.Err()
}

func (g *graph) node(r idk) *node {
	n := g.nodes[r]
	if n == nil {
		n = &node{ref: r, forms: map[string]bool{}, sessions: map[int64]bool{}, links: map[Link]bool{}}
		g.nodes[r] = n
	}
	return n
}

// take registers a session and the identities it holds.
func (g *graph) take(x sess) {
	if _, ok := g.sessions[x.id]; ok {
		return
	}
	g.sessions[x.id] = x
	for _, p := range []struct{ k, v string }{{privacy.KindUUID, x.uuid}, {privacy.KindHWID, x.hwid}, {privacy.KindSteam, x.steam}} {
		c := canon(p.k, p.v)
		if c == "" {
			continue
		}
		n := g.node(idk{p.k, c})
		n.sessions[x.id] = true
		n.forms[strings.ToLower(strings.TrimSpace(p.v))] = true
		n.display = strings.TrimSpace(p.v)
		if p.k == privacy.KindSteam {
			if v, ok := gamelog.NormalizeSteamID(p.v); ok {
				n.display = v
			}
		}
	}
}

// build follows the links from the start.
func build(q querier, st Start) (*graph, error) {
	g := &graph{start: st, nodes: map[idk]*node{}, sessions: map[int64]sess{}}
	var startRefs []idk
	switch {
	case st.SessionID != 0 && st.Kind == "" && st.Value == "":
		x, ok, err := loadByID(q, st.SessionID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, ErrNotFound
		}
		g.take(x)
		g.startSessions = []int64{x.id}
		startRefs = x.idents()
		// the hardware id of a row that has neither UUID nor SteamID is all there is of the person
		strong := false
		for _, r := range startRefs {
			strong = strong || r.kind != privacy.KindHWID
		}
		for _, r := range startRefs {
			n := g.node(r)
			n.isStart = true
			n.links[Link{Via: "start"}] = true
			n.trusted = r.kind != privacy.KindHWID || !strong
		}
	case st.SessionID == 0 && (st.Kind == privacy.KindUUID || st.Kind == privacy.KindHWID || st.Kind == privacy.KindSteam):
		c := canon(st.Kind, st.Value)
		if st.Kind == privacy.KindSteam {
			if _, ok := gamelog.NormalizeSteamID(st.Value); !ok {
				return nil, ErrBadStart
			}
		}
		if c == "" || len(c) > 200 {
			return nil, ErrBadStart
		}
		r := idk{st.Kind, c}
		g.startRef = &r
		startRefs = []idk{r}
		n := g.node(r)
		n.isStart, n.trusted = true, true
		n.links[Link{Via: "start"}] = true
		n.display = strings.TrimSpace(st.Value)
		if st.Kind == privacy.KindSteam {
			n.display, _ = gamelog.NormalizeSteamID(st.Value)
			for _, v := range spellings(r) { // the game may have written it with or without leading zeros
				n.forms[v] = true
			}
		} else {
			n.forms[c] = true
		}
		got, err := loadBy(q, startRefs, maxSessions)
		if err != nil {
			return nil, err
		}
		for _, x := range got {
			g.take(x)
			g.startSessions = append(g.startSessions, x.id)
		}
	default:
		return nil, ErrBadStart
	}

	// 1. every session that holds a trusted identity; what such a session holds besides becomes trusted when the link is a
	// UUID or a SteamID (a hardware id, even the start's own, links to the others but never makes them trusted)
	done := map[idk]bool{}
	for {
		var todo []idk
		for r, n := range g.nodes {
			if n.trusted && !done[r] {
				todo = append(todo, r)
				done[r] = true
			}
		}
		if len(todo) == 0 {
			break
		}
		sort.Slice(todo, func(i, j int) bool { return todo[i].canon < todo[j].canon })
		got, err := loadBy(q, todo, maxSessions-len(g.sessions))
		if err != nil {
			return nil, err
		}
		for _, x := range got {
			g.take(x)
		}
		for _, x := range g.sessions {
			held := x.idents()
			strong := false
			for _, r := range held {
				strong = strong || (r.kind != privacy.KindHWID && g.nodes[r].trusted)
			}
			if !strong {
				continue
			}
			for _, r := range held {
				if r.kind != privacy.KindHWID {
					g.nodes[r].trusted = true
				}
			}
		}
	}

	// 2. who else holds the hardware ids found so far: shown, never selected. A hardware id that very many sessions hold is
	// not followed.
	var hw []idk
	for r, n := range g.nodes {
		if r.kind == privacy.KindHWID && !done[r] {
			_ = n
			hw = append(hw, r)
		}
	}
	sort.Slice(hw, func(i, j int) bool { return hw[i].canon < hw[j].canon })
	var follow []idk
	for _, r := range hw {
		c, err := countOf(q, r)
		if err != nil {
			return nil, err
		}
		if c > maxShared {
			g.nodes[r].shared, g.nodes[r].count = true, c
			continue
		}
		follow = append(follow, r)
	}
	if len(follow) > 0 {
		got, err := loadBy(q, follow, maxSessions-len(g.sessions))
		if err != nil {
			return nil, err
		}
		for _, x := range got {
			g.take(x)
		}
	}

	// 3. what links what: in one session, a trusted identity or a followed hardware id links every other identity of it
	for _, x := range g.sessions {
		held := x.idents()
		for _, a := range held {
			na := g.nodes[a]
			if !na.trusted && !(a.kind == privacy.KindHWID && !na.shared) {
				continue
			}
			for _, b := range held {
				if a != b {
					g.nodes[b].links[Link{Via: a.kind, Value: na.display}] = true
				}
			}
		}
	}
	ids, err := bansHolding(q, g)
	if err != nil {
		return nil, err
	}
	g.banIDs = ids
	return g, nil
}

// decide says whether a row (a session or a ban) that holds the identities held belongs to the person the selection names.
// A picked UUID or SteamID is enough. A picked hardware id alone is not: a player can send any text as hardware id, so a row
// that reaches the selection only through it goes only when it holds no UUID or SteamID that is not picked as well.
func decide(held []idk, sel map[idk]bool) bool {
	hw := false
	for _, r := range held {
		if sel[r] {
			if r.kind != privacy.KindHWID {
				return true
			}
			hw = true
		}
	}
	if !hw {
		return false
	}
	for _, r := range held {
		if r.kind != privacy.KindHWID && !sel[r] {
			return false
		}
	}
	return true
}

// identsOfBan are the identities a ban holds (a name or an address is no identity).
func identsOfBan(hwid, uuid, steam string) []idk {
	var out []idk
	for _, p := range []struct{ k, v string }{{privacy.KindUUID, uuid}, {privacy.KindHWID, hwid}, {privacy.KindSteam, steam}} {
		if c := canon(p.k, store.CleanText(p.v)); c != "" {
			out = append(out, idk{p.k, c})
		}
	}
	return out
}

type banRow struct {
	id   int64
	held []idk
}

func readBans(q querier) ([]banRow, error) {
	rows, err := q.Query(`SELECT id, hwid, uuid, steam_id FROM bans ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []banRow
	for rows.Next() {
		var id int64
		var hwid, uuid, steam string
		if err := rows.Scan(&id, &hwid, &uuid, &steam); err != nil {
			return nil, err
		}
		out = append(out, banRow{id, identsOfBan(hwid, uuid, steam)})
	}
	return out, rows.Err()
}

// bansHolding returns the bans that hold any identity of the graph.
func bansHolding(q querier, g *graph) ([]int64, error) {
	bs, err := readBans(q)
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, b := range bs {
		for _, r := range b.held {
			if _, ok := g.nodes[r]; ok {
				out = append(out, b.id)
				break
			}
		}
	}
	return out, nil
}

// ---- the answer ----

// view builds the identities of the answer for a selection.
func (g *graph) view(sel map[idk]bool, online map[idk]bool) []Identity {
	var out []Identity
	for r, n := range g.nodes {
		id := Identity{Kind: r.kind, Value: n.display, Names: []string{}, Servers: []string{}, Links: []Link{}, Selected: sel[r], Shared: n.shared, Online: online[r]}
		var ss []sess
		for sid := range n.sessions {
			ss = append(ss, g.sessions[sid])
		}
		sort.Slice(ss, func(i, j int) bool { return ss[i].joined.After(ss[j].joined) })
		seenName, seenSrv := map[string]bool{}, map[string]bool{}
		for _, x := range ss {
			if !seenName[x.name] && len(id.Names) < maxNames {
				seenName[x.name] = true
				id.Names = append(id.Names, x.name)
			}
			if !seenSrv[x.server] {
				seenSrv[x.server] = true
				id.Servers = append(id.Servers, x.server)
			}
		}
		sort.Strings(id.Servers)
		id.Visits = len(ss)
		if n.shared {
			id.Visits = n.count
		}
		if len(ss) > 0 {
			l, f := ss[0].joined, ss[len(ss)-1].joined
			id.LastSeen, id.FirstSeen = &l, &f
		}
		for l := range n.links {
			id.Links = append(id.Links, l)
		}
		sort.Slice(id.Links, func(i, j int) bool {
			a, b := id.Links[i], id.Links[j]
			if a.Via != b.Via {
				return a.Via == "start" || (b.Via != "start" && a.Via < b.Via)
			}
			return a.Value < b.Value
		})
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Selected != b.Selected {
			return a.Selected
		}
		ka, kb := kindOrder(a.Kind), kindOrder(b.Kind)
		if ka != kb {
			return ka < kb
		}
		return a.Value < b.Value
	})
	return out
}

func kindOrder(k string) int {
	switch k {
	case privacy.KindUUID:
		return 0
	case privacy.KindSteam:
		return 1
	}
	return 2
}

// defaults is the selection when nobody picked: the trusted identities.
func (g *graph) defaults() map[idk]bool {
	sel := map[idk]bool{}
	for r, n := range g.nodes {
		if n.trusted {
			sel[r] = true
		}
	}
	return sel
}

// selection turns picks into a selection; every pick must be an identity of the graph.
func (g *graph) selection(picks []Ref) (map[idk]bool, error) {
	sel := map[idk]bool{}
	for _, p := range picks {
		if p.Kind != privacy.KindUUID && p.Kind != privacy.KindHWID && p.Kind != privacy.KindSteam {
			return nil, ErrBadPick
		}
		r := idk{p.Kind, canon(p.Kind, p.Value)}
		if _, ok := g.nodes[r]; !ok || r.canon == "" {
			return nil, ErrBadPick
		}
		sel[r] = true
	}
	return sel, nil
}

// token is the hash of what the preview shows: the start, and for every identity its kind, value, the sessions that hold
// it, and whether it is selected by default or shared.
func (g *graph) token() string {
	h := sha256.New()
	w := func(s string) { h.Write([]byte(s)); h.Write([]byte{0}) }
	w("erase-v1")
	w(g.start.Kind)
	w(canon(g.start.Kind, g.start.Value))
	w(itoa(g.start.SessionID))
	var refs []idk
	for r := range g.nodes {
		refs = append(refs, r)
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].kind != refs[j].kind {
			return refs[i].kind < refs[j].kind
		}
		return refs[i].canon < refs[j].canon
	})
	for _, id := range g.banIDs {
		w("ban" + itoa(id))
	}
	for _, r := range refs {
		n := g.nodes[r]
		w(r.kind)
		w(r.canon)
		if n.trusted {
			w("t")
		}
		if n.shared {
			w("s" + itoa(int64(n.count)))
		}
		var ids []int64
		for id := range n.sessions {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		for _, id := range ids {
			x := g.sessions[id]
			w(itoa(id))
			if x.open() { // a player who left, or came back, changes it
				w("open")
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
