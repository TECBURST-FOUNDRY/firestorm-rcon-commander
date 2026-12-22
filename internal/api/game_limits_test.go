// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"strings"
	"testing"
)

// A ban name and an action text have a length limit: redaction and the game's command line would otherwise work on
// whatever a Moderator pastes.
func TestBanNameAndActionTextLimits(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	r := e.do("POST", "/api/bans", map[string]any{"name": strings.Repeat("n", 101), "hwid": "H1", "reason": "x"}, nil, c)
	if r.Code != 400 || errCode(r.Body) != "bad_request" || !strings.Contains(string(r.Body), `"name"`) {
		t.Fatalf("name of 101: %d %s", r.Code, r.Body)
	}
	if r := e.do("POST", "/api/bans", map[string]any{"name": strings.Repeat("ä", 100), "hwid": "H2", "reason": "x"}, nil, c); r.Code != 201 {
		t.Fatalf("name of 100 characters: %d %s", r.Code, r.Body)
	}
	r = e.do("POST", "/api/servers/"+id+"/actions", map[string]any{"action": "say", "text": strings.Repeat("t", 501)}, nil, c)
	if r.Code != 400 || errCode(r.Body) != "bad_request" || !strings.Contains(string(r.Body), `"text"`) {
		t.Fatalf("text of 501: %d %s", r.Code, r.Body)
	}
	if r := e.do("POST", "/api/servers/"+id+"/actions", map[string]any{"action": "say", "text": strings.Repeat("t", 500)}, nil, c); r.Code != 200 {
		t.Fatalf("text of 500: %d %s", r.Code, r.Body)
	}
}
