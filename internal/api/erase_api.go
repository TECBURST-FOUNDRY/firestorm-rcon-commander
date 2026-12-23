// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/erase"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
)

// maxPicks is the most identities one erasure names.
const maxPicks = 500

// eraseIn is the body of both erase routes. The start is a history row (sessionId) or one typed value (kind and value).
type eraseIn struct {
	SessionID int64       `json:"sessionId"`
	Kind      string      `json:"kind"`
	Value     string      `json:"value"`
	Picks     []erase.Ref `json:"picks"`
	Bans      bool        `json:"bans"`
	Token     string      `json:"token"`
}

func (in eraseIn) start() erase.Start {
	return erase.Start{SessionID: in.SessionID, Kind: in.Kind, Value: in.Value}
}

// valid checks the shape of the start and the picks; the field it names is the one that is wrong.
func (in eraseIn) valid(w http.ResponseWriter) bool {
	typed := in.Kind != "" || in.Value != ""
	switch {
	case in.SessionID < 0 || (in.SessionID > 0) == typed:
		writeErr(w, 400, "bad_request", map[string]string{"field": "sessionId"})
		return false
	case typed && (in.Kind != privacy.KindUUID && in.Kind != privacy.KindHWID && in.Kind != privacy.KindSteam):
		writeErr(w, 400, "bad_request", map[string]string{"field": "kind"})
		return false
	case typed && (in.Value == "" || len(in.Value) > 200):
		writeErr(w, 400, "bad_request", map[string]string{"field": "value"})
		return false
	case len(in.Picks) > maxPicks:
		writeErr(w, 400, "bad_request", map[string]string{"field": "picks"})
		return false
	}
	for _, p := range in.Picks {
		if len(p.Value) > 200 {
			writeErr(w, 400, "bad_request", map[string]string{"field": "picks"})
			return false
		}
	}
	return true
}

// failErase maps the errors of the erase package to codes.
func failErase(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, erase.ErrNotFound):
		writeErr(w, 404, "not_found", nil)
	case errors.Is(err, erase.ErrBadStart):
		writeErr(w, 400, "bad_request", map[string]string{"field": "value"})
	case errors.Is(err, erase.ErrBadPick), errors.Is(err, erase.ErrNothingPicked):
		writeErr(w, 400, "bad_request", map[string]string{"field": "picks"})
	case errors.Is(err, erase.ErrPlayerOnline):
		writeErr(w, 409, "player_online", nil)
	case errors.Is(err, erase.ErrChanged):
		writeErr(w, 409, "changed", nil)
	case errors.Is(err, erase.ErrTooMany):
		writeErr(w, 409, "too_many", nil)
	case errors.Is(err, erase.ErrNotSettled):
		writeUnavailable(w) // nothing was looked at, nothing was changed
	case errors.Is(err, erase.ErrOutcomeUnknown):
		writeErr(w, 503, "outcome_unknown", nil)
	default:
		writeInternal(w, err)
	}
}

func (s *Server) erasePreview(w http.ResponseWriter, r *http.Request) {
	if s.d.Erase == nil {
		writeErr(w, 404, "not_found", nil)
		return
	}
	var in eraseIn
	if !decode(w, r, &in) || !in.valid(w) {
		return
	}
	p, err := s.d.Erase.Preview(r.Context(), in.start(), in.Picks)
	if err != nil {
		failErase(w, err)
		return
	}
	s.openedIdentifiers(r, "", "players.erase")
	writeJSON(w, 200, p)
}

func (s *Server) erasePlayer(w http.ResponseWriter, r *http.Request) {
	if s.d.Erase == nil {
		writeErr(w, 404, "not_found", nil)
		return
	}
	var in eraseIn
	if !decode(w, r, &in) || !in.valid(w) {
		return
	}
	if in.Token == "" {
		writeErr(w, 400, "bad_request", map[string]string{"field": "token"})
		return
	}
	if !s.needFresh(w, r) { // for good: a stolen cookie is not enough
		return
	}
	s.d.Audit.Flush() // rows that wait for the database name players too
	// the audit row is written in the transaction of the removal, so it is there exactly when the removal is; counts only:
	// the row names no person and no identifier
	record := func(tx *sql.Tx, res erase.Result) error {
		e := audit.Entry{Action: audit.PlayerErase,
			Detail: fmt.Sprintf("sessions=%d logLines=%d checks=%d bans=%d audit=%d deletions=%d", res.Sessions, res.LogLines, res.Checks, res.Bans, res.Audit, res.Deletions)}
		if p := s.pr(r); p != nil {
			e.ActorID, e.Actor = p.User.ID, p.Actor
		}
		return s.d.Audit.AddTx(tx, e)
	}
	res, err := s.d.Erase.Erase(r.Context(), in.start(), in.Picks, in.Bans, in.Token, record)
	if err != nil {
		failErase(w, err)
		return
	}
	writeJSON(w, 200, res)
}
