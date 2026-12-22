// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"fmt"
	"net/http"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/announce"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// announceBody is the part of a ban, kick or mute request that asks to tell the players about it.
type announceBody struct {
	Announce bool `json:"announce"`
}

// announceKind are the actions of POST /servers/{id}/actions that can be announced.
var announceKind = map[string]string{"kick": announce.Kick, "forcekick": announce.Kick, "mute": announce.Mute}

// announce tells the players what was done to one of them, on every server where the caller may speak to everyone
// (chat.send): the name and the reason are free text, so an announcement must not reach a chat that is closed to the
// caller. It never fails the request, the action itself is done. from is the server of the action ("": none).
func (s *Server) announce(r *http.Request, b announceBody, from, kind, name, reason string, minutes int) {
	if !b.Announce {
		return
	}
	line := announce.Line(kind, name, reason, minutes)
	if line == "" {
		return
	}
	e := s.newReachEval(r)
	n := 0
	for _, id := range e.ids {
		if !e.has(rbac.ServersView, id) || !e.has(rbac.ChatSend, id) {
			continue
		}
		if in, ok := s.d.Fleet.Get(id); ok && in.Announce(s.actor(r), line) {
			n++
		}
	}
	if n > 0 { // one row, not one per server: a slow database would hold up the answer once for each
		s.audit(r, audit.PlayerAction, from, "announce", fmt.Sprintf("to %d servers: %s", n, line))
	}
}
