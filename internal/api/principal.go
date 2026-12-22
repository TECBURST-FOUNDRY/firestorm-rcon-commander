// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// sessionRequest authenticates a request by its session cookie and returns it with the principal in its context
// (nil when the answer was written: 401). The returned func releases the session watcher.
func (s *Server) sessionRequest(w http.ResponseWriter, r *http.Request) (*http.Request, func()) {
	c, err := r.Cookie(CookieName)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", nil)
		return nil, nil
	}
	// A database that does not answer is 503, not 401: the UI ends the session on a 401, and the session is fine.
	u, ok, err := s.d.Auth.UserOfErr(c.Value)
	if err != nil {
		writeInternal(w, err)
		return nil, nil
	}
	info, ok2, err := s.d.Auth.SessionOfErr(c.Value)
	if err != nil {
		writeInternal(w, err)
		return nil, nil
	}
	if !ok || !ok2 {
		writeErr(w, http.StatusUnauthorized, "unauthorized", nil)
		return nil, nil
	}
	// The request context ends when this session is revoked or expires, so open streams do not outlive it.
	ctx, release, ok, err := s.d.Auth.WatchErr(r.Context(), c.Value)
	if err != nil { // the third and fourth lookup of the session: also 503, not a logout
		writeInternal(w, err)
		return nil, nil
	}
	if !ok {
		release()
		writeErr(w, http.StatusUnauthorized, "unauthorized", nil)
		return nil, nil
	}
	p := &prin{User: u, Stage: info.Stage, Actor: u.Username}
	if info.Stage == auth.StageEnrol {
		// an enrolment-only session holds nothing at all: a route that was flagged for it by mistake still grants nothing
		p.Principal = rbac.NewPrincipal(u.ID, u.Username, nil, s.d.RBAC.Role)
	} else {
		p.Principal = s.d.RBAC.Principal(u.ID, u.Username)
	}
	ctx = context.WithValue(ctx, ctxKey{}, c.Value)
	ctx = context.WithValue(ctx, prinKey{}, p)
	return r.WithContext(ctx), release
}

// isBearer says whether an Authorization header selects the token path: only the Bearer scheme does. Another scheme
// (HTTP Basic from a reverse proxy that forwards it) is none of ours and is ignored; the cookie decides.
func isBearer(h string) bool {
	scheme, _, _ := strings.Cut(strings.TrimSpace(h), " ")
	return strings.EqualFold(scheme, "bearer")
}

// bearerSecret reads "Bearer <secret>" (the scheme is case-insensitive).
func bearerSecret(h string) (string, bool) {
	scheme, secret, ok := strings.Cut(strings.TrimSpace(h), " ")
	if !ok || !strings.EqualFold(scheme, "bearer") {
		return "", false
	}
	secret = strings.TrimSpace(secret)
	return secret, secret != ""
}

// tokenLabel is how a token appears as the actor of an audit row or the moderation log: its name and its owner.
func (s *Server) tokenLabel(t auth.Token) string {
	owner := "service"
	if t.OwnerID != "" {
		owner = t.OwnerID
		if u, ok := s.d.Auth.UserByID(t.OwnerID); ok {
			owner = u.Username
		}
	}
	return "token:" + t.Name + " (" + owner + ")"
}

// bearer authenticates a request by API token. Whatever is wrong with the token is 401, and the cookie is not looked
// at.
func (s *Server) bearer(w http.ResponseWriter, r *http.Request, header string) (*http.Request, func()) {
	secret, ok := bearerSecret(header)
	var t auth.Token
	if ok {
		var err error
		t, ok, err = s.d.Auth.TokenOf(secret)
		if err != nil {
			writeInternal(w, err)
			return nil, nil
		}
	}
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized", nil)
		return nil, nil
	}
	ctx, release := s.d.Auth.WatchToken(r.Context(), t)
	label := s.tokenLabel(t)
	p := &prin{Principal: s.d.RBAC.TokenPrincipal(t.ID, label, t.OwnerID), User: auth.User{ID: "token:" + t.ID, Username: label},
		Stage: auth.StageFull, Actor: label, Token: &t}
	ctx = context.WithValue(ctx, prinKey{}, p)
	return r.WithContext(ctx), release
}

// principalNow re-derives the grants of the request's principal (a stream compares them with those it opened with).
func (s *Server) principalNow(p *prin) *rbac.Principal {
	if p.Token != nil {
		return s.d.RBAC.TokenPrincipal(p.Token.ID, p.Actor, p.Token.OwnerID)
	}
	if p.Stage == auth.StageEnrol {
		return rbac.NewPrincipal(p.User.ID, p.User.Username, nil, s.d.RBAC.Role)
	}
	return s.d.RBAC.Principal(p.User.ID, p.User.Username)
}

// streamLive says whether an open stream may go on: its session or token is live and the principal's grants are those
// the stream was opened with.
func (s *Server) streamLive(r *http.Request) bool {
	p := s.pr(r)
	if p.Token != nil {
		t, ok, err := s.d.Auth.TokenByID(p.Token.ID)
		if err != nil || !ok || !t.Live(s.now()) {
			return false // a stream the database cannot vouch for ends; the client opens it again
		}
		if usable, err := s.d.Auth.TokenUsable(t); err != nil || !usable {
			return false
		}
	} else if !s.d.Auth.Valid(token(r)) {
		return false
	}
	return s.principalNow(p).Signature() == p.Principal.Signature()
}
