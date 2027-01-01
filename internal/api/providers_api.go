// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"errors"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/config"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// Limits of the provider login: flows a client may start and first logins
// (new accounts) a client may cause within the guess window, and how many
// accounts may wait for access at once. Waiting accounts are made by anyone
// who can log in at the provider, so they are bounded like any other data an
// outsider can make.
const (
	providerStartMax   = 60
	providerNewMax     = 10
	maxWaitingAccounts = 200
	// waitingMaxAge: a provider account that never got any access is removed after this long (an outsider could
	// otherwise keep the table of waiting accounts full for good).
	waitingMaxAge = 30 * 24 * time.Hour
	purgeEvery    = time.Hour
)

// loginErrors are the codes the login page may show (login.err_<code>); the
// callback never puts provider text into a redirect.
func loginErrCode(err error) string {
	switch {
	case errors.Is(err, idp.ErrFlow):
		return "state"
	case errors.Is(err, idp.ErrNotInGuild):
		return "not_in_guild"
	case errors.Is(err, idp.ErrDomain):
		return "domain"
	case errors.Is(err, idp.ErrNoPublicURL):
		return "no_public_url"
	case errors.Is(err, idp.ErrDisabled):
		return "disabled"
	case errors.Is(err, idp.ErrBusy):
		return "throttled"
	case errors.Is(err, idp.ErrToken):
		return "token"
	case errors.Is(err, idp.ErrExchange):
		return "exchange"
	}
	return "provider"
}

// testStore keeps the result of a test login for the admin who ran it, until
// it is read or expires. A test login makes no user and no session.
type testStore struct {
	mu sync.Mutex
	m  map[string]testResult
}

type testResult struct {
	body testBody
	at   time.Time
}

const testTTL = 10 * time.Minute

func (t *testStore) put(actor string, b testBody, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = map[string]testResult{}
	}
	for k, v := range t.m {
		if now.Sub(v.at) > testTTL {
			delete(t.m, k)
		}
	}
	t.m[actor] = testResult{b, now}
}

func (t *testStore) take(actor string, now time.Time) (testBody, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	r, ok := t.m[actor]
	delete(t.m, actor)
	if !ok || now.Sub(r.at) > testTTL {
		return testBody{}, false
	}
	return r.body, true
}

// ---- public: what the login page shows ----

type loginProvider struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
}

func (s *Server) loginProviders(w http.ResponseWriter, r *http.Request) {
	out := struct {
		Local     bool            `json:"local"`
		Providers []loginProvider `json:"providers"`
		// Passkeys: signing in with a passkey alone is possible (the public URL has a host name)
		Passkeys bool `json:"passkeys"`
	}{Local: !s.d.Auth.LocalLoginOff(), Providers: []loginProvider{}, Passkeys: s.passkeysAvailable()}
	if s.d.IDP != nil {
		for _, p := range s.d.IDP.Enabled() {
			out.Providers = append(out.Providers, loginProvider{p.ID, p.Kind, p.Name})
		}
	}
	writeJSON(w, 200, out)
}

// flowSecure says whether the panel is served over https (by its public URL).
func (s *Server) flowSecure() bool {
	return s.d.IDP != nil && strings.HasPrefix(s.d.IDP.PublicURL, "https://")
}

// flowCookie is the cookie that ties a pending login to its browser. Over https it carries the __Host- prefix
// (Secure, Path=/, no Domain): a sibling subdomain cannot set it to plant a login of its own.
func (s *Server) flowCookie(r *http.Request, value string, maxAge int) *http.Cookie {
	secure := s.flowSecure()
	path := "/api/auth/"
	if secure {
		path = "/"
	}
	//nolint:gosec // G124: Secure as soon as the public address is https; Lax on purpose, see below
	return &http.Cookie{Name: idp.FlowCookieName(secure), Value: value, Path: path, HttpOnly: true,
		SameSite: http.SameSiteLaxMode, // Strict would not be sent on the way back from the provider
		MaxAge:   maxAge, Secure: secure}
}

// setupBlocksLogin refuses a provider login while the first-run setup is open: an account made now would not be
// the owner's, and the owner is the first account of the setup. It answers the redirect itself.
func (s *Server) setupBlocksLogin(w http.ResponseWriter, r *http.Request) bool {
	open, err := s.d.Auth.SetupOpenErr()
	if err != nil { // "closed" would be a guess
		loginRedirect(w, r, "provider")
		return true
	}
	if open {
		loginRedirect(w, r, "setup_open")
	}
	return open
}

func loginRedirect(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, "/login?error="+code, http.StatusFound)
}

