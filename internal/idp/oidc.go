// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package idp

import (
	"context"
	"crypto/subtle"
	"errors"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/textsafe"
)

// oidcState is the discovery result of a provider, cached for a while.
type oidcState struct {
	provider  *oidc.Provider
	verifier  *oidc.IDTokenVerifier
	endpoint  oauth2.Endpoint
	offline   bool // scopes_supported lists offline_access
	issParam  bool // the provider sends iss in the authorization response (RFC 9207)
	issuer    string
	clientID  string
	fetchedAt time.Time
}

const discoveryTTL = 10 * time.Minute

func (s *Service) forgetDiscovery(id string) {
	s.dmu.Lock()
	delete(s.disc, id)
	s.dmu.Unlock()
}

func (s *Service) discover(ctx context.Context, p Provider) (*oidcState, error) {
	s.dmu.Lock()
	st := s.disc[p.ID]
	s.dmu.Unlock()
	if st != nil && s.Now().Sub(st.fetchedAt) < discoveryTTL && st.issuer == p.Config.Issuer && st.clientID == p.Config.ClientID {
		return st, nil
	}
	ctx = oidc.ClientContext(s.withClient(ctx, p), s.httpClient(s.anchorOf(p)))
	prov, err := oidc.NewProvider(ctx, p.Config.Issuer) // checks that the document names this issuer
	if err != nil {
		return nil, ErrProvider
	}
	var meta struct {
		Scopes   []string `json:"scopes_supported"`
		IssParam bool     `json:"authorization_response_iss_parameter_supported"`
	}
	_ = prov.Claims(&meta) // optional fields; NewProvider has read the document
	st = &oidcState{provider: prov, endpoint: prov.Endpoint(), issuer: p.Config.Issuer, clientID: p.Config.ClientID, fetchedAt: s.Now(),
		verifier: prov.Verifier(&oidc.Config{ClientID: p.Config.ClientID})} // issuer, audience, expiry, signature
	st.issParam = meta.IssParam
	for _, sc := range meta.Scopes {
		st.offline = st.offline || sc == "offline_access"
	}
	s.dmu.Lock()
	s.disc[p.ID] = st
	s.dmu.Unlock()
	return st, nil
}

func (s *Service) oidcConfig(p Provider, st *oidcState) (*oauth2.Config, error) {
	secret, err := s.secret(p.ID)
	if err != nil {
		return nil, ErrProvider
	}
	scopes := append([]string(nil), p.Config.Scopes...)
	if st.offline && !contains(scopes, "offline_access") {
		scopes = append(scopes, "offline_access")
	}
	return &oauth2.Config{ClientID: p.Config.ClientID, ClientSecret: secret, Endpoint: st.endpoint, RedirectURL: s.RedirectURI(p.ID), Scopes: scopes}, nil
}

func contains(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

func isGoogle(issuer string) bool { return issuer == "https://accounts.google.com" }

func (s *Service) oidcAuthURL(ctx context.Context, p Provider, f Flow) (string, error) {
	st, err := s.discover(ctx, p)
	if err != nil {
		return "", err
	}
	cfg, err := s.oidcConfig(p, st)
	if err != nil {
		return "", err
	}
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(f.Verifier), oidc.Nonce(f.Nonce)}
	if isGoogle(p.Config.Issuer) { // Google gives a refresh token only to offline access with consent
		opts = append(opts, oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent"))
	}
	if f.ReauthSID != "" { // a reauth must not be answered from the provider's own session
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "login"), oauth2.SetAuthURLParam("max_age", "0"))
	}
	return cfg.AuthCodeURL(f.State, opts...), nil
}

