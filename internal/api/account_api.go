// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/mfa"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/passkey"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/store"
)

func randomID() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// twoFactorRequired is the rule behind an enrolment-only session: a local account that holds a role requiring
// two-factor login must have a second factor. Provider accounts are exempt (their provider handles it) and so is
// the break-glass admin named admin (it must work when everything else is broken; the UI strongly suggests it enrols
// anyway). The setup account of another name is break-glass for local login only, not exempt here.
//
// The error is the database not answering: a login must stop then (auth.TwoFactorRequired), never read it as "not
// required".
func (s *Server) twoFactorRequiredErr(userID string) (bool, error) {
	p, ok, err := s.d.Auth.ProviderOfErr(userID)
	if err != nil {
		return false, err
	}
	if !ok || p != auth.LocalProvider {
		return false, nil
	}
	bg, err := s.d.Auth.IsBreakGlassErr(userID)
	if err != nil {
		return false, err
	}
	if bg {
		// only the account called admin is exempt: the setup account of another name is break-glass for local login
		// (it must log in when local login is off) but it enrols a second factor like any other account
		u, found, err := s.d.Auth.UserByIDErr(userID)
		if err != nil {
			return false, err
		}
		if found && auth.IsAdminName(u.Username) {
			return false, nil
		}
	}
	return s.d.RBAC.RequiresTwoFactor(userID), nil
}

// twoFactorRequired is twoFactorRequiredErr for display and for rules where "required" is the careful answer: when
// the database does not answer it says true.
func (s *Server) twoFactorRequired(userID string) bool {
	req, err := s.twoFactorRequiredErr(userID)
	return req || err != nil
}

// self returns the person behind a session request; a local account only (provider accounts have no factors here).
func (s *Server) self(w http.ResponseWriter, r *http.Request) (*prin, bool) {
	p := s.pr(r)
	if prov, _ := s.d.Auth.ProviderOf(p.User.ID); prov != auth.LocalProvider {
		writeErr(w, 409, "provider_user", nil)
		return nil, false
	}
	return p, true
}

// needFresh answers 428 unless the session passed a strong check in the last five minutes: its login (password,
// second factor, passkey or the provider) or a reauth. Every sensitive action asks for it, from every kind of
// account. The answer says how to reauth: "password" (no second factor enrolled), "second" (a second factor), or
// "provider" (the provider login again, with the provider's id).
func (s *Server) needFresh(w http.ResponseWriter, r *http.Request) bool {
	if s.d.Auth.Fresh(token(r)) {
		return true
	}
	return s.reauthRequired(w, r)
}

// needReauth is needFresh for changes of the account's own factors (add or remove a factor or passkey, the
// passwordless switch, new recovery codes): a full session needs an explicit reauth, the login does not count
// (a cookie stolen right after a login must not plant a factor). An enrolment-only session was just authenticated
// by its password and may enrol its first factor on that.
func (s *Server) needReauth(w http.ResponseWriter, r *http.Request) bool {
	if p := s.pr(r); p.Stage == auth.StageEnrol {
		return s.needFresh(w, r)
	}
	if s.d.Auth.Reauthed(token(r)) {
		return true
	}
	return s.reauthRequired(w, r)
}

// reauthRequired answers 428 and says how to reauth; it returns false (the request is answered). A database that
// does not answer is 503, never read as "a provider account" or "no second factor".
func (s *Server) reauthRequired(w http.ResponseWriter, r *http.Request) bool {
	id := s.pr(r).User.ID
	prov, _, err := s.d.Auth.ProviderOfErr(id)
	if err != nil {
		writeInternal(w, err)
		return false
	}
	params := map[string]string{"method": "password"}
	switch {
	case prov != auth.LocalProvider:
		params = map[string]string{"method": "provider", "provider": prov}
	default:
		second, err := s.d.Auth.HasSecondFactorErr(id)
		if err != nil {
			writeInternal(w, err)
			return false
		}
		if second {
			params["method"] = "second"
		}
	}
	writeErr(w, 428, "reauth_required", params)
	return false
}

type passkeyBody struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
}

