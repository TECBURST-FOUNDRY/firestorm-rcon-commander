// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package idp

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"log"
	"net/netip"
	"sort"
	"time"

	"golang.org/x/oauth2"
)

// Flow errors; the callback maps each to a fixed code for the login page.
var (
	ErrFlow       = errors.New("idp: unknown or expired login")    // state, cookie, replay
	ErrExchange   = errors.New("idp: the code was refused")        // code exchange failed
	ErrToken      = errors.New("idp: the ID token is not valid")   // issuer, audience, expiry, signature, nonce
	ErrProvider   = errors.New("idp: the provider did not answer") // transient
	ErrRevoked    = errors.New("idp: the provider no longer accepts this login")
	ErrNotInGuild = errors.New("idp: not a member of the guild")
	ErrDomain     = errors.New("idp: e-mail domain not allowed")
	ErrDisabled   = errors.New("idp: provider disabled")
	ErrBusy       = errors.New("idp: too many pending logins")
)

// Flow limits.
const (
	FlowTTL  = 10 * time.Minute
	maxFlows = 4096
	// maxFlowsPerClient bounds the pending logins one client may hold: it can only push out its own.
	maxFlowsPerClient = 20
	// CookieName holds the random id of the pending flow (the browser the
	// login started in); state, nonce and PKCE verifier stay on the server.
	CookieName = "panel_oauth"
	// HostCookieName is the name over https: the __Host- prefix makes the browser refuse a cookie of that name
	// set by a sibling subdomain or over http (login CSRF into the attacker's account).
	HostCookieName = "__Host-" + CookieName
)

// Flow is one pending login.
type Flow struct {
	ID        string
	Provider  string
	State     string
	Nonce     string
	Verifier  string
	TestActor string // set: a test login of this admin, no session is made
	Client    string // who started it (the limit of pending flows is per client)
	// ReauthSID and ReauthUser: set, the flow is a login again of a signed-in provider account (a fresh check for its
	// session SID), no new session is made and no account may be switched. ReturnTo is the local page it goes back to.
	ReauthSID, ReauthUser, ReturnTo string
	Created                         time.Time
}

// Identity is what a provider tells about the person who logged in. Groups
// are binding subjects (group:... or discord:...).
type Identity struct {
	Subject       string
	Name          string
	Email         string
	EmailVerified bool
	// EmailVerifiedSent says the provider sent an email_verified claim at all (Entra does not).
	EmailVerifiedSent bool
	// HostedDomain is Google's hd claim: the Workspace domain of the account.
	HostedDomain string
	Groups       []string
	Refresh      string
}

func randToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Start begins a login at a provider and returns the URL to send the browser
// to and the flow (its ID goes into the cookie). testActor, when set, makes it
// a test login. client says who asks (the pending flows are bounded per
// client). It refuses when the public URL is not set.
func (s *Service) Start(providerID, testActor, client string) (string, Flow, error) {
	return s.start(providerID, testActor, client, Flow{})
}

// StartReauth starts the provider login again for a signed-in account (a reauth of session sid of user): the
// provider is asked to authenticate anew (prompt=login, max_age=0 for OIDC; the consent screen for Discord).
func (s *Service) StartReauth(providerID, client, sid, userID, returnTo string) (string, Flow, error) {
	return s.start(providerID, "", client, Flow{ReauthSID: sid, ReauthUser: userID, ReturnTo: returnTo})
}

func (s *Service) start(providerID, testActor, client string, extra Flow) (string, Flow, error) {
	p, ok := s.Get(providerID)
	if !ok || (!p.Enabled && testActor == "") {
		return "", Flow{}, ErrDisabled
	}
	if s.PublicURL == "" {
		return "", Flow{}, ErrNoPublicURL
	}
	f := Flow{ID: randToken(24), Provider: p.ID, State: randToken(24), Nonce: randToken(24), Verifier: oauth2.GenerateVerifier(), TestActor: testActor, Client: client, Created: s.Now(),
		ReauthSID: extra.ReauthSID, ReauthUser: extra.ReauthUser, ReturnTo: extra.ReturnTo}
	var u string
	var err error
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	switch p.Kind {
	case KindOIDC:
		u, err = s.oidcAuthURL(ctx, p, f)
	case KindDiscord:
		u, err = s.discordAuthURL(p, f)
	}
	if err != nil {
		return "", Flow{}, err
	}
	s.fmu.Lock()
	defer s.fmu.Unlock()
	if err := s.sweepFlows(client); err != nil {
		return "", Flow{}, err
	}
	s.flows[f.ID] = f
	return u, f, nil
}

