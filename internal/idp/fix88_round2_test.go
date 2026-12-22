// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package idp

import (
	"context"
	"testing"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp/idptest"
)

// storedRefresh is the refresh token of the identity as it is stored right now.
func (e *env) storedRefresh(userID string) string {
	e.t.Helper()
	var sealed string
	if err := e.svc.db.DB.QueryRow(`SELECT refresh_enc FROM identities WHERE user_id=?`, userID).Scan(&sealed); err != nil {
		e.t.Fatal(err)
	}
	tok, err := e.svc.box.Open(sealed, refreshAAD(userID))
	if err != nil {
		e.t.Fatal(err)
	}
	return tok
}

// Round 2, point 9: the rotated refresh token is stored as soon as the token request has answered, not when the
// refresh is over: while the member request is still running (or the commander ends), the provider's spent token must
// not be the one on disk.
func TestDiscordRotatedTokenIsStoredBeforeTheMemberRequest(t *testing.T) {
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
	storedAtTheRequest := false
	d.OnMember = func() { storedAtTheRequest = d.RefreshValid(e.storedRefresh(u.ID)) }
	e.advance(61 * time.Minute)
	e.svc.Sweep(context.Background())
	if !storedAtTheRequest {
		t.Fatal("while the member request ran, the stored refresh token was the spent one")
	}
}

// Round 2, point 9: the same for the userinfo request of OIDC.
func TestOIDCRotatedTokenIsStoredBeforeTheUserinfoRequest(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := idptest.NewOIDC(t)
	f.Groups["s"] = []string{"mods"}
	e.addOIDC(f)
	id, _ := e.loginOIDC(f, "s")
	u := e.link("keycloak", id)
	f.NoIDToken = true
	storedAtTheRequest := false
	f.OnUserinfo = func() { storedAtTheRequest = f.RefreshValid(e.storedRefresh(u.ID)) }
	e.advance(61 * time.Minute)
	e.svc.Sweep(context.Background())
	if !storedAtTheRequest {
		t.Fatal("while the userinfo request ran, the stored refresh token was the spent one")
	}
}

// Round 2, point 10: a person who left the guild keeps the rotated refresh token (the old one is spent), so that
// rejoining is noticed at the next try.
func TestRotatedTokenIsKeptWhenThePersonLeftTheGuild(t *testing.T) {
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
	d.Members[user] = false
	e.advance(61 * time.Minute)
	e.svc.Sweep(context.Background())
	if !e.svc.Refused(u.ID) {
		t.Fatalf("a person who left the guild still counts: lost %v", e.lostLog())
	}
	if !d.RefreshValid(e.storedRefresh(u.ID)) {
		t.Fatal("the stored refresh token is the spent one: rejoining would never be noticed")
	}
	d.Members[user] = true
	e.advance(RefreshEvery + time.Second)
	e.svc.Sweep(context.Background())
	if e.svc.Refused(u.ID) || len(e.svc.Groups(u.ID)) != 1 {
		t.Fatalf("the person rejoined and is not back: refused %v, groups %v", e.svc.Refused(u.ID), e.svc.Groups(u.ID))
	}
}