type securityBody struct {
	Provider string `json:"provider"`
	// Required: a role the account holds requires two-factor login. BreakGlass: the account is the break-glass
	// admin (exempt from the requirement; the UI suggests two-factor).
	Required   bool          `json:"required"`
	BreakGlass bool          `json:"breakGlass"`
	Stage      string        `json:"stage"`
	TOTP       bool          `json:"totp"`
	Passkeys   []passkeyBody `json:"passkeys"`
	// PasskeysAvailable: -public-url is set with a host name; PasskeyLogin: this account may sign in with a passkey alone.
	PasskeysAvailable bool `json:"passkeysAvailable"`
	PasskeyLogin      bool `json:"passkeyLogin"`
	RecoveryLeft      int  `json:"recoveryLeft"`
	Fresh             bool `json:"fresh"`
	HasSecondFactor   bool `json:"hasSecondFactor"`
	// TwoFactorLockedUntil: the account reached the cap of wrong TOTP or recovery-code answers; TOTP is refused until then.
	TwoFactorLockedUntil *time.Time `json:"twoFactorLockedUntil"`
}

func (s *Server) securityOf(r *http.Request, p *prin) (securityBody, error) {
	f, err := s.d.Auth.FactorsOf(p.User.ID)
	if err != nil {
		return securityBody{}, err
	}
	keys, err := s.d.Auth.Passkeys(p.User.ID)
	if err != nil {
		return securityBody{}, err
	}
	prov, _ := s.d.Auth.ProviderOf(p.User.ID)
	out := securityBody{Provider: prov, Stage: p.Stage, TOTP: f.TOTP, Passkeys: []passkeyBody{}, PasskeysAvailable: s.passkeysAvailable(),
		PasskeyLogin: f.PasskeyLogin, RecoveryLeft: f.Recovery, Fresh: s.d.Auth.Fresh(token(r)), HasSecondFactor: f.TOTP || f.Passkeys > 0,
		BreakGlass: s.d.Auth.IsBreakGlass(p.User.ID), Required: s.twoFactorRequired(p.User.ID)}
	if until, ok := s.d.Auth.SecondLock(p.User.ID); ok {
		out.TwoFactorLockedUntil = &until
	}
	for _, k := range keys {
		pb := passkeyBody{ID: k.ID, Name: k.Name, CreatedAt: k.CreatedAt}
		if !k.LastUsedAt.IsZero() {
			t := k.LastUsedAt
			pb.LastUsedAt = &t
		}
		out.Passkeys = append(out.Passkeys, pb)
	}
	return out, nil
}

// GET /api/account/security
func (s *Server) accountSecurity(w http.ResponseWriter, r *http.Request) {
	p, ok := s.self(w, r)
	if !ok {
		return
	}
	body, err := s.securityOf(r, p)
	if err != nil {
		writeInternal(w, err)
		return
	}
	writeJSON(w, 200, body)
}

// firstFactor runs after a second factor was added and answers the request (status, and the fields of body): with no
// factor before, the account gets its recovery codes (shown once), its other sessions end, and an enrolment-only session
// becomes a full one (a new session id).
//
// The factor is on by then and the request cannot be repeated (the code is used up). So a step that fails does not keep
// the others from being done: the answer stays a success and names it in notDone.
func (s *Server) firstFactor(w http.ResponseWriter, r *http.Request, p *prin, hadBefore bool, what string, status int, body map[string]any) {
	s.audit(r, audit.TwoFactorEnable, "", p.User.Username, what)
	var codes []string
	notDone := []string{}
	failed := func(step string, err error) bool {
		if err != nil {
			log.Printf("api: the first second factor of %s is on, but not done: %s: %v", p.User.Username, step, err)
			notDone = append(notDone, step)
		}
		return err != nil
	}
	if !hadBefore {
		failed("other_sessions", s.d.Auth.RevokeOthers(p.User.ID, token(r)))
		made, err := s.d.Auth.NewRecoveryCodes(p.User.ID)
		if !failed("recovery_codes", err) {
			codes = made
		}
	}
	if p.Stage == auth.StageEnrol {
		if res, err := s.d.Auth.Promote(token(r)); !failed("full_session", err) {
			s.startSession(w, r, res)
		}
	}
	body["recoveryCodes"] = codes
	if len(notDone) > 0 {
		body["notDone"] = notDone
	}
	writeJSON(w, status, body)
}

// enrolled refuses an enrolment-only session of an account that has a second factor by now, and says whether it did: such
// a session knows the password alone, and would add a factor of its own beside the one of the owner.
func (s *Server) enrolled(w http.ResponseWriter, p *prin) bool {
	if p.Stage != auth.StageEnrol {
		return false
	}
	has, err := s.d.Auth.HasSecondFactorErr(p.User.ID)
	if err != nil {
		writeInternal(w, err)
		return true
	}
	if has {
		writeErr(w, 409, "second_factor_exists", nil)
	}
	return has
}