// providerStart is a plain link: 302 to the provider with the flow cookie.
func (s *Server) providerStart(w http.ResponseWriter, r *http.Request) {
	if s.d.IDP == nil {
		loginRedirect(w, r, "disabled")
		return
	}
	if s.setupBlocksLogin(w, r) {
		return
	}
	// the flow cookie belongs to one host: start on the public address
	if pu, err := url.Parse(s.d.IDP.PublicURL); err == nil && pu.Host != "" && !strings.EqualFold(pu.Host, r.Host) {
		// a re-login (reauth) keeps its purpose: the page it returns to is one of the local pages of reauthReturn, never
		// an address from the request, and the target is always the public URL. The session cookie of that address
		// decides there whether the re-login may start (it answers "reauth" when this browser has none).
		q := url.Values{"provider": {r.URL.Query().Get("provider")}}
		if r.URL.Query().Get("reauth") != "" {
			q.Set("reauth", "1")
			q.Set("return", reauthReturn(r.URL.Query().Get("return")))
		}
		http.Redirect(w, r, s.d.IDP.PublicURL+"/api/auth/start?"+q.Encode(), http.StatusFound)
		return
	}
	client := auth.ClientKey(s.clientIP(r))
	if s.providerStarts.blocked(client, s.now()) {
		loginRedirect(w, r, "throttled")
		return
	}
	s.providerStarts.fail(client, s.now())
	if r.URL.Query().Get("reauth") != "" {
		s.providerReauthStart(w, r, client)
		return
	}
	u, fl, err := s.d.IDP.Start(r.URL.Query().Get("provider"), "", client)
	if err != nil {
		loginRedirect(w, r, loginErrCode(err))
		return
	}
	http.SetCookie(w, s.flowCookie(r, fl.ID, int(idp.FlowTTL/time.Second)))
	http.Redirect(w, r, u, http.StatusFound) //nolint:gosec // G710: the login page of the provider, from its configuration
}

// reauthReturns are the local pages a provider reauth may return to (never a URL from the request).
var reauthReturns = map[string]bool{"/account/security": true, "/tokens": true, "/password": true}

// adminReturn: the pages of accounts and access, one user's or one role's page included.
var adminReturn = regexp.MustCompile(`^/(users|roles|providers|groups|config)$|^/(users|roles)/[A-Za-z0-9_-]{1,64}$`)

func reauthReturn(v string) string {
	if reauthReturns[v] || adminReturn.MatchString(v) {
		return v
	}
	return "/account/security"
}

// providerReauthStart: the provider login again, in reauth mode, for the signed-in account of the session cookie (this
// link is a top-level navigation, so the Strict cookie comes along). The flow keeps the session's id, because the way
// back from the provider carries no session cookie. The account must be of the provider asked for.
func (s *Server) providerReauthStart(w http.ResponseWriter, r *http.Request, client string) {
	c, err := r.Cookie(CookieName)
	if err != nil {
		loginRedirect(w, r, "reauth")
		return
	}
	u, ok := s.d.Auth.UserOf(c.Value)
	sid, ok2 := s.d.Auth.SessionRef(c.Value)
	info, ok3 := s.d.Auth.SessionOf(c.Value)
	prov, _ := s.d.Auth.ProviderOf(u.ID)
	if !ok || !ok2 || !ok3 || info.Stage != auth.StageFull || prov == auth.LocalProvider || prov != r.URL.Query().Get("provider") {
		loginRedirect(w, r, "reauth")
		return
	}
	au, fl, err := s.d.IDP.StartReauth(prov, client, sid, u.ID, reauthReturn(r.URL.Query().Get("return")))
	if err != nil {
		loginRedirect(w, r, loginErrCode(err))
		return
	}
	http.SetCookie(w, s.flowCookie(r, fl.ID, int(idp.FlowTTL/time.Second)))
	http.Redirect(w, r, au, http.StatusFound) //nolint:gosec // G710: the login page of the provider, from its configuration
}

// finishReauth ends a provider reauth: the identity that logged in must be the account of the session, which then
// counts as freshly checked. Nothing else changes: no session is made or replaced, no account is created or switched,
// no group or refresh token is saved. Back to the page it came from, with the result in the query.
func (s *Server) finishReauth(w http.ResponseWriter, r *http.Request, fl idp.Flow, q url.Values) {
	back := reauthReturn(fl.ReturnTo)
	result := func(ok bool, detail string) {
		who := fl.ReauthUser
		if u, found := s.d.Auth.UserByID(fl.ReauthUser); found {
			who = u.Username
		}
		if !ok {
			s.d.Audit.Add(audit.Entry{Action: audit.LoginFailed, Target: who, Detail: "provider reauth: " + detail})
			http.Redirect(w, r, back+"?reauth=error", http.StatusFound)
			return
		}
		s.d.Audit.Add(audit.Entry{ActorID: fl.ReauthUser, Actor: who, Action: audit.ProviderLogin, Target: fl.Provider, Detail: "reauth"})
		http.Redirect(w, r, back+"?reauth=ok", http.StatusFound)
	}
	if q.Get("error") != "" {
		result(false, "denied at the provider")
		return
	}
	id, err := s.d.IDP.Complete(r.Context(), fl, q.Get("code"), q.Get("iss"))
	if err != nil {
		result(false, idp.Code(err))
		return
	}
	user, found := s.d.Auth.FindProviderUser(fl.Provider, id.Subject)
	if !found || user.ID != fl.ReauthUser {
		result(false, "another identity")
		return
	}
	if !s.d.Auth.ReauthProvider(fl.ReauthSID, user.ID) {
		result(false, "session gone")
		return
	}
	result(true, "")
}

