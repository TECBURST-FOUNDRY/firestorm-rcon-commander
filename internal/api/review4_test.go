// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
)

// Review 3, R1: with another reach than "server" the server id of a ban request means nothing and nobody checks it,
// so it does not reach the audit log.
func TestUncheckedServerIDOfABanDoesNotReachTheAuditLog(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := w.do("POST", "/api/bans", map[string]any{"sessionId": w.sessionID(w.mod, w.eu1), "identifiers": []string{"hwid"}, "reason": "x",
		"reach": "tags", "tags": []string{"eu"}, "serverId": strings.Repeat("x", 8000)}, nil, w.mod)
	if r.Code != 201 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	es, err := audit.New(w.st).List(audit.Filter{Action: audit.BanCreate})
	if err != nil || len(es) == 0 {
		t.Fatal(es, err)
	}
	if es[0].ServerID != "" {
		t.Errorf("the audit row names a server nobody checked (%d bytes)", len(es[0].ServerID))
	}
}
