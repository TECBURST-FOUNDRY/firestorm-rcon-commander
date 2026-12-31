// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/announce"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/bans"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/textsafe"
)

// banRow is a ban as the API shows it, with what the caller may do.
type banRow struct {
	bans.Ban
	CanLift bool `json:"canLift"`
	// HiddenTags counts the reach tags that no server the reader may see carries: they are not named.
	HiddenTags int `json:"hiddenTags,omitempty"`
}

// row renders a ban for the request's principal. The identifier values (and
// the free text, redacted) are shown only with players.view_identifiers on
// the reach of the ban and on every server the values came from; nobody else
// gets values or keys (a key of a typed value, or of a value from another
// server, would confirm a guess).
func (s *Server) row(e *reachEval, b bans.Ban) (banRow, bool) {
	ident := e.identifiers(&b)
	opened := ident && (b.HWID != "" || b.IP != "" || b.UUID != "" || b.SteamID != "")
	if !ident {
		b = b.Redacted(s.d.Keys.RedactLine)
	}
	row := banRow{Ban: b, CanLift: e.covers(rbac.BansLift, specOf(&b))}
	if b.Reach == bans.ReachTags && !e.all(rbac.ServersView) {
		// the tags of servers the reader cannot see stay unnamed, only counted
		row.Tags = []string{}
		for _, t := range b.Tags {
			if e.visibleTags()[t] {
				row.Tags = append(row.Tags, t)
			} else {
				row.HiddenTags++
			}
		}
	}
	return row, opened
}

func (s *Server) listBans(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, offset := pageParams(r)
	e := s.newReachEval(r)
	all := s.d.Bans.List(bans.Filter{Q: q.Get("q"), Active: q.Get("active"), ServerID: q.Get("serverId"),
		Allow:       func(b *bans.Ban) bool { return e.sees(specOf(b)) },
		Identifiers: e.identifiers,
		Redact:      s.d.Keys.RedactLine,
	}) // newest first
	page := []banRow{}
	if offset < len(all) {
		opened := false
		for _, b := range all[offset:min(len(all), offset+limit)] {
			row, o := s.row(e, b)
			opened = opened || o
			page = append(page, row)
		}
		if opened {
			s.openedIdentifiers(r, "", "bans")
		}
	}
	writePage(w, page, len(all))
}

type aliasKey struct {
	HWID    string `json:"hwid"`
	SteamID string `json:"steamId"`
	UUID    string `json:"uuid"`
}

type banBody struct {
	Name            string   `json:"name"`
	HWID            string   `json:"hwid"`
	SteamID         string   `json:"steamId"`
	UUID            string   `json:"uuid"`
	IP              string   `json:"ip"`
	MatchIP         bool     `json:"matchIp"`
	Reason          string   `json:"reason"`
	ServerID        string   `json:"serverId"`
	Reach           string   `json:"reach"`
	Tags            []string `json:"tags"`
	DurationMinutes int      `json:"durationMinutes"`
	// SessionID names a history session: the server resolves its identifiers
	// (Identifiers picks the kinds), so a ban needs no identifier values.
	SessionID   int64      `json:"sessionId"`
	Identifiers []string   `json:"identifiers"`
	AliasKeys   []aliasKey `json:"aliasKeys"`
	// AliasSessions are other history sessions of the same person: each is
	// resolved like SessionID (history.view on its server, that server is a
	// source) and banned with the same Identifiers.
	AliasSessions []int64 `json:"aliasSessions"`
	announceBody
}

// maxAliasKeys caps the alias keys and alias sessions of one ban request:
// each one is resolved against the visible history and becomes a ban of its own.
// The UI caps the alias sessions it sends at the same number (MAX_ALIAS_SESSIONS in web/src/lib/people.ts).
const maxAliasKeys = 20

// maxBanMinutes caps a ban's length at ten years (and keeps the duration
// arithmetic far from overflow).
const maxBanMinutes = 5256000

// maxBanName is the longest name of a ban (characters).
const maxBanName = 100

