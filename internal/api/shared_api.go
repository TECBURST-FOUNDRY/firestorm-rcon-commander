// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"net/http"
	"strings"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
)

// sharedSearchPages: the newest matches of a search (in pages of history.MaxLimit) whose computers are looked up. The
// UI reads as many (SESSION_CAP in PlayerSearch.vue).
const sharedSearchPages = 5

// oneShared waits until no other request looks for shared hardware: the list of all computers and the search before a
// lookup read the whole history, and many open pages must not take every database connection. False: the caller is
// gone. The caller frees s.sharedGate.
func (s *Server) oneShared(r *http.Request) bool {
	select {
	case s.sharedGate <- struct{}{}:
		return true
	case <-r.Context().Done():
		return false
	}
}

// historyShared lists the computers (HWID) that played under more than one name; with q only those of the sessions
// the same search finds.
func (s *Server) historyShared(w http.ResponseWriter, r *http.Request) {
	if !s.oneShared(r) {
		return
	}
	defer func() { <-s.sharedGate }()
	limit, offset := pageParams(r)
	allowed, both, identSet := s.historyScope(r)
	qy := history.SharedQuery{Allowed: allowed, Limit: limit, Offset: offset}
	if q := strings.TrimSpace(r.URL.Query().Get("q")); q == "" {
		qy.All = true
	} else {
		for page := range sharedSearchPages {
			rows, total, err := s.d.History.Find(r.Context(), history.Query{Q: q, Limit: history.MaxLimit, Offset: page * history.MaxLimit, Allowed: allowed, Identifiers: both})
			if err != nil {
				writeInternal(w, err)
				return
			}
			for _, row := range rows {
				if row.HWID != "" {
					qy.HWIDs = append(qy.HWIDs, row.HWID)
				}
			}
			if (page+1)*history.MaxLimit >= total {
				break
			}
		}
	}
	rows, total, err := s.d.History.SharedHardware(r.Context(), qy)
	if err != nil {
		writeInternal(w, err)
		return
	}
	// One computer shows either values or keys, never both: the UI groups by them.
	hidden, open := map[string]bool{}, map[string]bool{}
	for _, row := range rows {
		if h := strings.ToLower(row.HWID); identSet[row.ServerID] {
			open[h] = true
		} else {
			hidden[h] = true
		}
	}
	opened := map[string]bool{}
	for i, row := range rows {
		if h := strings.ToLower(row.HWID); hidden[h] && open[h] {
			rows[i] = row.RedactedShared(s.d.Keys)
		} else if hidden[h] {
			rows[i] = row.Redacted(s.d.Keys)
		} else if !opened[row.ServerID] {
			opened[row.ServerID] = true
			s.openedIdentifiers(r, row.ServerID, "history")
		}
	}
	writePage(w, rows, total)
}

// otherNames answers, for every player on the server whose computer (HWID) also played under other names, those names,
// newest first.
func (s *Server) otherNames(w http.ResponseWriter, r *http.Request, in *instance.Instance) {
	allowed, _, _ := s.historyScope(r)
	out := map[string][]string{}
	players := in.Detail().PlayerList
	qy := history.SharedQuery{Allowed: allowed, Limit: history.MaxLimit}
	for _, p := range players {
		if p.HWID != "" {
			qy.HWIDs = append(qy.HWIDs, p.HWID)
		}
	}
	if !s.oneShared(r) {
		return
	}
	rows, _, err := s.d.History.SharedHardware(r.Context(), qy)
	<-s.sharedGate
	if err != nil {
		writeInternal(w, err)
		return
	}
	for _, p := range players {
		seen := map[string]bool{strings.ToLower(p.Name): true}
		for _, row := range rows {
			if n := strings.ToLower(row.Name); p.HWID != "" && strings.EqualFold(row.HWID, p.HWID) && !seen[n] {
				seen[n] = true
				out[p.ID] = append(out[p.ID], row.Name)
			}
		}
	}
	writeJSON(w, 200, out)
}
