// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/boundedmap"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/passkey"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

// Cookies of the half-logged-in state and of a passwordless passkey ceremony.
const (
	// TicketCookieName holds the ticket between the password and the second step (5 minutes; not a session).
	TicketCookieName = "panel_2fa"
	// PasskeyCookieName holds the id of a passwordless sign-in ceremony.
	PasskeyCookieName = "panel_passkey"
)

const (
	ceremonyTTL     = 5 * time.Minute
	maxCeremonies   = 4096
	passkeyStartMax = 30 // passwordless ceremonies a client may start within a window
)

// ceremony is the server's state of a passkey ceremony between its two requests (it holds the challenge). It is
// taken out of the table before it is checked, so an answer can be used once.
type ceremony struct {
	userID  string
	name    string // the name of a passkey being added
	session *passkey.Session
}

// ceremonies is a table of open ceremonies. Passwordless sign-in ceremonies (anyone can start one, quota per client) and
// authenticated ones (registration, reauth) live in separate tables, so a flood of the first cannot evict the second.
type ceremonies struct {
	mu sync.Mutex
	m  *boundedmap.Map[ceremony]
	// byClient: the keys of each client's open passwordless ceremonies (oldest first); a client holds at most
	// maxCeremoniesPerClient and evicts only its own, as the provider flows do
	byClient map[string][]string
}

const maxCeremoniesPerClient = 20

func newCeremonies() *ceremonies {
	return &ceremonies{m: boundedmap.New[ceremony](maxCeremonies, ceremonyTTL), byClient: map[string][]string{}}
}

// putFor is put for a ceremony anyone can start: the client's quota applies, and the table never forgets one client's
// live ceremony to make room for another's (second review, minor 4). A client that holds fewer than its quota and
// finds the table full of live ceremonies is refused (false, the caller answers 429); one at its quota replaces only
// its own oldest, so it needs no room. The client map drops the clients without a live ceremony once it grows past
// the table's size (live clients never outnumber live ceremonies).
func (c *ceremonies) putFor(client, key string, v ceremony, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	live := c.byClient[client][:0:0]
	for _, old := range c.byClient[client] {
		if _, ok := c.m.Get(old, now); ok {
			live = append(live, old)
		}
	}
	if len(c.byClient) > maxCeremonies {
		for cl, keys := range c.byClient {
			if cl == client {
				continue
			}
			alive := false
			for _, k := range keys {
				if _, ok := c.m.Get(k, now); ok {
					alive = true
					break
				}
			}
			if !alive {
				delete(c.byClient, cl)
			}
		}
	}
	if len(live) >= maxCeremoniesPerClient { // this client's oldest goes, nobody else's
		c.m.Delete(live[0])
		live = live[1:]
	} else if c.m.Live(now) >= maxCeremonies {
		return false
	}
	c.byClient[client] = append(live, key)
	*c.m.Put(key, now) = v
	return true
}

func (c *ceremonies) put(key string, v ceremony, now time.Time) {
	c.mu.Lock()
	*c.m.Put(key, now) = v
	c.mu.Unlock()
}

// take returns the ceremony of a key and removes it.
func (c *ceremonies) take(key string, now time.Time) (ceremony, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m.Get(key, now)
	if !ok {
		return ceremony{}, false
	}
	out := *v
	c.m.Delete(key)
	return out, true
}

// passkeySvc builds the WebAuthn relying party from the public URL (cached per URL).
func (s *Server) passkeySvc() (*passkey.Service, error) {
	if s.d.IDP == nil {
		return nil, passkey.ErrUnavailable
	}
	url := s.d.IDP.PublicURL
	s.pkMu.Lock()
	defer s.pkMu.Unlock()
	if s.pkSvc == nil || s.pkURL != url {
		s.pkSvc, s.pkErr = passkey.New(url, "RCON Commander")
		s.pkURL = url
	}
	return s.pkSvc, s.pkErr
}

func (s *Server) passkeysAvailable() bool {
	_, err := s.passkeySvc()
	return err == nil
}

func accountOf(u auth.User) passkey.Account {
	return passkey.Account{ID: u.ID, Name: u.Username, Display: u.DisplayName}
}