// POST /api/account/totp -> {secret, uri, qr}
func (s *Server) totpBegin(w http.ResponseWriter, r *http.Request) {
	p, ok := s.self(w, r)
	if !ok || !s.needReauth(w, r) {
		return
	}
	if s.enrolled(w, p) {
		return
	}
	secret, uri, err := s.d.Auth.BeginTOTP(p.User.ID, p.User.Username, "RCON Commander")
	if errors.Is(err, auth.ErrTOTPActive) {
		writeErr(w, 409, "totp_active", nil)
		return
	} else if err != nil {
		fail(w, err)
		return
	}
	qr, err := mfa.QRDataURL(uri)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"secret": secret, "uri": uri, "qr": qr})
}

// POST /api/account/totp/confirm {code} -> {recoveryCodes?}
func (s *Server) totpConfirm(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &in) {
		return
	}
	p, ok := s.self(w, r)
	if !ok {
		return
	}
	// adding a factor and removing one are one at a time (factorMu): a removal that finds no factor left deletes the
	// recovery codes, which must not happen to the codes of a factor added meanwhile
	s.factorMu.Lock()
	defer s.factorMu.Unlock()
	if s.enrolled(w, p) {
		return
	}
	keys, err := s.d.Auth.Passkeys(p.User.ID) // before the code is used up
	if err != nil {
		writeInternal(w, err)
		return
	}
	// a wrong code counts like a wrong password: the same counters of the second step
	if !s.secondGuard(w, r, p, func() (bool, error) {
		switch err := s.d.Auth.ConfirmTOTP(p.User.ID, in.Code); {
		case err == nil:
			return true, nil
		case errors.Is(err, auth.ErrNoTOTP), errors.Is(err, auth.ErrBadCode):
			return false, nil
		default:
			return false, err
		}
	}) {
		return
	}
	s.firstFactor(w, r, p, len(keys) > 0, "totp", 200, map[string]any{})
}

// secondGuard counts an attempt of a code check against the throttle of the second step; it answers 401 or 429 itself.
func (s *Server) secondGuard(w http.ResponseWriter, r *http.Request, p *prin, check func() (bool, error)) bool {
	done, ok := s.d.Auth.SecondGuard(p.User.Username, s.clientIP(r))
	if !ok {
		writeErr(w, 429, "too_many_attempts", nil)
		return false
	}
	good, err := check()
	if err != nil { // the database did not answer: not a wrong code, the attempt is given back
		done(true)
		writeInternal(w, err)
		return false
	}
	done(good)
	if !good {
		writeErr(w, 401, "invalid_code", nil)
		return false
	}
	return true
}

// lastFactorGuard refuses removing the last second factor of an account a role requires one of. The caller holds
// factorMu from the check until the factor is deleted, so two parallel removals cannot both pass.
func (s *Server) lastFactorGuard(w http.ResponseWriter, p *prin, leaving int) bool {
	f, err := s.d.Auth.FactorsOf(p.User.ID)
	if err != nil { // unknown is not "more than one": the factor stays
		writeInternal(w, err)
		return false
	}
	n := 0
	if f.TOTP {
		n++
	}
	n += f.Passkeys
	if n-leaving <= 0 && s.twoFactorRequired(p.User.ID) {
		writeErr(w, 409, "two_factor_required", nil)
		return false
	}
	return true
}

// afterRemoval: no factor left means no recovery codes and no passkey sign-in; other sessions end. The caller holds
// factorMu, like the code that adds a factor, so the two cannot interleave.
func (s *Server) afterRemoval(w http.ResponseWriter, r *http.Request, p *prin, what string) bool {
	s.audit(r, audit.TwoFactorDisable, "", p.User.Username, what)
	has, err := s.d.Auth.HasSecondFactorErr(p.User.ID)
	if err == nil && !has {
		err = s.d.Auth.DeleteRecoveryCodes(p.User.ID)
	}
	if err == nil {
		err = s.d.Auth.RevokeOthers(p.User.ID, token(r))
	}
	if err != nil { // the factor is gone; the clean-up that follows it is not done and the person is told
		writeInternal(w, err)
		return false
	}
	return true
}