// providerCallback is where the provider sends the browser back (a redirect
// carrying state and code in the query, which the provider put there, not a
// form), at the path of that provider. The flow is consumed first; a flow of
// another provider than the path names (the IdP mix-up) is refused like an
// unknown one. Every failure is a redirect to the login page with a fixed code.
func (s *Server) providerCallback(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, s.flowCookie(r, "", -1))
	if s.d.IDP == nil {
		loginRedirect(w, r, "disabled")
		return
	}
	q := r.URL.Query()
	c, err := r.Cookie(idp.FlowCookieName(s.flowSecure()))
	if err != nil {
		loginRedirect(w, r, "state")
		return
	}
	fl, err := s.d.IDP.Take(c.Value, q.Get("state"))
	if err != nil || fl.Provider != r.PathValue("provider") {
		loginRedirect(w, r, "state")
		return
	}
	client := auth.ClientKey(s.clientIP(r))
	if fl.ReauthSID != "" {
		s.finishReauth(w, r, fl, q)
		return
	}
	if s.setupBlocksLogin(w, r) {
		return
	}
	if fl.TestActor != "" {
		s.finishTest(w, r, fl, q.Get("code"), q.Get("iss"), q.Get("error") != "")
		return
	}
	failed := func(code, detail string) {
		s.d.Audit.Add(audit.Entry{Action: audit.LoginFailed, Target: fl.Provider, Detail: detail})
		loginRedirect(w, r, code)
	}
	if q.Get("error") != "" { // the user said no at the provider
		failed("denied", "denied at the provider")
		return
	}
	id, err := s.d.IDP.Complete(r.Context(), fl, q.Get("code"), q.Get("iss"))
	if err != nil {
		failed(loginErrCode(err), idp.Code(err))
		return
	}
	// From here on no change of providers, users or grants runs in between (the network exchange is over): a
	// provider disabled or deleted while the code was exchanged is seen here, and what follows is one step.
	s.adminMu.Lock()
	defer s.adminMu.Unlock()
	if !s.d.IDP.Usable(fl.Provider) {
		failed("disabled", "provider not usable")
		return
	}
	user, found := s.d.Auth.FindProviderUser(fl.Provider, id.Subject)
	if found && user.Disabled {
		failed("account_disabled", "account disabled")
		return
	}
	if !found {
		// a first login makes an account for whoever can log in at the provider:
		// bounded per client, and bounded in total while nobody is bound to it
		if s.providerNew.blocked(client, s.now()) {
			failed("throttled", "too many new accounts from this client")
			return
		}
		waits := s.d.RBAC.PrincipalOf(s.d.RBAC.GroupBindings(id.Groups)).NoAccess()
		if waits && s.waitingCount() >= maxWaitingAccounts {
			failed("capacity", "waiting accounts at the limit")
			return
		}
		s.providerNew.fail(client, s.now())
	}
	user, created, err := s.d.Auth.ProviderUser(fl.Provider, id.Subject, idp.DisplayName(id.Name))
	if err != nil {
		failed("provider", "account could not be made")
		return
	}
	changed, err := s.d.IDP.SaveLogin(user.ID, fl.Provider, id.Groups, id.Refresh)
	if err != nil {
		failed("provider", "identity could not be stored")
		return
	}
	if !s.d.RBAC.Principal(user.ID, user.Username).NoAccess() {
		logFailed("mark "+user.ID+" as granted", s.d.Auth.MarkGranted(user.ID))
	}
	if changed { // the groups differ from what the other sessions were built on
		logFailed("end the other sessions of "+user.ID, s.d.Auth.RevokeUsers(user.ID))
	}
	tok, ttl, err := s.d.Auth.SessionFor(user, !s.d.IDP.Refreshable(user.ID))
	if errors.Is(err, auth.ErrThrottled) {
		failed("throttled", "too many logins in a minute")
		return
	}
	if err != nil {
		failed("account_disabled", "no session")
		return
	}
	if created {
		s.d.Audit.Add(audit.Entry{ActorID: user.ID, Actor: user.Username, Action: audit.UserCreate, Target: user.Username, Detail: "first login at " + fl.Provider})
	}
	s.d.Audit.Add(audit.Entry{ActorID: user.ID, Actor: user.Username, Action: audit.ProviderLogin, Target: fl.Provider, Detail: client})
	s.setCookie(w, r, CookieName, tok, "/", int(ttl/time.Second))
	http.Redirect(w, r, "/", http.StatusFound)
}

