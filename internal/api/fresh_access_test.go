// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// Issue #91 (login 1): every handler that creates accounts or access asks for a fresh check, so a stolen or
// unattended session is not enough to plant a permanent administrator.
func TestAccessChangesNeedAFreshCheck(t *testing.T) {
	t.Parallel()
	e := setup(t)
	clock := e.skewClock()
	admin := e.login()
	_ = e.newUser("bob", rbac.RoleViewer, rbac.AllScope)
	bob := e.userIDByName("bob")
	clock.add(auth.FreshTTL + time.Minute)
	routes := []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/users", map[string]any{"username": "mallory"}},
		{"POST", "/api/users/" + bob + "/invite", nil},
		{"POST", "/api/users/" + bob + "/bindings", map[string]any{"roleId": rbac.RoleViewer, "scope": map[string]any{"kind": "all"}}},
		{"DELETE", "/api/users/" + bob + "/two-factor", nil},
		{"POST", "/api/roles", map[string]any{"name": "X", "permissions": []string{"servers.view"}}},
		{"PATCH", "/api/roles/" + rbac.RoleViewer, map[string]any{"requireTwoFactor": false}},
		{"DELETE", "/api/roles/" + rbac.RoleViewer, nil},
		{"POST", "/api/providers", map[string]any{"kind": "oidc", "name": "P"}},
		{"PATCH", "/api/providers/nope", map[string]any{"enabled": true}},
		{"DELETE", "/api/providers/nope", nil},
		{"PUT", "/api/auth/local-login", map[string]any{"enabled": false}},
		{"POST", "/api/group-bindings", map[string]any{"subject": "group:kc:x", "roleId": rbac.RoleViewer, "scope": map[string]any{"kind": "all"}}},
		{"PUT", "/api/config", map[string]any{"content": "version: 1\n"}},
		{"POST", "/api/config/host-mode", map[string]any{}},
	}
	for _, rt := range routes {
		r := e.do(rt.method, rt.path, rt.body, nil, admin)
		if r.Code != 428 || errCode(r.Body) != "reauth_required" {
			t.Errorf("%s %s with a stale session: %d %s, want 428 reauth_required", rt.method, rt.path, r.Code, r.Body)
		}
	}
	// the account has no second factor: its password makes the session fresh again, and the action goes through
	e.reauthPassword(admin, e.pw)
	e.expect(e.do("POST", "/api/users", map[string]any{"username": "carol"}, nil, admin), 201, "")
}

// A provider account comes back to the admin page it left for the check, never to an address of somebody else.
func TestReauthReturnsToAdminPages(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"/users", "/users/u_1-A", "/roles/new", "/providers", "/groups", "/config", "/tokens"} {
		if got := reauthReturn(ok); got != ok {
			t.Errorf("%s returns to %s", ok, got)
		}
	}
	for _, bad := range []string{"//evil.example", "/users//evil.example", "/users/../x", "/users/a/b", "/users?x=1", "/users/a\n", "https://evil.example/users", "/providers/x", ""} {
		if got := reauthReturn(bad); got != "/account/security" {
			t.Errorf("%q returns to %s", bad, got)
		}
	}
}