func (s *Service) oidcComplete(ctx context.Context, p Provider, f Flow, code, iss string) (Identity, error) {
	st, err := s.discover(ctx, p)
	if err != nil {
		return Identity{}, err
	}
	// RFC 9207 section 2.4: when the response carries iss (advertised or not) it must be the configured issuer; a mismatch is a response meant for another provider
	if (st.issParam || iss != "") && subtle.ConstantTimeCompare([]byte(iss), []byte(p.Config.Issuer)) != 1 {
		return Identity{}, ErrToken
	}
	cfg, err := s.oidcConfig(p, st)
	if err != nil {
		return Identity{}, err
	}
	ctx = oidc.ClientContext(ctx, s.httpClient(s.anchorOf(p)))
	tok, err := cfg.Exchange(ctx, code, oauth2.VerifierOption(f.Verifier))
	if err != nil {
		if e := exchangeErr(err); !errors.Is(e, ErrRevoked) {
			return Identity{}, e
		}
		return Identity{}, ErrExchange
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return Identity{}, ErrToken
	}
	id, err := s.verifyIDToken(ctx, p, st, tok, raw, false)
	if err != nil {
		return Identity{}, err
	}
	// the nonce is not checked by Verify: ours, bound to this browser's flow
	if subtle.ConstantTimeCompare([]byte(id.nonce), []byte(f.Nonce)) != 1 || f.Nonce == "" {
		return Identity{}, ErrToken
	}
	// a reauth is a new sign-in at the provider: max_age=0 asks for it, but the request passes through the browser and
	// a provider may ignore it, so the token must say when the person signed in (OIDC Core 3.1.2.1), not before the flow
	if f.ReauthSID != "" && (id.authTime.IsZero() || id.authTime.Before(f.Created.Add(-reauthSkew))) {
		return Identity{}, ErrToken
	}
	out := id.Identity
	out.Refresh = tok.RefreshToken
	if len(p.Config.EmailDomains) > 0 && !emailAllowed(out, p.Config.EmailDomains, p.Config.Issuer) {
		return out, ErrDomain
	}
	return out, nil
}

// reauthSkew is the clock difference allowed between the provider and this server when auth_time is compared with the
// start of a reauth flow.
const reauthSkew = 60 * time.Second

type verified struct {
	Identity
	nonce    string
	authTime time.Time // the auth_time claim (zero: none)
}

// keysUnavailable says whether a failed Verify could not fetch the provider's signing keys (an outage of the
// provider, not a bad token). go-oidc has no error value for it: its message starts with "fetching keys" (the key
// set's own wording, never the token's), and a test fails when the wording changes.
func keysUnavailable(err error) bool {
	return err != nil && strings.Contains(err.Error(), "fetching keys")
}

// verifyIDToken checks the token and reads the identity from its claims; the
// group claim falls back to the userinfo endpoint when the token lacks it. A
// signing key set that cannot be fetched is ErrProvider, not ErrToken. strict
// (the hourly refresh) also makes a failed userinfo request ErrProvider: the
// groups would otherwise be replaced by "none".
func (s *Service) verifyIDToken(ctx context.Context, p Provider, st *oidcState, tok *oauth2.Token, raw string, strict bool) (verified, error) {
	idt, err := st.verifier.Verify(ctx, raw)
	if keysUnavailable(err) {
		return verified{}, ErrProvider
	}
	if err != nil || idt.Subject == "" {
		return verified{}, ErrToken
	}
	var claims map[string]any
	if err := idt.Claims(&claims); err != nil {
		return verified{}, ErrToken
	}
	// go-oidc does not look at azp: with several audiences the token must have been issued to this client
	if len(idt.Audience) > 1 {
		if azp, _ := claims["azp"].(string); azp != p.Config.ClientID {
			return verified{}, ErrToken
		}
	}
	v := verified{nonce: idt.Nonce}
	if at, ok := claims["auth_time"].(float64); ok && at > 0 {
		v.authTime = time.Unix(int64(at), 0)
	}
	v.Subject = idt.Subject
	v.Name = pickName(claims)
	v.Email, _ = claims["email"].(string)
	v.EmailVerified, v.EmailVerifiedSent = claimBool(claims, "email_verified")
	v.HostedDomain, _ = claims["hd"].(string)
	groups, found := claimGroups(claims, p.Config.GroupClaim)
	if !found && tok != nil && tok.AccessToken != "" {
		ui, err := st.provider.UserInfo(ctx, oauth2.StaticTokenSource(tok))
		if err != nil && strict && st.provider.UserInfoEndpoint() != "" {
			return verified{}, ErrProvider
		}
		if err == nil && ui.Subject == idt.Subject {
			var uc map[string]any
			if ui.Claims(&uc) == nil {
				groups, _ = claimGroups(uc, p.Config.GroupClaim)
				if v.Email == "" {
					v.Email, _ = uc["email"].(string)
					v.EmailVerified, v.EmailVerifiedSent = claimBool(uc, "email_verified")
				}
			}
		}
	}
	for _, g := range groups {
		v.Groups = append(v.Groups, rbac.GroupSubject(p.ID, g))
	}
	return v, nil
}