// purgeWaiting removes provider accounts that have waited for access longer than waitingMaxAge (audit row each).
// It runs after the refresher's passes, at most once an hour.
func (s *Server) purgeWaiting() {
	s.adminMu.Lock()
	defer s.adminMu.Unlock()
	cutoff := s.now().Add(-waitingMaxAge)
	s.lastPurge = s.now()
	s.markGranted()
	// This deletes accounts: whatever cannot be read stops the run, nothing is removed on a guess.
	waiting, err := s.d.Auth.ProviderUsersCreatedBefore(cutoff) // enabled accounts that never held a grant
	if err != nil {
		log.Printf("api: waiting accounts not purged: %v", err)
		return
	}
	for _, u := range waiting {
		prov, found, err := s.d.Auth.ProviderOfErr(u.ID)
		if err != nil {
			log.Printf("api: waiting accounts not purged: %v", err)
			return
		}
		if !found || !s.d.IDP.Usable(prov) { // a pause or an outage says nothing about access
			continue
		}
		lose, err := s.d.RBAC.WouldLoseSuperAdmin(u.ID)
		if err != nil {
			log.Printf("api: waiting accounts not purged: %v", err)
			return
		}
		if !s.d.RBAC.Principal(u.ID, u.Username).NoAccess() || lose || s.d.Auth.EverGranted(u.ID) {
			continue
		}
		if s.d.RBAC.RemoveSubject(rbac.UserSubject(u.ID)) != nil {
			continue
		}
		logFailed("forget the identity of "+u.Username, s.d.IDP.ForgetUser(u.ID))
		if s.d.Auth.DeleteUser(u.ID) == nil {
			s.d.Audit.Add(audit.Entry{Action: audit.UserDelete, Target: u.Username, Detail: "waiting account removed: no access after 30 days"})
		}
	}
}

// markGranted records every provider account that holds a grant now (a direct binding, or a group that
// applies), so that later "waiting" means "never had access" and not "its groups are not valid at the moment".
func (s *Server) markGranted() {
	ids, err := s.d.Auth.ProviderUsersUnmarked()
	if err != nil {
		log.Printf("api: cannot mark granted accounts: %v", err)
		return
	}
	for _, id := range ids {
		if !s.d.RBAC.Principal(id, "").NoAccess() {
			logFailed("mark "+id+" as granted", s.d.Auth.MarkGranted(id))
		}
	}
}

// housekeeping runs after each pass of the refresher.
func (s *Server) housekeeping() {
	s.markGranted()
	if s.now().Sub(s.lastPurgeAt()) >= purgeEvery {
		s.purgeWaiting()
	}
}

func (s *Server) lastPurgeAt() time.Time {
	s.adminMu.Lock()
	defer s.adminMu.Unlock()
	return s.lastPurge
}

// waitingCount is the number of provider accounts that wait for access: enabled, of a usable provider, never
// granted and holding no grant now.
func (s *Server) waitingCount() int {
	s.markGranted()
	n := 0
	ids, _ := s.d.Auth.ProviderUsersUnmarked() // a count for the page: unknown reads as 0 waiting
	for _, id := range ids {
		if u, ok := s.d.Auth.UserByID(id); !ok || u.Disabled {
			continue
		}
		if prov, _ := s.d.Auth.ProviderOf(id); !s.d.IDP.Usable(prov) {
			continue
		}
		if s.d.RBAC.Principal(id, "").NoAccess() {
			n++
		}
	}
	return n
}

// ---- admin: providers ----

type providerBody struct {
	ID           string   `json:"id"`
	Kind         string   `json:"kind"`
	Name         string   `json:"name"`
	Enabled      bool     `json:"enabled"`
	Issuer       string   `json:"issuer,omitempty"`
	ClientID     string   `json:"clientId"`
	SecretSet    bool     `json:"clientSecretSet"`
	Scopes       []string `json:"scopes,omitempty"`
	GroupClaim   string   `json:"groupClaim,omitempty"`
	EmailDomains []string `json:"allowedEmailDomains,omitempty"`
	GuildID      string   `json:"guildId,omitempty"`
	Users        int      `json:"users"`
	IssuerLocked bool     `json:"issuerLocked"`
	// RedirectURI is the exact URI to register at the provider (empty without a public URL).
	RedirectURI string `json:"redirectUri"`
	// Managed: the config file owns the provider (read-only here).
	Managed bool `json:"managed"`
}

