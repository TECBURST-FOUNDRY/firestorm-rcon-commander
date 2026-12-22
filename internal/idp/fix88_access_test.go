// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package idp

import (
	"context"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp/idptest"
)

// held says the person still holds the groups they had and the provider has not been told "refused".
func (e *env) held(userID string, want int) bool {
	return len(e.svc.Groups(userID)) == want && len(e.lostLog()) == 0
}

// Item 4: the provider rotates the refresh token at the token request; one failed member request after that must not
// lose the new token, or the next try is refused and the person is thrown out although the provider is fine.
func TestDiscordRotatedTokenSurvivesOneFailedMemberRequest(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := idptest.NewDiscord(t)
	e.addDiscord(d)
	const user = "111111111111"
	d.Members[user] = true
	id, err := e.loginDiscord(d, user)
	if err != nil {
		t.Fatal(err)
	}
	u := e.link(DiscordID, id)
	d.MemberStatus = 500
	e.advance(61 * time.Minute)
	e.svc.Sweep(context.Background())
	if !e.held(u.ID, 1) {
		t.Fatalf("the outage: groups %v, lost %v", e.svc.Groups(u.ID), e.lostLog())
	}
	d.MemberStatus = 0
	e.advance(RetryEvery + time.Second)
	e.svc.Sweep(context.Background())
	if !e.held(u.ID, 1) || e.svc.Refused(u.ID) {
		t.Fatalf("the provider is fine again but the person lost the login: groups %v, lost %v", e.svc.Groups(u.ID), e.lostLog())
	}
}

// Item 4, the userinfo path of OIDC: the refresh answers without an ID token, the userinfo request fails once.
func TestOIDCRotatedTokenSurvivesOneFailedUserinfoRequest(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	f.Groups["s"] = []string{"mods"}
	e.addOIDC(f)
	id, _ := e.loginOIDC(f, "s")
	u := e.link("keycloak", id)
	f.NoIDToken, f.UserinfoStatus = true, 500
	e.advance(61 * time.Minute)
	e.svc.Sweep(context.Background())
	if !e.held(u.ID, 1) {
		t.Fatalf("the outage: groups %v, lost %v", e.svc.Groups(u.ID), e.lostLog())
	}
	f.UserinfoStatus = 0
	e.advance(RetryEvery + time.Second)
	e.svc.Sweep(context.Background())
	if !e.held(u.ID, 1) || e.svc.Refused(u.ID) {
		t.Fatalf("the provider is fine again but the person lost the login: groups %v, lost %v", e.svc.Groups(u.ID), e.lostLog())
	}
}

// Item 4: signing keys that cannot be fetched are an outage of the provider, not a different person.
func TestFailedFetchOfTheSigningKeysIsNotARefusal(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	f.Groups["s"] = []string{"mods"}
	e.addOIDC(f)
	id, _ := e.loginOIDC(f, "s")
	u := e.link("keycloak", id)
	f.JWKSStatus = 500
	e.advance(61 * time.Minute) // the discovery and its key cache are fetched anew
	e.svc.Sweep(context.Background())
	if !e.held(u.ID, 1) || e.svc.Refused(u.ID) {
		t.Fatalf("a key fetch that failed ended the access: groups %v, lost %v", e.svc.Groups(u.ID), e.lostLog())
	}
	f.JWKSStatus = 0
	e.advance(RetryEvery + time.Second)
	e.svc.Sweep(context.Background())
	if !e.held(u.ID, 1) || e.svc.Refused(u.ID) {
		t.Fatalf("after the outage: groups %v, lost %v", e.svc.Groups(u.ID), e.lostLog())
	}
}

// Item 4: groups that come only from userinfo are not replaced by "none" when that request fails.
func TestFailedUserinfoDoesNotEmptyTheGroups(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	f.Groups["s"] = []string{"mods"}
	f.NoGroupsInIDToken = true
	e.addOIDC(f)
	id, err := e.loginOIDC(f, "s")
	if err != nil || len(id.Groups) != 1 {
		t.Fatalf("setup: %+v %v", id, err)
	}
	u := e.link("keycloak", id)
	f.UserinfoStatus = 500
	e.advance(61 * time.Minute)
	e.svc.Sweep(context.Background())
	if !e.held(u.ID, 1) {
		t.Fatalf("a failed userinfo request emptied the groups: %v, lost %v", e.svc.Groups(u.ID), e.lostLog())
	}
}