func pickName(c map[string]any) string {
	for _, k := range []string{"name", "preferred_username", "email"} {
		if s, _ := c[k].(string); strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// maxGroups bounds what one login can store.
const maxGroups = 500

// claimGroups reads the group claim: a list of strings, or one string. The
// name may be a dotted path into nested objects (Keycloak's realm_access.roles)
// when no claim has the dotted name itself. Names that cannot be part of a
// subject are dropped. found says whether the claim was there at all.
func claimGroups(claims map[string]any, name string) (groups []string, found bool) {
	var v any
	if x, ok := claims[name]; ok {
		v, found = x, true
	} else if strings.Contains(name, ".") {
		cur := any(claims)
		for _, part := range strings.Split(name, ".") {
			m, ok := cur.(map[string]any)
			if !ok {
				cur = nil
				break
			}
			cur = m[part]
		}
		if cur != nil {
			v, found = cur, true
		}
	}
	seen := map[string]bool{}
	add := func(g string) {
		g = strings.TrimSpace(g)
		if rbac.ValidGroupName(g) && !seen[g] && len(groups) < maxGroups {
			seen[g] = true
			groups = append(groups, g)
		}
	}
	switch x := v.(type) {
	case string:
		add(x)
	case []any:
		for _, e := range x {
			if g, ok := e.(string); ok {
				add(g)
			}
		}
	}
	return groups, found
}

// claimBool reads a boolean claim and says whether it was sent. A JSON boolean and the text "true" or "false" (some
// providers send the claim as a string) count as themselves; any other value that is present counts as sent and
// false (not verified), never as "not sent".
func claimBool(c map[string]any, name string) (value, sent bool) {
	raw, ok := c[name]
	if !ok {
		return false, false
	}
	switch v := raw.(type) {
	case bool:
		return v, true
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "true"), true
	}
	return false, true
}

// emailAllowed applies the e-mail domain list: the address must be verified where the provider says anything
// about that (Entra sends no email_verified: use a single-tenant issuer there), and its domain must be listed. For
// Google the Workspace domain (hd) must be listed instead: a consumer account can carry a verified company address.
func emailAllowed(id Identity, domains []string, issuer string) bool {
	if id.EmailVerifiedSent && !id.EmailVerified {
		return false
	}
	if isGoogle(issuer) {
		return contains(domains, strings.ToLower(strings.TrimSpace(id.HostedDomain)))
	}
	at := strings.LastIndex(id.Email, "@")
	if at < 1 || strings.Contains(id.Email[:at], "@") {
		return false
	}
	return contains(domains, strings.ToLower(id.Email[at+1:]))
}

// DisplayName is a provider-supplied name made safe for display: control and
// format characters dropped, cut to MaxDisplay characters.
func DisplayName(n string) string {
	var b strings.Builder
	cnt := 0
	for _, r := range strings.TrimSpace(n) {
		if cnt >= 64 {
			break
		}
		if textsafe.Plain(string(r)) {
			b.WriteRune(r)
			cnt++
		}
	}
	return strings.TrimSpace(b.String())
}

// refreshOIDC reads the groups again with the refresh token. The subject must
// be the linked one. keep is called with the rotated refresh token as soon as the token request has answered.
func (s *Service) refreshOIDC(ctx context.Context, p Provider, subject, refresh string, keep func(rotated string)) (Identity, error) {
	st, err := s.discover(ctx, p)
	if err != nil {
		return Identity{}, err
	}
	cfg, err := s.oidcConfig(p, st)
	if err != nil {
		return Identity{}, err
	}
	ctx = oidc.ClientContext(ctx, s.httpClient(s.anchorOf(p)))
	tok, err := cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: refresh, Expiry: time.Unix(1, 0)}).Token()
	if err != nil {
		return Identity{}, exchangeErr(err)
	}
	// the provider may have rotated the refresh token: the old one is spent now, whatever fails from here on
	keep(tok.RefreshToken)
	rotated := Identity{Refresh: tok.RefreshToken}
	out := Identity{Subject: subject, Refresh: tok.RefreshToken}
	if raw, _ := tok.Extra("id_token").(string); raw != "" {
		v, err := s.verifyIDToken(ctx, p, st, tok, raw, true)
		if errors.Is(err, ErrProvider) {
			return rotated, ErrProvider
		}
		if err != nil || v.Subject != subject {
			return rotated, ErrRevoked // a different person: nothing of the old identity counts
		}
		out = v.Identity
		out.Refresh = tok.RefreshToken
		return out, nil
	}
	// no ID token on refresh: userinfo with the new access token
	ui, err := st.provider.UserInfo(ctx, oauth2.StaticTokenSource(tok))
	if err != nil {
		return rotated, ErrProvider
	}
	if ui.Subject != subject {
		return rotated, ErrRevoked
	}
	var uc map[string]any
	if ui.Claims(&uc) != nil {
		return rotated, ErrProvider
	}
	gs, _ := claimGroups(uc, p.Config.GroupClaim)
	for _, g := range gs {
		out.Groups = append(out.Groups, rbac.GroupSubject(p.ID, g))
	}
	return out, nil
}