// credsOf loads the stored credentials of an account for the library. A database that does not answer is an error
// (the caller answers 503): a ceremony never runs on a list that is shorter than it should be, and a failed lookup
// is never counted as a wrong second factor.
func (s *Server) credsOf(userID string) ([]webauthn.Credential, error) {
	var out []webauthn.Credential
	rows, err := s.d.Auth.Passkeys(userID)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		var c webauthn.Credential
		if json.Unmarshal([]byte(row.Credential), &c) == nil {
			out = append(out, c)
		}
	}
	return out, nil
}

func credID(c *webauthn.Credential) string { return base64.RawURLEncoding.EncodeToString(c.ID) }

// limitBody caps the body a passkey answer may have (the library reads it from the request).
func limitBody(w http.ResponseWriter, r *http.Request) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(bodyReadTimeout))
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
}

func clearCookie(w http.ResponseWriter, r *http.Request, name, path string, s *Server) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: path, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1, Secure: s.secure(r)})
}

// ---- the second step of a login ----

// step2 takes the ticket of the browser and counts the attempt; it answers the request itself on a refusal.
func (s *Server) step2(w http.ResponseWriter, r *http.Request) (*auth.Step2, string, bool) {
	c, err := r.Cookie(TicketCookieName)
	if err != nil {
		writeErr(w, 401, "two_factor_expired", nil)
		return nil, "", false
	}
	st, retry, err := s.d.Auth.BeginStep2(c.Value, s.clientIP(r))
	switch {
	case errors.Is(err, auth.ErrNoTicket):
		clearCookie(w, r, TicketCookieName, "/api/auth/", s)
		writeErr(w, 401, "two_factor_expired", nil)
	case errors.Is(err, auth.ErrThrottled):
		if retry > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int((retry+time.Second-1)/time.Second)))
		}
		writeErr(w, 429, "too_many_attempts", nil)
	case err != nil:
		fail(w, err)
	default:
		return st, c.Value, true
	}
	return nil, "", false
}

// secondLockedAnswer is the answer of an account at the cap of wrong second-factor answers: 429 with Retry-After
// until its window ends. Recovery codes and passkeys still work.
func (s *Server) secondLockedAnswer(w http.ResponseWriter, userID string) {
	var params map[string]string
	if until, ok := s.d.Auth.SecondLock(userID); ok {
		secs := strconv.Itoa(int(max(until.Sub(s.d.Auth.Now())+time.Second-1, time.Second) / time.Second))
		w.Header().Set("Retry-After", secs)
		params = map[string]string{"retryAfter": secs}
	}
	writeErr(w, 429, "second_factor_locked", params)
}

// step2Failed records a wrong answer (audit: the first failure per (name, client) and window, and every lock).
func (s *Server) step2Failed(w http.ResponseWriter, r *http.Request, st *auth.Step2) {
	client := s.clientIP(r)
	name := st.User().Username
	for _, l := range st.Fail() {
		defer s.d.Audit.Add(audit.Entry{Action: audit.LoginLocked, Target: name, Detail: client + " second step " + l.Kind + " locked after " + strconv.Itoa(l.Fails) + " failures"})
	}
	key := "2fa\x00" + strings.ToLower(name) + "\x00" + auth.ClientKey(client)
	s.loginMu.Lock()
	_, seen := s.loginRows.Get(key, s.now())
	if !seen {
		s.loginRows.Put(key, s.now())
	}
	s.loginMu.Unlock()
	if !seen {
		s.d.Audit.Add(audit.Entry{Action: audit.TwoFactorFailed, Target: name, Detail: client + " invalid"})
	}
	writeErr(w, 401, "invalid_code", nil)
}