func (s *Server) provBody(p idp.Provider) providerBody {
	n, err := s.d.Auth.UsersOfProvider(p.ID)
	if err != nil {
		n = 1 // unknown: shown as "has accounts", so the issuer stays locked in the form (the server checks again)
	}
	return providerBody{ID: p.ID, Kind: p.Kind, Name: p.Name, Enabled: p.Enabled, Issuer: p.Config.Issuer, ClientID: p.Config.ClientID,
		SecretSet: p.SecretSet, Scopes: p.Config.Scopes, GroupClaim: p.Config.GroupClaim, EmailDomains: p.Config.EmailDomains, GuildID: p.Config.GuildID,
		Users: n, IssuerLocked: n > 0, RedirectURI: s.d.IDP.RedirectURI(p.ID), Managed: p.Managed}
}

func (s *Server) providersReady(w http.ResponseWriter) bool {
	if s.d.IDP == nil {
		writeErr(w, 404, "not_found", nil)
		return false
	}
	return true
}

func (s *Server) listProviders(w http.ResponseWriter, r *http.Request) {
	if !s.providersReady(w) {
		return
	}
	out := make([]providerBody, 0)
	for _, p := range s.d.IDP.List() {
		out = append(out, s.provBody(p))
	}
	writeJSON(w, 200, map[string]any{"publicUrl": s.d.IDP.PublicURL, "callbackBase": s.d.IDP.CallbackBase(), "localLogin": !s.d.Auth.LocalLoginOff(), "localLoginManaged": s.settingManaged(config.SettingLocalLogin), "brokenState": s.brokenOwners(), "providers": out})
}

type providerInput struct {
	ID           string    `json:"id"`
	Kind         string    `json:"kind"`
	Name         *string   `json:"name"`
	Enabled      *bool     `json:"enabled"`
	Issuer       *string   `json:"issuer"`
	ClientID     *string   `json:"clientId"`
	ClientSecret string    `json:"clientSecret"`
	Scopes       *[]string `json:"scopes"`
	GroupClaim   *string   `json:"groupClaim"`
	EmailDomains *[]string `json:"allowedEmailDomains"`
	GuildID      *string   `json:"guildId"`
}

func (in providerInput) input() idp.Input {
	return idp.Input{ID: in.ID, Kind: in.Kind, Name: in.Name, Enabled: in.Enabled, Issuer: in.Issuer, ClientID: in.ClientID, ClientSecret: in.ClientSecret,
		Scopes: in.Scopes, GroupClaim: in.GroupClaim, EmailDomains: in.EmailDomains, GuildID: in.GuildID}
}

func failProvider(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, idp.ErrNotFound):
		writeErr(w, 404, "not_found", nil)
	case errors.Is(err, idp.ErrIDTaken):
		writeErr(w, 409, "provider_id_taken", nil)
	case errors.Is(err, idp.ErrNameTaken):
		writeErr(w, 409, "provider_name_taken", nil)
	case errors.Is(err, idp.ErrIssuerLocked):
		writeErr(w, 409, "issuer_locked", nil)
	case errors.Is(err, idp.ErrNoPublicURL):
		writeErr(w, 409, "public_url_required", nil)
	case errors.Is(err, idp.ErrInvalid):
		writeErr(w, 400, "bad_request", nil)
	case errors.Is(err, rbac.ErrLockout):
		writeErr(w, 409, "lockout", nil)
	case errors.Is(err, rbac.ErrEscalation):
		writeErr(w, 403, "forbidden", map[string]string{"reason": "grant"})
	default:
		writeInternal(w, err)
	}
}

func (s *Server) createProvider(w http.ResponseWriter, r *http.Request) {
	if !s.providersReady(w) {
		return
	}
	var in providerInput
	if !decode(w, r, &in) {
		return
	}
	unlock, ok := s.lockAdmin(w, r, rbac.AuthManage)
	if !ok {
		return
	}
	defer unlock()
	if !s.needFresh(w, r) { // creates or widens access: a stolen cookie is not enough, the person checks again
		return
	}
	// Discord can be set up again after it was deleted, and its bindings (they name the guild, not the provider)
	// would apply again: whoever sets it up must be able to grant what they grant
	if in.Kind == idp.KindDiscord && !s.d.RBAC.MayGrantProvider(s.pr(r).Principal, idp.DiscordID) {
		failProvider(w, rbac.ErrEscalation)
		return
	}
	p, err := s.d.IDP.Create(in.input())
	if err != nil {
		failProvider(w, err)
		return
	}
	s.audit(r, audit.ProviderCreate, "", p.ID, p.Kind) // never the secret
	writeJSON(w, 201, s.provBody(p))
}