func cleanReason(s string) string {
	s = instance.Clean(s)
	if len(s) > 200 { // at a character boundary: a cut character is invalid UTF-8, which PostgreSQL refuses
		cut := 200
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	return s
}

// parseReach reads reach, serverId and tags of a request. ok is false for
// an unknown reach.
func parseReach(reach, serverID string, tags []string) (reachSpec, bool) {
	sp := reachSpec{Reach: reach, ServerID: serverID}
	for _, t := range tags {
		if t = strings.TrimSpace(t); t != "" {
			sp.Tags = append(sp.Tags, t)
		}
	}
	if sp.Reach == "" {
		sp.Reach = bans.ReachAll
		if serverID != "" {
			sp.Reach = bans.ReachServer
		}
	}
	if sp.Reach != bans.ReachServer {
		sp.ServerID = "" // it means nothing for this reach and nobody checked it: it must not reach the audit log
	}
	switch sp.Reach {
	case bans.ReachServer:
		return sp, sp.ServerID != ""
	case bans.ReachTags:
		return sp, len(sp.Tags) > 0
	case bans.ReachAll:
		return sp, true
	}
	return sp, false
}

// checkReach validates a new ban's reach and the actor's right to ban on all
// of it; it writes the error itself. A server or tag outside the actor's
// scope answers like one that does not exist (403 reach), so the names of
// servers and tags the actor cannot see are not confirmed; only a principal
// who holds the permission everywhere gets the 400 that names the typo.
func (s *Server) checkReach(w http.ResponseWriter, r *http.Request, e *reachEval, sp reachSpec) bool {
	switch e.check(rbac.PlayersBan, sp) {
	case reachOK:
		return true
	case reachEmpty:
		if e.all(rbac.PlayersBan) {
			field := "serverId"
			if sp.Reach == bans.ReachTags {
				field = "tags"
			}
			writeErr(w, 400, "invalid_server", map[string]string{"field": field})
			return false
		}
	}
	s.denied(r, rbac.PlayersBan, "")
	writeErr(w, 403, "forbidden", map[string]string{"reason": "reach"})
	return false
}

// chosenKinds parses the identifiers of a ban request (nil = absent).
func chosenKinds(in []string) (set map[string]bool, ok bool) {
	if in == nil {
		return nil, true
	}
	set = map[string]bool{}
	for _, k := range in {
		switch k {
		case "hwid", "steamId", "uuid", "ip":
			set[k] = true
		default:
			return nil, false
		}
	}
	return set, true
}

// applyChosen narrows an identity to the kinds the admin picked. Without a
// choice an IP alone is refused unless matchIp was asked for. ok is false
// when nothing is left to match on.
func applyChosen(idn bans.Identity, chosen map[string]bool, matchIP bool) (bans.Identity, bool, bool) {
	if chosen != nil {
		if !chosen["hwid"] {
			idn.HWID = ""
		}
		if !chosen["steamId"] {
			idn.SteamID = ""
		}
		if !chosen["uuid"] {
			idn.UUID = ""
		}
		if !chosen["ip"] {
			idn.IP = ""
		}
		return idn, chosen["ip"], idn.HWID != "" || idn.SteamID != "" || idn.UUID != "" || idn.IP != ""
	}
	return idn, matchIP, idn.HWID != "" || idn.SteamID != "" || idn.UUID != "" || matchIP
}

func (s *Server) createBan(w http.ResponseWriter, r *http.Request) {
	var b banBody
	if !decode(w, r, &b) {
		return
	}
	reason := cleanReason(b.Reason)
	if reason == "" || b.DurationMinutes < 0 {
		writeErr(w, 400, "bad_request", nil)
		return
	}
	if utf8.RuneCountInString(strings.TrimSpace(b.Name)) > maxBanName {
		writeErr(w, 400, "bad_request", map[string]string{"field": "name"})
		return
	}
	if b.DurationMinutes > maxBanMinutes {
		writeErr(w, 400, "bad_request", map[string]string{"field": "durationMinutes"})
		return
	}
	sp, ok := parseReach(b.Reach, b.ServerID, b.Tags)
	if !ok {
		writeErr(w, 400, "bad_request", map[string]string{"field": "reach"})
		return
	}
	e := s.newReachEval(r)
	if !s.checkReach(w, r, e, sp) {
		return
	}
	// raw identifier values typed by the caller: whoever may type them may
	// also read them, so they need players.view_identifiers on the whole
	// reach (everyone else bans by session or live player)
	if (b.HWID != "" || b.SteamID != "" || b.UUID != "" || b.IP != "") && !e.covers(rbac.PlayersViewIdentifiers, sp) {
		s.denied(r, rbac.PlayersViewIdentifiers, "")
		writeErr(w, 403, "forbidden", map[string]string{"reason": "identifiers"})
		return
	}
	if len(b.AliasKeys)+len(b.AliasSessions) > maxAliasKeys {
		writeErr(w, 400, "bad_request", map[string]string{"field": "aliasKeys"})
		return
	}
	name := strings.TrimSpace(b.Name)
	idn := bans.Identity{HWID: b.HWID, SteamID: b.SteamID, UUID: b.UUID, IP: b.IP}
	matchIP := b.MatchIP
	chosen, okK := chosenKinds(b.Identifiers)
	if !okK {
		writeErr(w, 400, "bad_request", map[string]string{"field": "identifiers"})
		return
	}
	var aliases []bans.Identity
	var aliasSources [][]string
	var sources []string // typed values have none
	if b.SessionID != 0 {
		sess, found, herr := s.d.History.ByID(b.SessionID)
		if herr != nil { // a player that cannot be looked up is not "no such player": nothing is banned on a guess
			writeInternal(w, herr)
			return
		}
		if !found || !e.has(rbac.HistoryView, sess.ServerID) || !e.has(rbac.ServersView, sess.ServerID) {
			writeErr(w, 404, "invalid_player", nil)
			return
		}
		sources = []string{sess.ServerID}
		idn = bans.Identity{HWID: sess.HWID, SteamID: sess.SteamID, UUID: sess.UUID, IP: sess.IP}
		if name == "" {
			name = sess.Name
		}
		var okI bool
		if idn, matchIP, okI = applyChosen(idn, chosen, b.MatchIP); !okI {
			writeErr(w, 400, "no_identifier", nil)
			return
		}
		var okA bool
		var aerr error
		aliases, aliasSources, okA, aerr = s.resolveAliases(e, b.AliasKeys, chosen)
		if aerr != nil {
			writeInternal(w, aerr)
			return
		}
		if !okA {
			writeErr(w, 400, "bad_request", map[string]string{"field": "aliasKeys"})
			return
		}
		// an alias is matched without the IP, so compare without it: the main ban's own values (the same HWID and
		// UUID seen from another address) and the alias keys already resolved are the same person. A repeat is left
		// out only for a caller who may read the identifiers of both servers: else its absence would tell that a
		// hidden player has the same hardware id, so the alias is banned again (a second, equal ban is harmless).
		// seen holds whether the caller may read every server the value comes from.
		seen := map[bans.Identity]bool{}
		mark := func(id bans.Identity, readable bool) {
			if old, ok := seen[id]; ok {
				readable = readable && old
			}
			seen[id] = readable
		}
		mark(idn, e.has(rbac.PlayersViewIdentifiers, sess.ServerID))
		for i, a := range append([]bans.Identity{idn}, aliases...) {
			a.IP = ""
			readable := e.has(rbac.PlayersViewIdentifiers, sess.ServerID)
			if i > 0 {
				for _, src := range aliasSources[i-1] {
					readable = readable && e.has(rbac.PlayersViewIdentifiers, src)
				}
			}
			mark(a, readable)
		}
		named := map[int64]bool{} // a session named twice is one alias, whoever asks
		for _, id := range b.AliasSessions {
			if named[id] {
				continue
			}
			named[id] = true
			as, found, herr := s.d.History.ByID(id)
			if herr != nil {
				writeInternal(w, herr)
				return
			}
			if !found || !e.has(rbac.HistoryView, as.ServerID) || !e.has(rbac.ServersView, as.ServerID) {
				writeErr(w, 404, "invalid_player", nil)
				return
			}
			aid, _, okI := applyChosen(bans.Identity{HWID: as.HWID, SteamID: as.SteamID, UUID: as.UUID, IP: as.IP}, chosen, false)
			aid.IP = "" // an alias is matched on HWID, SteamID and UUID only: networks share IPs
			if !okI || aid == (bans.Identity{}) {
				continue
			}
			if readable, dup := seen[aid]; dup && readable && e.has(rbac.PlayersViewIdentifiers, as.ServerID) {
				continue
			}
			mark(aid, e.has(rbac.PlayersViewIdentifiers, as.ServerID))
			aliases, aliasSources = append(aliases, aid), append(aliasSources, []string{as.ServerID})
		}
	} else if len(b.AliasKeys) > 0 || len(b.AliasSessions) > 0 {
		writeErr(w, 400, "bad_request", map[string]string{"field": "aliasKeys"})
		return
	}
	actor := s.actor(r)
	mk := func(id bans.Identity, mip bool, src []string) bans.Input {
		return bans.Input{Name: name, Identity: id, MatchIP: mip, Reason: reason, Reach: sp.Reach, ServerID: sp.ServerID,
			Tags: sp.Tags, Duration: time.Duration(b.DurationMinutes) * time.Minute, CreatedBy: actor, Sources: src}
	}
	ban, err := s.d.Bans.Create(mk(idn, matchIP, sources))
	if err != nil {
		fail(w, err)
		return
	}
	s.audit(r, audit.BanCreate, sp.ServerID, strconv.FormatInt(ban.ID, 10), sp.Reach+" "+strings.Join(sp.Tags, ","))
	for i, a := range aliases {
		extra, err := s.d.Bans.Create(mk(a, false, aliasSources[i]))
		if err != nil {
			fail(w, err)
			return
		}
		s.audit(r, audit.BanCreate, sp.ServerID, strconv.FormatInt(extra.ID, 10), "alias of "+strconv.FormatInt(ban.ID, 10))
	}
	s.announce(r, b.announceBody, sp.ServerID, announce.Ban, ban.Name, reason, b.DurationMinutes)
	row, _ := s.row(e, ban)
	writeJSON(w, 201, row)
}

// resolveAliases turns alias keys into identities, resolved on the server
// and only inside the history the principal may see (history.view and
// servers.view). The sources of each alias are the servers of that history
// that hold its values. ok is false when a key resolves to nothing.
func (s *Server) resolveAliases(e *reachEval, keys []aliasKey, chosen map[string]bool) (ids []bans.Identity, sources [][]string, ok bool, err error) {
	if len(keys) == 0 {
		return nil, nil, true, nil
	}
	var seen []string
	for _, id := range e.ids {
		if e.has(rbac.HistoryView, id) && e.has(rbac.ServersView, id) {
			seen = append(seen, id)
		}
	}
	kinds := []struct {
		kind   string
		chosen bool
		get    func(aliasKey) string
	}{
		{privacy.KindHWID, chosen == nil || chosen["hwid"], func(a aliasKey) string { return a.HWID }},
		{privacy.KindSteam, chosen == nil || chosen["steamId"], func(a aliasKey) string { return a.SteamID }},
		{privacy.KindUUID, chosen == nil || chosen["uuid"], func(a aliasKey) string { return a.UUID }},
	}
	hits := make([]map[string]history.KeyHit, len(kinds))
	for i, k := range kinds {
		var ks []string
		for _, a := range keys {
			ks = append(ks, k.get(a))
		}
		if k.chosen {
			if hits[i], err = s.d.History.ValuesOfKeys(s.d.Keys, k.kind, ks, seen); err != nil {
				return nil, nil, false, err
			}
		}
	}
	for _, a := range keys {
		var idn bans.Identity
		dst := []*string{&idn.HWID, &idn.SteamID, &idn.UUID}
		var src []string
		found := false
		for i, k := range kinds {
			key := k.get(a)
			if key == "" || !k.chosen {
				continue
			}
			hit, okHit := hits[i][key]
			if !okHit {
				return nil, nil, false, nil
			}
			*dst[i] = hit.Value
			src = append(src, hit.Servers...)
			found = true
		}
		if found {
			ids = append(ids, idn)
			sources = append(sources, src)
		}
	}
	return ids, sources, true, nil
}

func (s *Server) deleteBan(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, 404, "ban_not_found", nil)
		return
	}
	ban, err := s.d.Bans.Get(id)
	if err != nil {
		fail(w, err)
		return
	}
	e := s.newReachEval(r)
	sp := specOf(&ban)
	if !e.sees(sp) { // not a ban this principal can see
		writeErr(w, 404, "ban_not_found", nil)
		return
	}
	if !e.covers(rbac.BansLift, sp) {
		s.denied(r, rbac.BansLift, "")
		writeErr(w, 403, "forbidden", map[string]string{"reason": "reach"})
		return
	}
	if err := s.d.Bans.Lift(id, s.actor(r)); err != nil {
		fail(w, err)
		return
	}
	s.audit(r, audit.BanLift, sp.ServerID, strconv.FormatInt(id, 10), "")
	w.WriteHeader(204)
}

