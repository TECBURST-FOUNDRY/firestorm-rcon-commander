// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// Anna plays on all three servers. Her computer was seen as EuAlt on a server the moderator may see and as UsAlt on
// one she may not.
func TestOtherNamesOfOneComputer(t *testing.T) {
	w := newWorld(t)
	visit := func(server, pid, name string, ago time.Duration) {
		at := time.Now().Add(-ago)
		w.hist.Track(server, gamelog.Event{Kind: gamelog.KindEnter, PlayerID: pid, Name: name, IP: "10.0.0.5", HWID: secretHWID}, at)
		w.hist.Track(server, gamelog.Event{Kind: gamelog.KindExit, PlayerID: pid, Name: name}, at.Add(time.Minute))
	}
	visit(w.us1, "81", "UsAlt", 3*time.Hour)
	visit(w.eu2, "82", "EuAlt", 2*time.Hour)
	names := func(server, c string) (code int, of5 []string) {
		r := w.do("GET", "/api/servers/"+server+"/names", nil, nil, c)
		var out map[string][]string
		json.Unmarshal(r.Body, &out)
		return r.Code, out["5"]
	}
	if _, n := names(w.eu1, w.admin); !slices.Equal(n, []string{"EuAlt", "UsAlt"}) {
		t.Errorf("admin: %v", n)
	}
	if _, n := names(w.eu1, w.mod); !slices.Equal(n, []string{"EuAlt"}) {
		t.Errorf("a name from a server the moderator may not see: %v", n)
	}
	if code, _ := names(w.us1, w.mod); code != 404 {
		t.Errorf("another server: %d", code)
	}
	shared := func(q, c string) (string, []history.Session) {
		r := w.do("GET", "/api/history/shared"+q, nil, nil, c)
		var rows []history.Session
		if err := json.Unmarshal(r.Body, &rows); err != nil || r.Code != 200 {
			t.Fatalf("%d %s", r.Code, r.Body)
		}
		return string(r.Body), rows
	}
	if body, rows := shared("", w.admin); !strings.Contains(body, "UsAlt") || !strings.Contains(body, secretHWID) || len(rows) != 5 {
		t.Errorf("admin: %s", body)
	}
	// a search for one name brings the others along; one for nobody brings nothing
	for q, want := range map[string]int{"?q=eualt": 3, "?q=nobody": 0, "": 3} {
		body, rows := shared(q, w.mod)
		if len(rows) != want || strings.Contains(body, "UsAlt") || strings.Contains(body, secretHWID) {
			t.Errorf("moderator %q: %s", q, body)
		}
		for _, s := range rows {
			if s.Keys == nil || s.Keys.HWID == "" || s.Keys.HWID != rows[0].Keys.HWID {
				t.Errorf("no common key: %s", body)
			}
		}
	}
	// a search by a hardware id the moderator may not read must not confirm it
	if _, rows := shared("?q="+secretHWID, w.mod); len(rows) != 0 {
		t.Errorf("searched by a hidden value: %v", rows)
	}
	if r := w.do("GET", "/api/history/shared", nil, nil, ""); r.Code != 401 {
		t.Errorf("without a login: %d", r.Code)
	}
}

// Identifiers may be read on EU One but not on US One. The rows of EU One are readable in the history, so a key that also
// stands in another answer would tell the value behind the same key on US One.
func TestSharedHardwareOfMixedRightsMatchesNoOtherKey(t *testing.T) {
	w := newWorld(t)
	w.newUser("mixed", rbac.RoleAdmin, rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{w.eu1}})
	if _, err := w.rbac.AddBinding(rbac.RoleViewer, rbac.UserSubject(w.userID("mixed")), rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{w.us1}}); err != nil {
		t.Fatal(err)
	}
	c := w.loginAs("mixed", "a-long-enough-pass")
	at := time.Now().Add(-time.Hour)
	w.hist.Track(w.us1, gamelog.Event{Kind: gamelog.KindEnter, PlayerID: "81", Name: "UsAlt", IP: "10.0.0.5", HWID: secretHWID, UUID: secretUUID}, at)
	w.hist.Track(w.us1, gamelog.Event{Kind: gamelog.KindExit, PlayerID: "81", Name: "UsAlt"}, at.Add(time.Minute))

	r := w.do("GET", "/api/history/shared", nil, nil, c)
	var rows []history.Session
	if err := json.Unmarshal(r.Body, &rows); err != nil || len(rows) != 3 { // Anna on both, UsAlt
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	noSecrets(t, "shared", string(r.Body))
	other := string(w.do("GET", "/api/history", nil, nil, c).Body)
	if !strings.Contains(other, secretHWID) || !strings.Contains(other, "k_") {
		t.Fatalf("the history shows values of one server and keys of the other: %s", other)
	}
	seen := map[string]bool{}
	for _, s := range rows {
		if s.Keys == nil || s.Keys.HWID == "" || s.Keys.HWID != rows[0].Keys.HWID {
			t.Errorf("the computer has no common key: %+v", s.Keys)
		}
		for _, k := range []string{s.Keys.HWID, s.Keys.IP, s.Keys.UUID, s.Keys.SteamID} {
			if k != "" && strings.Contains(other, k) {
				t.Errorf("key %s also stands in the history", k)
			}
		}
		if k := s.Keys.IP; k != "" && seen[k] {
			t.Errorf("two sessions tell that their addresses are equal")
		}
		seen[s.Keys.IP] = true
	}
}

// A caller who left while another request looks for shared hardware does not wait, and frees nothing.
func TestSharedHardwareRunsOneAtATime(t *testing.T) {
	s := &Server{sharedGate: make(chan struct{}, 1)}
	if !s.oneShared(httptest.NewRequest("GET", "/", nil)) {
		t.Fatal("the first request must run")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if s.oneShared(httptest.NewRequest("GET", "/", nil).WithContext(ctx)) {
		t.Fatal("a second request ran at the same time")
	}
}