// endProviderSessions ends the sessions of the accounts of a provider.
func (s *Server) endProviderSessions(providerID string) error {
	return s.d.Auth.EndProviderSessions(providerID)
}

// disableProviderAccounts disables every account of a provider that is deleted (their sessions end with it).
func (s *Server) disableProviderAccounts(r *http.Request, providerID string) error {
	names, err := s.d.Auth.DisableProviderAccounts(providerID)
	for _, name := range names {
		s.audit(r, audit.UserDisable, "", name, "provider "+providerID+" deleted")
	}
	return err
}

// wouldLockOut: no active Super admin would be left if the accounts of this
// provider could not log in. The error is a lookup the database did not answer: the change is refused.
func (s *Server) wouldLockOut(providerID string) (bool, error) {
	return s.d.RBAC.WouldLoseSuperAdminIf(func(id string) (bool, error) {
		p, _, err := s.d.Auth.ProviderOfErr(id)
		return p == providerID, err
	})
}

func (s *Server) patchProvider(w http.ResponseWriter, r *http.Request) {
	if !s.providersReady(w) {
		return
	}
	var in providerInput
	if !decode(w, r, &in) {
		return
	}
	unlock, ok := s.lockAdmin(w, r, rbac.AuthManage)
	if !ok {
		return
	}
	defer unlock()
	if !s.needFresh(w, r) { // creates or widens access: a stolen cookie is not enough, the person checks again
		return
	}
	id := r.PathValue("id")
	old, found := s.d.IDP.Get(id)
	if !found {
		writeErr(w, 404, "not_found", nil)
		return
	}
	if old.Managed {
		writeManaged(w, "provider")
		return
	}
	// the stored client secret belongs to the old issuer: it is never sent to a new one
	if moved, err := s.d.IDP.ChangesIssuer(id, in.input()); err != nil {
		failProvider(w, err)
		return
	} else if moved && in.ClientSecret == "" {
		writeErr(w, 400, "bad_request", map[string]string{"field": "clientSecret"})
		return
	}
	if in.Enabled != nil && !*in.Enabled && old.Enabled {
		lock, err := s.wouldLockOut(id)
		if err != nil {
			writeInternal(w, err)
			return
		}
		if lock {
			writeErr(w, 409, "lockout", nil)
			return
		}
	}
	// One gate for everything that decides who a person is at the provider and which groups it holds. First the
	// grant ceiling: whoever changes it must be able to grant every binding of this provider (a changed claim,
	// issuer or client makes other people hold those groups). Then the lockout rule: the provider's accounts may
	// stop logging in (wrong guild, client or secret), so it is counted as unusable for the check.
	if changes, err := s.d.IDP.ChangesIdentity(id, in.input()); err != nil {
		failProvider(w, err)
		return
	} else if enabling := in.Enabled != nil && *in.Enabled && !old.Enabled; changes || enabling {
		// switching a provider on makes its group bindings apply again: the same ceiling as a change of identity
		if !s.d.RBAC.MayGrantProvider(s.pr(r).Principal, id) {
			failProvider(w, rbac.ErrEscalation)
			return
		}
		if old.Enabled {
			lock, err := s.wouldLockOut(id)
			if err != nil {
				writeInternal(w, err)
				return
			}
			if lock {
				writeErr(w, 409, "lockout", nil)
				return
			}
		}
	}
	p, err := s.d.IDP.Update(id, in.input())
	if err != nil {
		failProvider(w, err)
		return
	}
	detail := "settings"
	if in.ClientSecret != "" {
		detail += ", client secret replaced"
	}
	if in.Enabled != nil && *in.Enabled != old.Enabled {
		detail = map[bool]string{true: "enabled", false: "disabled"}[*in.Enabled]
		if !*in.Enabled {
			logFailed("end the sessions of provider "+id, s.endProviderSessions(id))
		}
	}
	s.audit(r, audit.ProviderUpdate, "", p.ID, detail)
	writeJSON(w, 200, s.provBody(p))
}