func (s *Server) banPlayer(w http.ResponseWriter, r *http.Request, in *instance.Instance) {
	var b struct {
		Reason          string   `json:"reason"`
		DurationMinutes int      `json:"durationMinutes"`
		AllServers      bool     `json:"allServers"` // same as reach "all"
		Reach           string   `json:"reach"`
		Tags            []string `json:"tags"`
		MatchIP         bool     `json:"matchIp"`
		// Identifiers, when sent, lists what the ban stores and matches on.
		Identifiers []string `json:"identifiers"`
		// what the dialog showed of the player (see instance.PlayerCheck); an API client may leave both out
		PlayerName     string     `json:"playerName"`
		PlayerJoinedAt *time.Time `json:"playerJoinedAt"`
		announceBody
	}
	if !decode(w, r, &b) {
		return
	}
	reason := cleanReason(b.Reason)
	if reason == "" || b.DurationMinutes < 0 {
		writeErr(w, 400, "bad_request", nil)
		return
	}
	if b.DurationMinutes > maxBanMinutes {
		writeErr(w, 400, "bad_request", map[string]string{"field": "durationMinutes"})
		return
	}
	chosen, okIDs := chosenKinds(b.Identifiers)
	if !okIDs {
		writeErr(w, 400, "bad_request", map[string]string{"field": "identifiers"})
		return
	}
	sid, pid := in.Config().ID, r.PathValue("playerId")
	reach := b.Reach
	if reach == "" {
		reach = bans.ReachServer
		if b.AllServers {
			reach = bans.ReachAll
		}
	}
	sp, okR := parseReach(reach, sid, b.Tags)
	if !okR {
		writeErr(w, 400, "bad_request", map[string]string{"field": "reach"})
		return
	}
	e := s.newReachEval(r)
	if !s.checkReach(w, r, e, sp) {
		return
	}
	chk := instance.PlayerCheck{Name: b.PlayerName, JoinedAt: b.PlayerJoinedAt}
	if !chk.Empty() && !in.CheckPlayer(pid, chk) {
		writeErr(w, 409, "player_changed", nil)
		return
	}
	live, isLive := in.Player(pid)
	sess, inHistory, herr := s.d.History.LatestErr(sid, pid)
	if herr != nil { // the history is unreadable: the ban must not be made from the live values alone, without its session
		writeInternal(w, herr)
		return
	}
	if !isLive && !inHistory {
		writeErr(w, 404, "invalid_player", nil)
		return
	}
	if chk.Empty() {
		// a ban lasts: a person at the dialog must say whom she picked. An API token may send the number alone.
		if p := s.pr(r); p == nil || p.Token == nil {
			writeErr(w, 400, "bad_request", map[string]string{"field": "playerName"})
			return
		}
	}
	pick := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	if isLive && !(inHistory && sess.LeftAt == nil && strings.EqualFold(textsafe.Clean(sess.Name), live.Name) && instance.SameIP(sess.IP, live.IP) &&
		sess.IDs().MayBe(history.IDs{HWID: live.HWID, UUID: live.UUID, SteamID: live.SteamID})) {
		// the game reuses player IDs: an old or other person's session must
		// not lend its identifiers to the player who is on now; the same name and number from another address is
		// somebody else too (the game was restarted), and so may be one with which none of her identifiers
		// agrees (she came while the commander was away, and the history has not ended the session of before yet)
		sess = history.Session{}
	}
	idn := bans.Identity{HWID: pick(live.HWID, sess.HWID), SteamID: pick(live.SteamID, sess.SteamID),
		UUID: pick(live.UUID, sess.UUID), IP: pick(live.IP, sess.IP)}
	idn, matchIP, okI := applyChosen(idn, chosen, b.MatchIP)
	if !okI {
		// only an address is known: banning it hits everyone behind it, so the
		// admin has to ask for that (matchIp) instead of getting it silently
		writeErr(w, 400, "no_identifier", nil)
		return
	}
	actor := s.actor(r)
	ban, err := s.d.Bans.Create(bans.Input{Name: pick(live.Name, sess.Name), Identity: idn, MatchIP: matchIP, Reason: reason,
		Reach: sp.Reach, ServerID: sp.ServerID, Tags: sp.Tags, Duration: time.Duration(b.DurationMinutes) * time.Minute, CreatedBy: actor,
		Sources: []string{sid}})
	if err != nil {
		fail(w, err)
		return
	}
	s.audit(r, audit.BanCreate, sid, strconv.FormatInt(ban.ID, 10), sp.Reach+" "+strings.Join(sp.Tags, ",")+" player "+pid)
	if isLive {
		ctx, cancel := rconCtx(r)
		defer cancel()
		_, _ = in.Kick(instance.WithActor(ctx, actor), pid, "Banned: "+reason) // the ban stands; a later poll tries again
	}
	if !isLive || !live.Bot {
		s.announce(r, b.announceBody, sid, announce.Ban, pick(live.Name, sess.Name), reason, b.DurationMinutes)
	}
	row, _ := s.row(e, ban)
	writeJSON(w, 201, row)
}
