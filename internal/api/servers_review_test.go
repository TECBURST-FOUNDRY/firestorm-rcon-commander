// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// Regression tests for the review of PR #30 (I2, I5, M4, M7, M8, M12).

// I2: a field behind a global permission needs it whenever it is present, so the answer never depends on the current value.
func TestI2PresentFieldNeedsItsPermissionWhateverTheValue(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"updateCommand": "/bin/echo token=s3cret"}, nil, w.admin); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	for _, guess := range []string{"/bin/echo token=wrong", "/bin/echo token=s3cret"} { // the PoC: 403 then 200 told the value
		if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"updateCommand": guess}, nil, w.ia); r.Code != 403 {
			t.Errorf("updateCommand %q by a principal without servers.update_command: %d", guess, r.Code)
		}
	}
	for name, body := range map[string]map[string]any{
		"passwordFile": {"passwordFile": "/nowhere/pw"}, "password": {"password": ""}, "host": {"host": "127.0.0.1"},
		"rconPort": {"rconPort": w.rcon.Port()}, "runtime": {"runtime": "none"}, "unit": {"unit": ""}, "userUnit": {"userUnit": false},
		"tags": {"tags": []string{"eu"}}, "tags empty": {"tags": []string{}},
	} {
		if r := w.do("PATCH", "/api/servers/"+w.eu1, body, nil, w.ia); r.Code != 403 {
			t.Errorf("%s sent unchanged by a scoped admin: %d %s", name, r.Code, r.Body)
		}
	}
	// settings fields still work, and the form's usual body (only what changed) too
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"name": "EU One", "gamePort": nil}, nil, w.ia); r.Code != 200 {
		t.Errorf("settings: %d %s", r.Code, r.Body)
	}
	// the all-servers admin may send them all
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"tags": []string{"eu"}, "updateCommand": "/bin/echo token=s3cret", "host": "127.0.0.1"}, nil, w.admin); r.Code != 200 {
		t.Errorf("super admin: %d %s", r.Code, r.Body)
	}
}

// M8: autoUpdateWhenEmpty runs the update command, so it needs server.update on that server.
func TestM8AutoUpdateNeedsServerUpdate(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.rbac.PutRole(rbac.Role{ID: "settings", Name: "Settings", Perms: []rbac.Perm{rbac.ServersView, rbac.ServerSettings}})
	c := w.newUser("settingsonly", "settings", rbac.AllScope)
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"autoUpdateWhenEmpty": true}, nil, c); r.Code != 403 {
		t.Errorf("server.settings without server.update: %d %s", r.Code, r.Body)
	}
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"name": "Renamed"}, nil, c); r.Code != 200 {
		t.Errorf("rename: %d %s", r.Code, r.Body)
	}
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"autoUpdateWhenEmpty": false}, nil, w.ia); r.Code != 200 { // Admin on eu1 holds server.update there
		t.Errorf("server.update on that server: %d %s", r.Code, r.Body)
	}
	if r := w.do("PATCH", "/api/servers/"+w.eu2, map[string]any{"autoUpdateWhenEmpty": true}, nil, w.ia); r.Code != 404 {
		t.Errorf("another server: %d", r.Code)
	}
	if r := w.do("POST", "/api/servers", map[string]any{"name": "New", "host": "127.0.0.1", "rconPort": w.rcon.Port(), "password": "p", "autoUpdateWhenEmpty": true}, nil, c); r.Code != 403 {
		t.Errorf("create: %d", r.Code)
	}
}

// I5: tags are a set; reordering them is no change.
func TestI5TagOrderIsNoChange(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"tags": []string{"eu", "zz", "eu"}}, nil, w.admin); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	var d struct {
		Tags []string `json:"tags"`
	}
	json.Unmarshal(w.do("GET", "/api/servers/"+w.eu1, nil, nil, w.admin).Body, &d)
	if strings.Join(d.Tags, ",") != "eu,zz" {
		t.Fatalf("tags are stored sorted and deduplicated: %v", d.Tags)
	}
	w.mod = w.loginAs("mod", "a-long-enough-pass")
	// the principal without servers.tags cannot reorder (field present), and a reorder by the admin ends nobody's session
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"tags": []string{"zz", "eu"}}, nil, w.ia); r.Code != 403 {
		t.Errorf("reorder by a scoped admin: %d", r.Code)
	}
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"tags": []string{"zz", "eu"}}, nil, w.admin); r.Code != 200 {
		t.Fatalf("reorder by the admin: %d", r.Code)
	}
	if r := w.do("GET", "/api/auth/me", nil, nil, w.mod); r.Code != 200 {
		t.Errorf("a reorder of the tags ended the moderator's session: %d", r.Code)
	}
	// a real change still does
	w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"tags": []string{"zz", "eu", "new"}}, nil, w.admin)
	if r := w.do("GET", "/api/auth/me", nil, nil, w.mod); r.Code != 401 {
		t.Errorf("a changed tag set must end tag-scoped sessions: %d", r.Code)
	}
}

// M4: the id of a deleted server is never given to a new one.
func TestM4DeletedServerIdIsNotReused(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.rbac.PutRole(rbac.Role{ID: "one", Name: "One", Perms: []rbac.Perm{rbac.ServersView, rbac.BansView, rbac.HistoryView}})
	c := w.newUser("oneserver", "one", rbac.Scope{Kind: rbac.ScopeServers, Servers: []string{w.us1}})
	if r := w.do("GET", "/api/servers/"+w.us1, nil, nil, c); r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
	if r := w.do("DELETE", "/api/servers/"+w.us1, nil, nil, w.admin); r.Code != 204 {
		t.Fatalf("%d", r.Code)
	}
	again := w.addNamed(w.admin, "US One", []string{"us"})
	if again == w.us1 {
		t.Fatalf("the new server got the id of the deleted one: %s", again)
	}
	if r := w.do("GET", "/api/servers/"+again, nil, nil, c); r.Code != 404 {
		t.Errorf("a binding of the deleted server reaches the new one: %d", r.Code)
	}
	var l []instance.Summary
	json.Unmarshal(w.do("GET", "/api/servers", nil, nil, c).Body, &l)
	if len(l) != 0 {
		t.Errorf("list of the old binding: %+v", l)
	}
	w.do("DELETE", "/api/servers/"+again, nil, nil, w.admin)
	third := w.addNamed(w.admin, "US One", []string{"us"})
	if third == again || third == w.us1 {
		t.Errorf("third id %s", third)
	}
}

// M12: a name that collides with a server the caller cannot see is not confirmed.
func TestM12NameCollisionWithAnInvisibleServer(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"name": "US One"}, nil, w.ia)
	r2 := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"name": "Some Free Name"}, nil, w.ia)
	if r.Code != 400 || r2.Code != 200 {
		t.Errorf("collision with an invisible server: %d %s (free name: %d)", r.Code, r.Body, r2.Code)
	}
	// a visible server still reports the collision
	if r := w.do("PATCH", "/api/servers/"+w.eu1, map[string]any{"name": "EU Two"}, nil, w.admin); r.Code != 409 {
		t.Errorf("collision with a visible server: %d %s", r.Code, r.Body)
	}
}