func (s *Server) deleteProvider(w http.ResponseWriter, r *http.Request) {
	if !s.providersReady(w) {
		return
	}
	unlock, ok := s.lockAdmin(w, r, rbac.AuthManage)
	if !ok {
		return
	}
	defer unlock()
	if !s.needFresh(w, r) { // creates or widens access: a stolen cookie is not enough, the person checks again
		return
	}
	id := r.PathValue("id")
	cur, found := s.d.IDP.Get(id)
	if !found {
		writeErr(w, 404, "not_found", nil)
		return
	}
	if cur.Managed {
		writeManaged(w, "provider")
		return
	}
	// deleting disables every linked account: the caller must be allowed to manage each of them
	ids, err := s.d.Auth.ProviderUsersOf(id)
	if err != nil {
		writeInternal(w, err)
		return
	}
	if !s.d.RBAC.MayManageAll(s.pr(r).Principal, ids) {
		s.denied(r, rbac.AuthManage, "")
		writeErr(w, 403, "forbidden", map[string]string{"reason": "grant"})
		return
	}
	lock, err := s.wouldLockOut(id)
	if err != nil {
		writeInternal(w, err)
		return
	}
	if lock {
		writeErr(w, 409, "lockout", nil)
		return
	}
	if err := s.endProviderSessions(id); err != nil {
		writeInternal(w, err)
		return
	}
	// the accounts stay for the audit trail but are disabled: a provider set up again under the same id must not
	// silently bring back their direct bindings (an admin enables each account on purpose)
	if err := s.disableProviderAccounts(r, id); err != nil {
		writeInternal(w, err)
		return
	}
	if err := s.d.IDP.Delete(id); err != nil {
		failProvider(w, err)
		return
	}
	s.audit(r, audit.ProviderDelete, "", id, "")
	w.WriteHeader(204)
}

// putLocalLogin switches password login for everyone but the break-glass admin.
func (s *Server) putLocalLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if !decode(w, r, &in) || in.Enabled == nil {
		if in.Enabled == nil {
			writeErr(w, 400, "bad_request", map[string]string{"field": "enabled"})
		}
		return
	}
	unlock, ok := s.lockAdmin(w, r, rbac.AuthManage)
	if !ok {
		return
	}
	defer unlock()
	if !s.needFresh(w, r) { // creates or widens access: a stolen cookie is not enough, the person checks again
		return
	}
	if s.refuseManaged(w, config.SettingLocalLogin) {
		return
	}
	off := !*in.Enabled
	cur, err := s.d.Auth.LocalLoginOffErr()
	if err != nil {
		writeInternal(w, err)
		return
	}
	if off == cur && !off {
		writeJSON(w, 200, map[string]any{"localLogin": true})
		return
	}
	if off == cur {
		// already off: an earlier call may have failed after the switch; end the local sessions that are left
		if err := s.d.Auth.SetLocalLoginOff(true); err != nil {
			writeInternal(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"localLogin": false})
		return
	}
	// the lockout check comes before anything is written or any session ends
	if off {
		lock, err := s.d.RBAC.WouldLoseSuperAdminIf(func(id string) (bool, error) {
			u, ok, err := s.d.Auth.UserByIDErr(id)
			if err != nil || !ok {
				return false, err
			}
			prov, _, err := s.d.Auth.ProviderOfErr(id)
			if err != nil {
				return false, err
			}
			bg, err := s.d.Auth.IsBreakGlassErr(u.ID)
			return prov == auth.LocalProvider && !bg, err
		})
		if err != nil {
			writeInternal(w, err)
			return
		}
		if lock {
			writeErr(w, 409, "lockout", nil)
			return
		}
	}
	if err := s.d.Auth.SetLocalLoginOff(off); err != nil {
		writeInternal(w, err)
		return
	}
	s.audit(r, audit.LocalLoginSet, "", "", map[bool]string{true: "off", false: "on"}[off])
	writeJSON(w, 200, map[string]any{"localLogin": !off})
}

// ---- test login ----

type testBinding struct {
	Subject string     `json:"subject"`
	RoleID  string     `json:"roleId"`
	Role    string     `json:"roleName"`
	Scope   rbac.Scope `json:"scope"`
}

type testBody struct {
	ProviderID string        `json:"providerId"`
	Error      string        `json:"error,omitempty"`
	Subject    string        `json:"subject,omitempty"`
	Name       string        `json:"name,omitempty"`
	Email      string        `json:"email,omitempty"`
	Groups     []string      `json:"groups"`
	Linked     string        `json:"linkedUser,omitempty"`
	Bindings   []testBinding `json:"bindings"`
	NoAccess   bool          `json:"noAccess"`
}

func (s *Server) testProvider(w http.ResponseWriter, r *http.Request) {
	if !s.providersReady(w) {
		return
	}
	id := r.PathValue("id")
	if _, ok := s.d.IDP.Get(id); !ok {
		writeErr(w, 404, "not_found", nil)
		return
	}
	u, fl, err := s.d.IDP.Start(id, s.pr(r).User.ID, "")
	if err != nil {
		failProvider(w, err)
		return
	}
	http.SetCookie(w, s.flowCookie(r, fl.ID, int(idp.FlowTTL/time.Second)))
	s.audit(r, audit.ProviderTest, "", id, "started")
	writeJSON(w, 200, map[string]string{"url": u})
}