// step2Done opens the full session after a right answer.
func (s *Server) step2Done(w http.ResponseWriter, r *http.Request, st *auth.Step2, method string) (auth.LoginResult, bool) {
	res, err := st.Done(method)
	if err != nil {
		clearCookie(w, r, TicketCookieName, "/api/auth/", s)
		if errors.Is(err, auth.ErrNoTicket) || errors.Is(err, auth.ErrInvalid) {
			writeErr(w, 401, "two_factor_expired", nil)
		} else if errors.Is(err, auth.ErrThrottled) { // the answer was right: too many logins of this account in a minute
			writeErr(w, 429, "too_many_attempts", nil)
		} else {
			fail(w, err)
		}
		return res, false
	}
	clearCookie(w, r, TicketCookieName, "/api/auth/", s)
	s.startSession(w, r, res)
	s.d.Audit.Add(audit.Entry{ActorID: res.User.ID, Actor: res.User.Username, Action: audit.Login, Target: s.clientIP(r), Detail: method})
	return res, true
}

// POST /api/auth/2fa {method: totp|recovery, code}
func (s *Server) secondStep(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Method string `json:"method"`
		Code   string `json:"code"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Method != "totp" && in.Method != "recovery" || len(in.Code) > 64 {
		writeErr(w, 400, "bad_request", map[string]string{"field": "method"})
		return
	}
	st, _, ok := s.step2(w, r)
	if !ok {
		return
	}
	if _, locked := st.Locked(); locked && in.Method == "totp" {
		s.secondLockedAnswer(w, st.User().ID)
		return
	}
	var good bool
	var cerr error
	if in.Method == "totp" {
		good, cerr = st.CheckTOTP(in.Code)
	} else {
		good, cerr = st.CheckRecovery(in.Code)
	}
	if cerr != nil { // the database did not answer: not a wrong code, nothing is counted
		st.Abort()
		writeInternal(w, cerr)
		return
	}
	if !good {
		s.step2Failed(w, r, st)
		return
	}
	res, ok := s.step2Done(w, r, st, "password+"+in.Method)
	if !ok {
		return
	}
	if in.Method == "recovery" {
		f, _ := s.d.Auth.FactorsOf(res.User.ID) // the session is open; the count is shown only
		left := f.Recovery
		s.d.Audit.Add(audit.Entry{ActorID: res.User.ID, Actor: res.User.Username, Action: audit.RecoveryUsed, Target: res.User.Username, Detail: strconv.Itoa(left) + " left"})
		writeJSON(w, 200, map[string]any{"recoveryLeft": left})
		return
	}
	w.WriteHeader(204)
}

// POST /api/auth/2fa/passkey/begin
func (s *Server) secondStepPasskeyBegin(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(TicketCookieName)
	if err != nil {
		writeErr(w, 401, "two_factor_expired", nil)
		return
	}
	u, ok := s.d.Auth.PendingUser(c.Value, s.clientIP(r))
	if !ok {
		writeErr(w, 401, "two_factor_expired", nil)
		return
	}
	pk, err := s.passkeySvc()
	if err != nil {
		writeErr(w, 409, "no_public_url", nil)
		return
	}
	creds, cerr := s.credsOf(u.ID)
	if cerr != nil {
		writeInternal(w, cerr)
		return
	}
	if len(creds) == 0 {
		writeErr(w, 409, "no_passkey", nil)
		return
	}
	opts, sd, err := pk.BeginLogin(accountOf(u), creds)
	if err != nil {
		fail(w, err)
		return
	}
	s.d.Auth.SetPendingAux(c.Value, sd)
	writeJSON(w, 200, opts)
}

// POST /api/auth/2fa/passkey/finish: the body is the browser's answer
func (s *Server) secondStepPasskeyFinish(w http.ResponseWriter, r *http.Request) {
	limitBody(w, r)
	st, ticket, ok := s.step2(w, r)
	if !ok {
		return
	}
	u := st.User()
	sd, _ := s.d.Auth.TakePendingAux(ticket).(*passkey.Session) // taken before it is checked: an answer is used once
	pk, err := s.passkeySvc()
	if sd == nil || err != nil {
		s.step2Failed(w, r, st)
		return
	}
	creds, cerr := s.credsOf(u.ID)
	if cerr != nil { // not a wrong second factor: nothing is counted, nothing is audited as failed
		st.Abort()
		writeInternal(w, cerr)
		return
	}
	cred, err := pk.FinishLogin(accountOf(u), creds, *sd, r)
	if err != nil {
		s.step2Failed(w, r, st)
		return
	}
	if b, err := json.Marshal(cred); err == nil {
		logFailed("store the sign counter of a passkey", s.d.Auth.SavePasskeyUse(u.ID, credID(cred), string(b)))
	}
	if _, ok := s.step2Done(w, r, st, "password+passkey"); ok {
		w.WriteHeader(204)
	}
}

// ---- passwordless sign-in with a passkey ----

// POST /api/auth/passkey/begin
func (s *Server) passkeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	pk, err := s.passkeySvc()
	if err != nil {
		writeErr(w, 409, "no_public_url", nil)
		return
	}
	client, refused := s.refuseGuesser(w, r, s.passkeyStarts)
	if refused {
		return
	}
	s.passkeyStarts.fail(client, s.now())
	opts, sd, err := pk.BeginDiscoverable()
	if err != nil {
		fail(w, err)
		return
	}
	id, err := randomID()
	if err != nil {
		fail(w, err)
		return
	}
	if !s.loginCeremonies.putFor(client, "login:"+id, ceremony{session: sd}, s.now()) {
		writeErr(w, 429, "too_many_attempts", nil)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: PasskeyCookieName, Value: id, Path: "/api/auth/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
		MaxAge: int(ceremonyTTL / time.Second), Secure: s.secure(r)})
	writeJSON(w, 200, opts)
}

// POST /api/auth/passkey/finish: the body is the browser's answer
func (s *Server) passkeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	limitBody(w, r)
	c, err := r.Cookie(PasskeyCookieName)
	if err != nil {
		writeErr(w, 401, "invalid_credentials", nil)
		return
	}
	clearCookie(w, r, PasskeyCookieName, "/api/auth/", s)
	cer, ok := s.loginCeremonies.take("login:"+c.Value, s.now())
	pk, perr := s.passkeySvc()
	done, allowed := s.d.Auth.PasswordlessGuard(s.clientIP(r))
	if !allowed {
		writeErr(w, 429, "too_many_attempts", nil)
		return
	}
	if !ok || perr != nil {
		done(false)
		writeErr(w, 401, "invalid_credentials", nil)
		return
	}
	who, cred, err := pk.FinishDiscoverable(func(rawID, handle []byte) (passkey.Account, []webauthn.Credential, error) {
		owner, ok, oerr := s.d.Auth.PasskeyOwner(base64.RawURLEncoding.EncodeToString(rawID))
		if oerr != nil {
			return passkey.Account{}, nil, oerr
		}
		if !ok {
			return passkey.Account{}, nil, passkey.ErrUnknown
		}
		u, ok, uerr := s.d.Auth.UserByIDErr(owner)
		if uerr != nil {
			return passkey.Account{}, nil, uerr
		}
		if !ok {
			return passkey.Account{}, nil, passkey.ErrUnknown
		}
		creds, cerr := s.credsOf(owner)
		return accountOf(u), creds, cerr
	}, *cer.session, r)
	if err != nil {
		if store.Unavailable(err) { // the lookup failed, the assertion was not judged: no failed attempt is counted
			done(true)
			writeInternal(w, err)
			return
		}
		done(false)
		s.auditLoginFailed("(passkey)", s.clientIP(r))
		writeErr(w, 401, "invalid_credentials", nil)
		return
	}
	res, err := s.d.Auth.PasskeySession(who.ID)
	if err != nil {
		if errors.Is(err, auth.ErrThrottled) { // the passkey was right: too many logins of this account in a minute
			done(true)
			writeErr(w, 429, "too_many_attempts", nil)
			return
		}
		if store.Unavailable(err) {
			done(true)
			writeInternal(w, err)
			return
		}
		done(false)
		s.auditLoginFailed(who.Name, s.clientIP(r))
		writeErr(w, 401, "invalid_credentials", nil)
		return
	}
	done(true)
	if b, err := json.Marshal(cred); err == nil {
		logFailed("store the sign counter of a passkey", s.d.Auth.SavePasskeyUse(who.ID, credID(cred), string(b)))
	}
	s.startSession(w, r, res)
	s.d.Audit.Add(audit.Entry{ActorID: res.User.ID, Actor: res.User.Username, Action: audit.Login, Target: s.clientIP(r), Detail: "passkey"})
	w.WriteHeader(204)
}