// DELETE /api/account/totp
func (s *Server) totpRemove(w http.ResponseWriter, r *http.Request) {
	p, ok := s.self(w, r)
	if !ok || !s.needReauth(w, r) {
		return
	}
	s.factorMu.Lock()
	defer s.factorMu.Unlock()
	f, err := s.d.Auth.FactorsOf(p.User.ID)
	if err != nil {
		writeInternal(w, err)
		return
	}
	if f.TOTP && !s.lastFactorGuard(w, p, 1) {
		return
	}
	if err := s.d.Auth.RemoveTOTP(p.User.ID); err != nil {
		fail(w, err)
		return
	}
	if !s.afterRemoval(w, r, p, "totp") {
		return
	}
	w.WriteHeader(204)
}

// POST /api/account/recovery-codes -> {recoveryCodes}
func (s *Server) recoveryRegenerate(w http.ResponseWriter, r *http.Request) {
	p, ok := s.self(w, r)
	if !ok {
		return
	}
	has, err := s.d.Auth.HasSecondFactorErr(p.User.ID)
	if err != nil {
		writeInternal(w, err)
		return
	}
	if !has {
		writeErr(w, 409, "no_second_factor", nil)
		return
	}
	if !s.needReauth(w, r) {
		return
	}
	codes, err := s.d.Auth.NewRecoveryCodes(p.User.ID)
	if err != nil {
		fail(w, err)
		return
	}
	s.audit(r, audit.RecoveryRegenerate, "", p.User.Username, "")
	writeJSON(w, 200, map[string]any{"recoveryCodes": codes})
}

// POST /api/account/passkeys/begin {name} -> WebAuthn creation options
func (s *Server) passkeyBegin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &in) {
		return
	}
	p, ok := s.self(w, r)
	if !ok || !s.needReauth(w, r) {
		return
	}
	if s.enrolled(w, p) {
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "Passkey"
	}
	if len(name) > 64 || auth.CheckDisplayName(name) != nil {
		writeErr(w, 400, "bad_request", map[string]string{"field": "name"})
		return
	}
	pk, err := s.passkeySvc()
	if err != nil {
		writeErr(w, 409, "no_public_url", nil)
		return
	}
	keys, err := s.d.Auth.Passkeys(p.User.ID)
	if err != nil {
		writeInternal(w, err)
		return
	}
	if len(keys) >= auth.MaxPasskeys {
		writeErr(w, 409, "too_many_passkeys", nil)
		return
	}
	creds, cerr := s.credsOf(p.User.ID)
	if cerr != nil {
		writeInternal(w, cerr)
		return
	}
	opts, sd, err := pk.BeginRegistration(accountOf(p.User), creds)
	if err != nil {
		fail(w, err)
		return
	}
	s.ceremonies.put("reg:"+token(r), ceremony{userID: p.User.ID, name: name, session: sd}, s.now())
	writeJSON(w, 200, opts)
}

// POST /api/account/passkeys/finish: the body is the browser's answer -> {id, recoveryCodes?}
func (s *Server) passkeyFinish(w http.ResponseWriter, r *http.Request) {
	limitBody(w, r)
	p, ok := s.self(w, r)
	if !ok {
		return
	}
	cer, ok := s.ceremonies.take("reg:"+token(r), s.now())
	pk, err := s.passkeySvc()
	if !ok || err != nil || cer.userID != p.User.ID {
		writeErr(w, 400, "bad_request", map[string]string{"field": "ceremony"})
		return
	}
	creds, cerr := s.credsOf(p.User.ID)
	if cerr != nil {
		writeInternal(w, cerr)
		return
	}
	cred, err := pk.FinishRegistration(accountOf(p.User), creds, *cer.session, r)
	if err != nil {
		writeErr(w, 400, "invalid_passkey", nil)
		return
	}
	s.factorMu.Lock() // see totpConfirm
	defer s.factorMu.Unlock()
	if s.enrolled(w, p) {
		return
	}
	raw, _ := json.Marshal(cred)
	had, err := s.d.Auth.HasSecondFactorErr(p.User.ID)
	if err != nil {
		writeInternal(w, err)
		return
	}
	id, err := s.d.Auth.AddPasskey(p.User.ID, cer.name, credID(cred), string(raw))
	switch {
	case errors.Is(err, auth.ErrTooManyKeys):
		writeErr(w, 409, "too_many_passkeys", nil)
		return
	case store.Unavailable(err):
		writeInternal(w, err)
		return
	case err != nil:
		writeErr(w, 409, "passkey_exists", nil)
		return
	}
	s.audit(r, audit.PasskeyAdd, "", p.User.Username, cer.name)
	s.firstFactor(w, r, p, had, "passkey "+cer.name, 201, map[string]any{"id": id})
}

