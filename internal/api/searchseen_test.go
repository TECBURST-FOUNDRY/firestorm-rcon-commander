// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"net/url"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
)

// Issue 42: the history, "Find player" with its other names, and the bans find a player by the name the screen shows.
func TestSearchesFindTheVisibleName(t *testing.T) {
	t.Parallel()
	e := setup(t)
	c := e.login()
	id := e.addServer(c)
	const raw = "Bor\u2069\u202eabc42"
	for i, n := range []string{"Kane", raw} { // one computer under two names
		at := time.Now().Add(time.Duration(i-9) * time.Hour)
		e.hist.Track(id, gamelog.Event{Kind: gamelog.KindEnter, PlayerID: itoa(int64(70 + i)), Name: n, IP: "198.18.0.7"}, at)
		e.hist.Track(id, gamelog.Event{Kind: gamelog.KindHWID, PlayerID: itoa(int64(70 + i)), HWID: "HW-SEEN-1"}, at)
	}
	if r := e.do("POST", "/api/bans", map[string]any{"name": raw, "hwid": "HW-SEEN-1", "reason": "x", "reach": "server", "serverId": id}, nil, c); r.Code != 201 {
		t.Fatalf("ban: %d %s", r.Code, r.Body)
	}
	for _, path := range []string{"/api/history", "/api/servers/" + id + "/history", "/api/history/shared", "/api/bans"} {
		for q, want := range map[string]string{"Borabc42": "1", raw: "1", "\u2068borabc42\u2069": "1", "Borabc43": "0"} {
			if r := e.do("GET", path+"?q="+url.QueryEscape(q), nil, nil, c); r.Code != 200 || r.H.Get("X-Total-Count") != want {
				t.Errorf("%s %q: %d, total %s, want %s", path, q, r.Code, r.H.Get("X-Total-Count"), want)
			}
		}
	}
}
