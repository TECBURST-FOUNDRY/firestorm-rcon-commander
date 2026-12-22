// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/boundedmap"
)

// guessWindow, inviteMaxFails and setupMaxFails bound guessing of invite tokens
// and of the setup code: failures per client (IPv4 address or IPv6 /64) in one
// window. There is deliberately no counter over all clients: it would let
// anyone with a few addresses lock the owner out of the first-run setup and
// every invitee out of their link.
const (
	guessWindow    = 10 * time.Minute
	inviteMaxFails = 20
	setupMaxFails  = 10
)

// failLimiter counts failed guesses per client in a bounded, expiring map. It
// never sleeps: a client over its limit is refused before anything is checked.
//
// The map evicts the oldest entries first, so a client that fills it can reset
// the counters of others. That is acceptable HERE only because what is guessed
// has 256 bits (invite token) or about 99 bits (setup code): the limit is a
// courtesy against noise, not what makes guessing infeasible. Never use this
// limiter, or a map that evicts, to throttle passwords; those counters are the
// fixed slot tables of the auth package.
type failLimiter struct {
	mu  sync.Mutex
	m   *boundedmap.Map[int]
	max int
}

func newFailLimiter(max int) *failLimiter {
	return &failLimiter{m: boundedmap.New[int](auth.MaxTracked, guessWindow), max: max}
}

func (l *failLimiter) blocked(client string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	n, ok := l.m.Get(client, now)
	return ok && *n >= l.max
}

func (l *failLimiter) fail(client string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	*l.m.Put(client, now)++
}

// startSession sets the session cookie and the device cookie of a user who
// just got a session without the login form (invite, setup).
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, res auth.LoginResult) {
	ttl := auth.SessionTTL
	if res.Stage == auth.StageEnrol {
		ttl = auth.EnrolTTL
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: res.Token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: int(ttl / time.Second), Secure: s.secure(r)})
	if res.Device != "" {
		s.setDevice(w, r, res.User.Username, res.Device)
	}
}

func (s *Server) refuseGuesser(w http.ResponseWriter, r *http.Request, l *failLimiter) (client string, refused bool) {
	client = auth.ClientKey(s.clientIP(r))
	if l.blocked(client, s.now()) {
		writeErr(w, 429, "too_many_attempts", nil)
		return client, true
	}
	return client, false
}

// inviteLookup tells the invitee who the link is for.
func (s *Server) inviteLookup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &in) {
		return
	}
	client, refused := s.refuseGuesser(w, r, s.inviteGuess)
	if refused {
		return
	}
	u, inv, err := s.d.Auth.LookupInvite(in.Token, s.inviteGate)
	if err != nil {
		if !errors.Is(err, auth.ErrInviteInvalid) { // the database did not answer: no verdict, not a guess
			writeInternal(w, err)
			return
		}
		s.inviteGuess.fail(client, s.now())
		writeErr(w, 404, "invite_invalid", nil)
		return
	}
	writeJSON(w, 200, map[string]any{"username": u.Username, "displayName": u.DisplayName, "expiresAt": inv.ExpiresAt})
}

// inviteAccept sets the password and logs the invitee in.
func (s *Server) inviteAccept(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	client, refused := s.refuseGuesser(w, r, s.inviteGuess)
	if refused {
		return
	}
	res, err := s.d.Auth.AcceptInvite(r.Context(), in.Token, in.Password, s.inviteGate)
	switch {
	case errors.Is(err, auth.ErrInviteInvalid):
		s.inviteGuess.fail(client, s.now())
		writeErr(w, 404, "invite_invalid", nil)
	case errors.Is(err, auth.ErrWeak), errors.Is(err, auth.ErrTooLong):
		writeErr(w, 400, "bad_request", map[string]string{"field": "password"})
	case err != nil:
		if r.Context().Err() == nil {
			fail(w, err)
		}
	default:
		s.d.Audit.Add(audit.Entry{ActorID: res.User.ID, Actor: res.User.Username, Action: audit.InviteAccept, Target: res.User.Username})
		if res.Token == "" { // the account has a second factor: it logs in with the new password
			writeJSON(w, 200, map[string]any{"loginRequired": true})
			return
		}
		s.startSession(w, r, res)
		w.WriteHeader(204)
	}
}

// setupStatus says the first-run setup is open; once a user exists the route
// answers like any unknown one.
func (s *Server) setupStatus(w http.ResponseWriter, r *http.Request) {
	open, err := s.d.Auth.SetupOpenErr()
	if err != nil { // "closed" would be a guess: the page shows an error, not a login for an install that has no user
		writeInternal(w, err)
		return
	}
	if !open {
		writeErr(w, 404, "not_found", nil)
		return
	}
	writeJSON(w, 200, map[string]any{"required": true})
}

func (s *Server) setupComplete(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code        string `json:"code"`
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
		Password    string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	open, err := s.d.Auth.SetupOpenErr()
	if err != nil {
		writeInternal(w, err)
		return
	}
	if !open {
		writeErr(w, 404, "not_found", nil)
		return
	}
	client, refused := s.refuseGuesser(w, r, s.setupGuess)
	if refused {
		return
	}
	res, err := s.d.Auth.CompleteSetup(in.Code, strings.TrimSpace(in.Username), in.DisplayName, in.Password)
	switch {
	case errors.Is(err, auth.ErrSetupClosed):
		writeErr(w, 404, "not_found", nil)
	case errors.Is(err, auth.ErrSetupCode):
		s.setupGuess.fail(client, s.now())
		writeErr(w, 403, "invalid_setup_code", nil)
	case err != nil:
		failAdmin(w, err)
	default:
		if err := s.d.RBAC.Reload(); err != nil {
			fail(w, err)
			return
		}
		s.d.Audit.Add(audit.Entry{ActorID: res.User.ID, Actor: res.User.Username, Action: audit.SetupComplete, Target: res.User.Username})
		s.startSession(w, r, res)
		w.WriteHeader(204)
	}
}