func (s *Server) passkeyID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, 404, "not_found", nil)
		return 0, false
	}
	return id, true
}

// PATCH /api/account/passkeys/{id} {name}
func (s *Server) passkeyRename(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &in) {
		return
	}
	p, ok := s.self(w, r)
	id, ok2 := s.passkeyID(w, r)
	if !ok || !ok2 {
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 64 || auth.CheckDisplayName(name) != nil {
		writeErr(w, 400, "bad_request", map[string]string{"field": "name"})
		return
	}
	renamed, err := s.d.Auth.RenamePasskey(p.User.ID, id, name)
	if err != nil {
		writeInternal(w, err)
		return
	}
	if !renamed {
		writeErr(w, 404, "not_found", nil)
		return
	}
	s.audit(r, audit.PasskeyRename, "", p.User.Username, name)
	w.WriteHeader(204)
}

// DELETE /api/account/passkeys/{id}
func (s *Server) passkeyRemove(w http.ResponseWriter, r *http.Request) {
	p, ok := s.self(w, r)
	id, ok2 := s.passkeyID(w, r)
	if !ok || !ok2 || !s.needReauth(w, r) {
		return
	}
	s.factorMu.Lock()
	defer s.factorMu.Unlock()
	if !s.lastFactorGuard(w, p, 1) {
		return
	}
	removed, err := s.d.Auth.RemovePasskey(p.User.ID, id)
	if err != nil {
		writeInternal(w, err)
		return
	}
	if !removed {
		writeErr(w, 404, "not_found", nil)
		return
	}
	if !s.afterRemoval(w, r, p, fmt.Sprintf("passkey %d", id)) {
		return
	}
	s.audit(r, audit.PasskeyRemove, "", p.User.Username, strconv.FormatInt(id, 10))
	w.WriteHeader(204)
}

// PUT /api/account/passkey-login {enabled}
func (s *Server) passkeyLoginSwitch(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if !decode(w, r, &in) {
		return
	}
	p, ok := s.self(w, r)
	if !ok || !s.needReauth(w, r) {
		return
	}
	if err := s.d.Auth.SetPasskeyLogin(p.User.ID, in.Enabled); err != nil {
		writeErr(w, 409, "no_passkey", nil)
		return
	}
	s.audit(r, audit.PasskeyLoginSet, "", p.User.Username, strconv.FormatBool(in.Enabled))
	w.WriteHeader(204)
}

// POST /api/account/reauth {method: password|totp|recovery, value}
func (s *Server) reauth(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Method string `json:"method"`
		Value  string `json:"value"`
	}
	if !decode(w, r, &in) {
		return
	}
	if _, ok := s.self(w, r); !ok {
		return
	}
	if len(in.Value) > auth.MaxPasswordLen+8 {
		writeErr(w, 400, "bad_request", map[string]string{"field": "value"})
		return
	}
	switch err := s.d.Auth.Reauth(r.Context(), token(r), s.clientIP(r), in.Method, in.Value); {
	case err == nil:
		w.WriteHeader(204)
	case errors.Is(err, auth.ErrBadCode):
		writeErr(w, 401, "invalid_code", nil)
	case errors.Is(err, auth.ErrThrottled):
		writeErr(w, 429, "too_many_attempts", nil)
	case errors.Is(err, auth.ErrSecondLocked):
		s.secondLockedAnswer(w, s.pr(r).User.ID)
	case errors.Is(err, auth.ErrNoFactor):
		writeErr(w, 409, "reauth_method", nil)
	default:
		fail(w, err)
	}
}

// POST /api/account/reauth/passkey/begin and /finish
func (s *Server) reauthPasskeyBegin(w http.ResponseWriter, r *http.Request) {
	p, ok := s.self(w, r)
	if !ok {
		return
	}
	pk, err := s.passkeySvc()
	creds, cerr := s.credsOf(p.User.ID)
	if cerr != nil {
		writeInternal(w, cerr)
		return
	}
	if err != nil || len(creds) == 0 {
		writeErr(w, 409, "no_passkey", nil)
		return
	}
	opts, sd, err := pk.BeginLogin(accountOf(p.User), creds)
	if err != nil {
		fail(w, err)
		return
	}
	s.ceremonies.put("reauth:"+token(r), ceremony{userID: p.User.ID, session: sd}, s.now())
	writeJSON(w, 200, opts)
}