// finishTest runs for a callback whose flow belongs to a test login: it reads
// the identity, works out which bindings would apply and keeps that for the
// admin. No user, session or group is written.
func (s *Server) finishTest(w http.ResponseWriter, r *http.Request, fl idp.Flow, code, iss string, denied bool) {
	b := testBody{ProviderID: fl.Provider, Groups: []string{}, Bindings: []testBinding{}}
	if denied {
		b.Error = "denied"
	} else {
		id, err := s.d.IDP.Complete(r.Context(), fl, code, iss)
		b.Subject, b.Name, b.Email = id.Subject, idp.DisplayName(id.Name), id.Email
		if err != nil {
			b.Error = loginErrCode(err)
		}
		if len(id.Groups) > 0 {
			b.Groups = id.Groups
		}
		bs := s.d.RBAC.GroupBindings(id.Groups)
		if u, ok := s.d.Auth.FindProviderUser(fl.Provider, id.Subject); ok && id.Subject != "" {
			b.Linked = u.Username
			bs = append(bs, s.d.RBAC.BindingsOf(rbac.UserSubject(u.ID))...)
		}
		for _, x := range bs {
			name := x.RoleID
			if role, ok := s.d.RBAC.Role(x.RoleID); ok {
				name = role.Name
			}
			b.Bindings = append(b.Bindings, testBinding{x.Subject, x.RoleID, name, x.Scope})
		}
		b.NoAccess = s.d.RBAC.PrincipalOf(bs).NoAccess()
	}
	s.tests.put(fl.TestActor, b, s.now())
	http.Redirect(w, r, "/providers?test="+fl.Provider, http.StatusFound)
}

func (s *Server) testResult(w http.ResponseWriter, r *http.Request) {
	b, ok := s.tests.take(s.pr(r).User.ID, s.now())
	if !ok {
		writeErr(w, 404, "not_found", nil)
		return
	}
	writeJSON(w, 200, b)
}

// ---- group bindings ----

type groupBindingBody struct {
	bindingBody
	Subject string `json:"subject"`
}

func (s *Server) listGroupBindings(w http.ResponseWriter, r *http.Request) {
	out := []groupBindingBody{}
	for _, b := range s.d.RBAC.Bindings() {
		if rbac.IsGroupSubject(b.Subject) {
			out = append(out, groupBindingBody{s.bindingBody(b), b.Subject})
		}
	}
	known := []idp.KnownGroup{}
	if s.d.IDP != nil {
		known = s.d.IDP.Known()
	}
	// the providers the form offers: no secrets, no issuer, only what names a group source
	provs := []bindingProvider{}
	if s.d.IDP != nil {
		for _, p := range s.d.IDP.List() {
			provs = append(provs, bindingProvider{ID: p.ID, Kind: p.Kind, Name: p.Name, GuildID: p.Config.GuildID})
		}
	}
	writeJSON(w, 200, map[string]any{"bindings": out, "known": known, "providers": provs})
}

// bindingProvider is a configured login provider as the group form needs it.
type bindingProvider struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	GuildID string `json:"guildId,omitempty"`
}

func (s *Server) addGroupBinding(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Subject string     `json:"subject"`
		RoleID  string     `json:"roleId"`
		Scope   rbac.Scope `json:"scope"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !s.needFresh(w, r) { // creates or widens access: a stolen cookie is not enough, the person checks again
		return
	}
	// only provider groups and Discord roles: a user: subject would skip the
	// checks of the user routes
	if !rbac.ValidGroupSubject(in.Subject) || !s.knownProviderSubject(in.Subject) {
		writeErr(w, 400, "bad_request", map[string]string{"field": "subject"})
		return
	}
	unlock, ok := s.lockAdmin(w, r, rbac.RBACManage)
	if !ok {
		return
	}
	defer unlock()
	sc, err := s.prepare(s.pr(r), in.Subject, bindingInput{RoleID: in.RoleID, Scope: in.Scope})
	if err != nil {
		s.failScope(w, err)
		return
	}
	b, err := s.d.RBAC.AddBindingBy(s.pr(r).Principal, in.RoleID, in.Subject, sc)
	if err != nil {
		failAdmin(w, err)
		return
	}
	s.audit(r, audit.BindingAdd, "", in.Subject, in.RoleID+" "+scopeText(sc))
	writeJSON(w, 201, groupBindingBody{s.bindingBody(b), b.Subject})
}

// knownProviderSubject: the provider of a group subject exists, and a Discord
// role belongs to the guild that provider is configured for (a typo would
// otherwise make a binding that never applies).
func (s *Server) knownProviderSubject(subject string) bool {
	if s.d.IDP == nil {
		return false
	}
	prov, _ := rbac.SubjectProvider(subject)
	p, ok := s.d.IDP.Get(prov)
	if !ok {
		return false
	}
	if p.Kind == idp.KindDiscord {
		rest, _ := strings.CutPrefix(subject, "discord:")
		guild, _, _ := strings.Cut(rest, ":")
		return guild == p.Config.GuildID
	}
	return true
}