// sweepFlows drops expired flows, then makes room for a flow of this client: a client at its share (counted for
// the client itself and for its IPv6 /56) replaces only its own oldest. It never deletes another client's live
// flow: a table full of live flows refuses a client that has not reached its share (ErrBusy, the caller answers
// "throttled"), as ceremonies.putFor does. Caller holds fmu.
func (s *Service) sweepFlows(client string) error {
	now := s.Now()
	var mine, group []Flow
	grp := flowGroup(client)
	for id, f := range s.flows {
		switch {
		case now.Sub(f.Created) > FlowTTL:
			delete(s.flows, id)
		case client != "" && f.Client == client:
			mine = append(mine, f)
			group = append(group, f)
		case client != "" && flowGroup(f.Client) == grp:
			group = append(group, f)
		}
	}
	dropOldest := func(fl []Flow) {
		if len(fl) >= maxFlowsPerClient {
			sort.Slice(fl, func(a, b int) bool { return fl[a].Created.Before(fl[b].Created) })
			for _, f := range fl[:len(fl)-maxFlowsPerClient+1] {
				delete(s.flows, f.ID)
			}
		}
	}
	dropOldest(mine)
	// the /56 share: one person holds many /64s; the oldest of the group goes, never a flow of another group
	if live := s.liveOf(group); len(live) >= maxFlowsPerClient {
		dropOldest(live)
	}
	if len(s.flows) >= maxFlows {
		return ErrBusy
	}
	return nil
}

// liveOf keeps the flows of fl that are still in the table.
func (s *Service) liveOf(fl []Flow) []Flow {
	out := fl[:0:0]
	for _, f := range fl {
		if _, ok := s.flows[f.ID]; ok {
			out = append(out, f)
		}
	}
	return out
}

// flowGroup is the key flows are also counted by: an IPv6 client (a /64 prefix, see auth.ClientKey) by its /56,
// anything else by itself.
func flowGroup(client string) string {
	p, err := netip.ParsePrefix(client)
	if err != nil || !p.Addr().Is6() || p.Addr().Is4In6() {
		return client
	}
	if g, err := p.Addr().Prefix(56); err == nil {
		return g.String()
	}
	return client
}

// Take consumes the pending flow of a callback: the cookie's flow id must be
// known and fresh, and the state of the request must match. The flow is
// removed before anything else is checked, so a replay of the same callback
// (or a second try with another state) finds nothing.
func (s *Service) Take(flowID, state string) (Flow, error) {
	s.fmu.Lock()
	f, ok := s.flows[flowID]
	delete(s.flows, flowID)
	s.fmu.Unlock()
	if !ok || s.Now().Sub(f.Created) > FlowTTL || subtle.ConstantTimeCompare([]byte(f.State), []byte(state)) != 1 {
		return Flow{}, ErrFlow
	}
	return f, nil
}

// Complete exchanges the code and checks what comes back. For an OIDC provider
// the ID token is verified (signature, issuer, audience, expiry, then the
// nonce); a Discord login needs the guild membership. The e-mail domain list
// is enforced here; the identity is returned with ErrDomain so a test login can
// still show it.
// iss is the iss parameter of the authorization response (RFC 9207): when present it must be the configured
// issuer, and a provider whose discovery document says it sends one must have sent it.
func (s *Service) Complete(ctx context.Context, f Flow, code, iss string) (Identity, error) {
	p, ok := s.Get(f.Provider)
	if !ok || (!p.Enabled && f.TestActor == "") {
		return Identity{}, ErrDisabled
	}
	if code == "" {
		return Identity{}, ErrExchange
	}
	ctx = s.withClient(ctx, p)
	var id Identity
	var err error
	switch p.Kind {
	case KindOIDC:
		id, err = s.oidcComplete(ctx, p, f, code, iss)
	case KindDiscord:
		id, err = s.discordComplete(ctx, p, f, code)
	default:
		err = ErrDisabled
	}
	if err != nil && !errors.Is(err, ErrDomain) {
		log.Printf("idp: login at %s failed: %s", p.ID, codeOf(err))
	}
	return id, err
}

func (s *Service) withClient(ctx context.Context, p Provider) context.Context {
	return context.WithValue(ctx, oauth2.HTTPClient, s.httpClient(s.anchorOf(p)))
}

// codeOf is the only thing about a failed provider call that is logged or
// shown: never the error text (an exchange error holds the response body).
func codeOf(err error) string {
	switch {
	case errors.Is(err, ErrFlow):
		return "flow"
	case errors.Is(err, ErrExchange):
		return "exchange"
	case errors.Is(err, ErrToken):
		return "token"
	case errors.Is(err, ErrProvider):
		return "provider"
	case errors.Is(err, ErrRevoked):
		return "revoked"
	case errors.Is(err, ErrNotInGuild):
		return "not_in_guild"
	case errors.Is(err, ErrDomain):
		return "domain"
	case errors.Is(err, ErrDisabled):
		return "disabled"
	case errors.Is(err, ErrBusy):
		return "throttled"
	}
	return "error"
}

// Code is the stable code of a flow error for the login page and the audit log.
func Code(err error) string { return codeOf(err) }

// exchangeErr classifies an oauth2 error without keeping its text.
func exchangeErr(err error) error {
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		if re.ErrorCode == "invalid_grant" {
			return ErrRevoked
		}
		if re.Response != nil && re.Response.StatusCode >= 500 {
			return ErrProvider
		}
		return ErrExchange
	}
	return ErrProvider // network, timeout
}

// FlowCookieName is the name of the flow cookie: __Host- prefixed when the panel is served over https.
func FlowCookieName(secure bool) string {
	if secure {
		return HostCookieName
	}
	return CookieName
}