func (s *Server) reauthPasskeyFinish(w http.ResponseWriter, r *http.Request) {
	limitBody(w, r)
	p, ok := s.self(w, r)
	if !ok {
		return
	}
	cer, ok := s.ceremonies.take("reauth:"+token(r), s.now())
	pk, err := s.passkeySvc()
	if !ok || err != nil || cer.userID != p.User.ID {
		writeErr(w, 401, "invalid_code", nil)
		return
	}
	creds, cerr := s.credsOf(p.User.ID)
	if cerr != nil {
		writeInternal(w, cerr)
		return
	}
	cred, err := pk.FinishLogin(accountOf(p.User), creds, *cer.session, r)
	if err != nil {
		writeErr(w, 401, "invalid_code", nil)
		return
	}
	if b, err := json.Marshal(cred); err == nil {
		logFailed("store the sign counter of a passkey", s.d.Auth.SavePasskeyUse(p.User.ID, credID(cred), string(b)))
	}
	if err := s.d.Auth.MarkFreshAfterPasskey(token(r)); err != nil { // never "confirmed" when it is not
		fail(w, err)
		return
	}
	w.WriteHeader(204)
}

// ---- sessions of the account ----

type sessionBody struct {
	ID        string    `json:"id"`
	Method    string    `json:"method"`
	Stage     string    `json:"stage"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
	Current   bool      `json:"current"`
}

// GET /api/account/sessions
func (s *Server) accountSessions(w http.ResponseWriter, r *http.Request) {
	p := s.pr(r)
	cur, _ := s.d.Auth.SessionOf(token(r))
	list, err := s.d.Auth.SessionsOf(p.User.ID)
	if err != nil {
		writeInternal(w, err)
		return
	}
	out := []sessionBody{}
	for _, i := range list {
		out = append(out, sessionBody{i.SID, i.Method, i.Stage, i.CreatedAt, i.ExpiresAt, i.SID == cur.SID})
	}
	writeJSON(w, 200, out)
}

// DELETE /api/account/sessions/{id}: sign one session out (the current one is the logout)
func (s *Server) accountSessionRevoke(w http.ResponseWriter, r *http.Request) {
	p := s.pr(r)
	// ending another session needs a fresh check: a stolen cookie could otherwise keep signing the owner out
	if cur, _ := s.d.Auth.SessionOf(token(r)); cur.SID != r.PathValue("id") && !s.needFresh(w, r) {
		return
	}
	revoked, err := s.d.Auth.RevokeSession(p.User.ID, r.PathValue("id"))
	if err != nil {
		writeInternal(w, err)
		return
	}
	if !revoked {
		writeErr(w, 404, "not_found", nil)
		return
	}
	s.audit(r, audit.SessionRevoke, "", p.User.Username, "one")
	w.WriteHeader(204)
}

// DELETE /api/account/sessions: sign every other session out
func (s *Server) accountSessionsRevokeOthers(w http.ResponseWriter, r *http.Request) {
	p := s.pr(r)
	if !s.needFresh(w, r) {
		return
	}
	if err := s.d.Auth.RevokeOthers(p.User.ID, token(r)); err != nil {
		writeInternal(w, err)
		return
	}
	s.audit(r, audit.SessionRevoke, "", p.User.Username, "all others")
	w.WriteHeader(204)
}

// ---- reset by an admin ----

// DELETE /api/users/{id}/two-factor: users.manage; the grant ceiling applies (the actor holds everything the account's
// bindings grant), never one's own account (the account page, with a fresh check, is the way), ends the sessions.
func (s *Server) resetTwoFactor(w http.ResponseWriter, r *http.Request) {
	unlock, ok := s.lockAdmin(w, r, rbac.UsersManage)
	if !ok {
		return
	}
	defer unlock()
	if !s.needFresh(w, r) { // creates or widens access: a stolen cookie is not enough, the person checks again
		return
	}
	u, ok := s.manageable(w, r)
	if !ok {
		return
	}
	if u.ID == s.pr(r).User.ID {
		s.denied(r, rbac.UsersManage, "")
		writeErr(w, 403, "forbidden", map[string]string{"reason": "self"})
		return
	}
	if err := s.d.Auth.ResetTwoFactor(u.ID); err != nil {
		fail(w, err)
		return
	}
	s.audit(r, audit.TwoFactorReset, "", u.Username, "")
	w.WriteHeader(204)
}

var _ = passkey.ErrUnavailable
