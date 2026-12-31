// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/auth"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/fleet"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/instance"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/updates"
)

func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { writeErr(w, 404, "not_found", nil) })
	pub := decl{Public: true}
	sess := decl{Session: true}
	// sessEnrol: also for an enrolment-only session (a login that must still enrol a second factor)
	sessEnrol := decl{Session: true, Enrol: true}
	path := func(p rbac.Perm, note string) decl { return decl{Perm: p, Scope: scopePath, Note: note} }
	global := func(p rbac.Perm) decl { return decl{Perm: p, Scope: scopeNone} }
	filtered := func(p rbac.Perm, note string) decl { return decl{Perm: p, Scope: scopeFiltered, Note: note} }

	s.route("GET /api/health", pub, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "version": s.d.Version, "sourceUrl": s.d.SourceURL})
	})
	s.route("POST /api/auth/login", pub, s.login)
	// public: the invitee has no account session yet; the first-run setup has no user yet. The token and the code travel in
	// the body, never in the URL, so these routes have no path parameters.
	s.route("POST /api/invite/lookup", pub, s.inviteLookup)
	s.route("POST /api/invite/accept", pub, s.inviteAccept)
	s.route("GET /api/setup", pub, s.setupStatus)
	s.route("POST /api/setup", pub, s.setupComplete)
	// provider login: a plain link starts it, the provider sends the browser back to the callback of that provider
	// (the provider is in the path so a callback at another provider's path is refused: the IdP mix-up)
	s.route("GET /api/auth/providers", pub, s.loginProviders)
	s.route("GET /api/auth/start", pub, s.providerStart)
	s.route("GET /api/auth/callback/{provider}", pub, s.providerCallback)
	// second step of a login (the ticket cookie from the password step) and passwordless sign-in with a passkey
	s.route("POST /api/auth/2fa", pub, s.secondStep)
	s.route("POST /api/auth/2fa/passkey/begin", pub, s.secondStepPasskeyBegin)
	s.route("POST /api/auth/2fa/passkey/finish", pub, s.secondStepPasskeyFinish)
	s.route("POST /api/auth/passkey/begin", pub, s.passkeyLoginBegin)
	s.route("POST /api/auth/passkey/finish", pub, s.passkeyLoginFinish)
	s.route("POST /api/auth/logout", sessEnrol, s.logout)
	s.route("GET /api/auth/me", decl{Session: true, Enrol: true, Token: true}, s.me)
	s.route("POST /api/auth/password", sess, s.password)
	// the account's own security: second factor, passkeys, recovery codes, sessions (a person at a session only,
	// never a token)
	s.route("GET /api/account/security", sessEnrol, s.accountSecurity)
	s.route("POST /api/account/reauth", sessEnrol, s.reauth)
	s.route("POST /api/account/reauth/passkey/begin", sessEnrol, s.reauthPasskeyBegin)
	s.route("POST /api/account/reauth/passkey/finish", sessEnrol, s.reauthPasskeyFinish)
	s.route("POST /api/account/totp", sessEnrol, s.totpBegin)
	s.route("POST /api/account/totp/confirm", sessEnrol, s.totpConfirm)
	s.route("DELETE /api/account/totp", sess, s.totpRemove)
	s.route("POST /api/account/recovery-codes", sess, s.recoveryRegenerate)
	s.route("POST /api/account/passkeys/begin", sessEnrol, s.passkeyBegin)
	s.route("POST /api/account/passkeys/finish", sessEnrol, s.passkeyFinish)
	s.route("PATCH /api/account/passkeys/{id}", sess, s.passkeyRename)
	s.route("DELETE /api/account/passkeys/{id}", sess, s.passkeyRemove)
	s.route("PUT /api/account/passkey-login", sess, s.passkeyLoginSwitch)
	s.route("GET /api/account/sessions", sess, s.accountSessions)
	s.route("DELETE /api/account/sessions/{id}", sess, s.accountSessionRevoke)
	s.route("DELETE /api/account/sessions", sess, s.accountSessionsRevokeOthers)
	// API tokens: own tokens for any account, service tokens for rbac.manage, tokens of others for auth.manage
	s.route("GET /api/tokens", sess, s.listTokens)
	s.route("GET /api/tokens/options", sess, s.tokenOptions)
	s.route("POST /api/tokens", sess, s.createToken)
	s.route("DELETE /api/tokens/{id}", sess, s.revokeToken)

	s.route("GET /api/servers", filtered(rbac.ServersView, "only servers with servers.view; identifiers redacted"), s.listServers)
	s.route("POST /api/servers", global(rbac.ServersCreate), s.createServer)
	s.route("GET /api/events", filtered(rbac.ServersView, "fleet events of visible servers; ?server= needs servers.view on it; line events need log.view; identifiers redacted"), s.events)
	s.route("GET /api/servers/{id}", path(rbac.ServersView, "identifiers redacted"), s.withServer(s.getServer))
	s.route("PATCH /api/servers/{id}", path(rbac.ServersView, "per field present, whatever its value: host/rconPort/password/passwordFile/runtime/unit/userUnit need servers.connection, updateCommand servers.update_command, tags servers.tags, autoUpdateWhenEmpty server.update, name/gamePort server.settings"), s.patchServer)
	s.route("DELETE /api/servers/{id}", global(rbac.ServersDelete), s.deleteServer)
	s.route("GET /api/servers/{id}/log", path(rbac.LogView, "lines redacted without players.view_identifiers"), s.withServer(s.logStream))
	s.route("GET /api/servers/{id}/stream", path(rbac.ServersView, "identifiers redacted"), s.withServer(s.detailStream))
	s.route("POST /api/servers/{id}/actions", path(rbac.ServersView, "per action: kick/forcekick/revokeadmin players.kick; makeadmin console.run; mute/unmute players.mute; kill/team/spectate/unspectate players.manage; warn/message/adminmessage players.message; say/announce chat.send; changemap/endmap/swapteams map.manage; announce reaches only servers with chat.send"), s.withServer(s.actions))
	s.route("POST /api/servers/{id}/console", path(rbac.ConsoleRun, "console.run is only effective with players.view_identifiers"), s.withServer(s.console))
	s.route("GET /api/servers/{id}/commands", path(rbac.ConsoleRun, ""), s.withServer(s.commands))
	s.route("GET /api/servers/{id}/commands/{cmd}", path(rbac.ConsoleRun, ""), s.withServer(s.commandHelp))
	s.route("POST /api/servers/{id}/runtime", path(rbac.ServersView, "per action: start/stop/restart/restart_when_empty server.runtime; update_when_empty server.update; cancel_pending the permission of the pending action"), s.withServer(s.runtimeAction))
	s.route("GET /api/servers/{id}/history", path(rbac.HistoryView, "identifiers redacted; q matches names only without players.view_identifiers"), s.withServer(s.history))
	s.route("GET /api/history", filtered(rbac.HistoryView, "only servers with history.view; identifiers redacted per server"), s.historyAll)
	s.route("GET /api/history/shared", filtered(rbac.HistoryView, "only servers with history.view; a computer's identifiers redacted unless readable on every server shown"), s.historyShared)
	s.route("GET /api/servers/{id}/names", path(rbac.HistoryView, "other names only from servers with history.view; no identifiers"), s.withServer(s.otherNames))
	s.route("POST /api/servers/{id}/players/{playerId}/ban", path(rbac.PlayersBan, "players.ban on every server of the reach; announce reaches only servers with chat.send"), s.withServer(s.banPlayer))

	s.route("GET /api/bans", filtered(rbac.BansView, "bans whose reach covers a server with bans.view; identifiers redacted"), s.listBans)
	s.route("POST /api/bans", decl{Perm: rbac.PlayersBan, Scope: scopeBody, Note: "players.ban on every server of the reach; sessionId resolves identifiers on the server (needs history.view of that session's server); announce reaches only servers with chat.send"}, s.createBan)
	s.route("DELETE /api/bans/{id}", decl{Perm: rbac.BansLift, Scope: scopeBan, Note: "bans.lift on the whole reach of the ban"}, s.deleteBan)

	// users, roles, bindings, access check and audit (the {id} of these routes is a user, role, or binding id, not a server)
	users := func(note string) decl { return decl{Perm: rbac.UsersManage, Scope: scopeNone, Note: note} }
	s.route("GET /api/users", users(""), s.listUsers)
	s.route("POST /api/users", users("bindings in the body also need rbac.manage and the grant ceiling"), s.createUser)
	s.route("GET /api/users/{id}", users(""), s.getUser)
	s.route("PATCH /api/users/{id}", users("grant ceiling over the user's bindings; lockout rule on disabling"), s.patchUser)
	s.route("DELETE /api/users/{id}", users("grant ceiling over the user's bindings; lockout rule"), s.deleteUser)
	s.route("POST /api/users/{id}/invite", users("grant ceiling over the user's bindings"), s.inviteUser)
	s.route("DELETE /api/users/{id}/invite", users("grant ceiling over the user's bindings"), s.revokeInvite)
	s.route("DELETE /api/users/{id}/two-factor", users("reset of the second factor: grant ceiling over the user's bindings, never one's own account; ends its sessions"), s.resetTwoFactor)
	s.route("POST /api/users/{id}/bindings", global(rbac.RBACManage), s.addBinding)
	s.route("DELETE /api/bindings/{id}", global(rbac.RBACManage), s.removeBinding)
	s.route("GET /api/roles", global(rbac.RBACManage), s.listRoles)
	s.route("POST /api/roles", global(rbac.RBACManage), s.createRole)
	s.route("PATCH /api/roles/{id}", global(rbac.RBACManage), s.patchRole)
	s.route("DELETE /api/roles/{id}", global(rbac.RBACManage), s.deleteRole)
	s.route("GET /api/access/check", global(rbac.RBACManage), s.checkAccess)
	s.route("GET /api/access/targets", global(rbac.RBACManage), s.accessTargets)
	s.route("GET /api/audit", filtered(rbac.AuditView, "server rows only of servers with audit.view and servers.view; global rows and rows of deleted servers need audit.view on all servers; identifiers redacted per row's server"), s.auditLog)

	// login providers (auth.manage, global-only), group bindings (rbac.manage)
	s.route("GET /api/providers", global(rbac.AuthManage), s.listProviders)
	s.route("POST /api/providers", global(rbac.AuthManage), s.createProvider)
	s.route("GET /api/providers/test-result", global(rbac.AuthManage), s.testResult)
	s.route("PATCH /api/providers/{id}", global(rbac.AuthManage), s.patchProvider)
	s.route("DELETE /api/providers/{id}", global(rbac.AuthManage), s.deleteProvider)
	s.route("POST /api/providers/{id}/test", global(rbac.AuthManage), s.testProvider)
	s.route("PUT /api/auth/local-login", global(rbac.AuthManage), s.putLocalLogin)
	s.route("GET /api/group-bindings", global(rbac.RBACManage), s.listGroupBindings)
	s.route("POST /api/group-bindings", global(rbac.RBACManage), s.addGroupBinding)

	// configuration file (auth.manage, global-only)
	s.route("GET /api/config", global(rbac.AuthManage), s.configGet)
	s.route("POST /api/config/validate", global(rbac.AuthManage), s.configValidate)
	s.route("PUT /api/config", global(rbac.AuthManage), s.configSet)
	s.route("POST /api/config/reload", global(rbac.AuthManage), s.configReload)
	s.route("POST /api/config/host-mode", global(rbac.AuthManage), s.configHostMode)
	s.route("GET /api/config/export", global(rbac.AuthManage), s.configExport)
	s.route("PUT /api/config/retention", global(rbac.AuthManage), s.configRetention)

	s.route("GET /api/updates", decl{Perm: rbac.ServerUpdate, Scope: scopeAny, Note: "only servers with servers.view"}, s.updatesStatus)
	s.route("POST /api/updates/check", decl{Perm: rbac.ServerUpdate, Scope: scopeAny, Note: "only servers with servers.view"}, s.updatesCheck)
}

func (s *Server) updatesStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.visibleUpdates(r, s.d.Updates.Status()))
}

func (s *Server) updatesCheck(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	s.audit(r, audit.UpdatesCheck, "", "", "")
	writeJSON(w, 200, s.visibleUpdates(r, s.d.Updates.Check(ctx)))
}

func (s *Server) visibleUpdates(r *http.Request, st updates.Status) updates.Status {
	vis := s.visible(r)
	out := []updates.ServerStatus{}
	for _, x := range st.Servers {
		if vis[x.ID] {
			out = append(out, x)
		}
	}
	st.Servers = out
	return st
}

// ---- auth ----

// maxUsername is the longest user name a login may carry: names made before the
// 3 to 32 ASCII rule for new accounts (auth.validUsername) keep working.
const maxUsername = 64

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	// before throttling and audit: a long name must not be stored anywhere
	name := strings.TrimSpace(in.Username)
	if name == "" || len(name) > maxUsername {
		writeErr(w, 400, "bad_request", map[string]string{"field": "username"})
		return
	}
	client := s.clientIP(r)
	// the device cookie of this account; the one name every account shared before the upgrade still counts
	var device string
	legacy := false
	if c, err := r.Cookie(deviceCookieName(name)); err == nil {
		device = c.Value
	} else if c, err := r.Cookie(DeviceCookieName); err == nil {
		device, legacy = c.Value, true
	}
	res, err := s.d.Auth.LoginWith(r.Context(), client, name, in.Password, device)
	// the typed name is data, never an actor; every lock is audited once (with its count), refused attempts not at all
	for _, l := range res.Locks {
		defer s.d.Audit.Add(audit.Entry{Action: audit.LoginLocked, Target: name, Detail: fmt.Sprintf("%s %s locked after %d failures", client, l.Kind, l.Fails)})
	}
	switch {
	case errors.Is(err, auth.ErrThrottled):
		if res.RetryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int((res.RetryAfter+time.Second-1)/time.Second)))
		}
		writeErr(w, 429, "too_many_attempts", nil)
	case errors.Is(err, auth.ErrInvalid):
		s.auditLoginFailed(name, client)
		writeErr(w, 401, "invalid_credentials", nil)
	case err != nil:
		if r.Context().Err() == nil {
			fail(w, err)
		}
	case res.Pending != "":
		// the password was right and a second factor is enrolled: no session, no device cookie, only a ticket that
		// is bound to this browser (cookie) and this client address, valid for five minutes
		f, ferr := s.d.Auth.FactorsOf(res.User.ID)
		if ferr != nil {
			writeInternal(w, ferr)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: TicketCookieName, Value: res.Pending, Path: "/api/auth/", HttpOnly: true,
			SameSite: http.SameSiteStrictMode, MaxAge: int(auth.PendingTTL / time.Second), Secure: s.secure(r)})
		methods := []string{}
		if f.TOTP {
			methods = append(methods, "totp")
		}
		if f.Passkeys > 0 && s.passkeysAvailable() {
			methods = append(methods, "passkey")
		}
		methods = append(methods, "recovery")
		writeJSON(w, 200, map[string]any{"twoFactor": map[string]any{"methods": methods, "expiresIn": int(auth.PendingTTL / time.Second)}})
	default:
		s.d.Audit.Add(audit.Entry{ActorID: res.User.ID, Actor: res.User.Username, Action: audit.Login, Target: client, Detail: loginDetail(res.Stage)})
		ttl := auth.SessionTTL
		if res.Stage == auth.StageEnrol {
			ttl = auth.EnrolTTL
		}
		http.SetCookie(w, &http.Cookie{Name: CookieName, Value: res.Token, Path: "/", HttpOnly: true,
			SameSite: http.SameSiteStrictMode, MaxAge: int(ttl / time.Second),
			Secure: s.secure(r)})
		if res.Device != "" {
			s.setDevice(w, r, name, res.Device)
		}
		if legacy && res.Device == device { // the old shared cookie was this account's: move it to its own name
			http.SetCookie(w, &http.Cookie{Name: DeviceCookieName, Path: "/api/auth/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1, Secure: s.secure(r)})
		}
		w.WriteHeader(204)
	}
}

func loginDetail(stage string) string {
	if stage == auth.StageEnrol {
		return "enrolment only: a role requires two-factor login"
	}
	return ""
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.audit(r, audit.Logout, "", "", "")
	if err := s.d.Auth.Logout(token(r)); err != nil {
		// the session still lives: the cookie stays too, so the person sees that they are not signed out
		writeInternal(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	w.WriteHeader(204)
}

func (s *Server) password(w http.ResponseWriter, r *http.Request) {
	var in struct{ Current, Next string }
	if !decode(w, r, &in) {
		return
	}
	// an account with a second factor proves it too: the password alone (a phished one with a stolen cookie) is not enough
	if p := s.pr(r); p != nil && s.d.Auth.HasSecondFactor(p.User.ID) && !s.needFresh(w, r) {
		return
	}
	device, revoked, err := s.d.Auth.ChangePasswordCounted(token(r), in.Current, in.Next)
	switch {
	case errors.Is(err, auth.ErrThrottled):
		writeErr(w, 429, "too_many_attempts", nil)
	case errors.Is(err, auth.ErrWeak), errors.Is(err, auth.ErrTooLong):
		writeErr(w, 400, "bad_request", map[string]string{"field": "next"})
	case errors.Is(err, auth.ErrInvalid):
		writeErr(w, 400, "invalid_password", nil)
	case err != nil:
		fail(w, err)
	default:
		// the new password retired the device tokens: the caller's browser gets a fresh one
		if p := s.pr(r); p != nil && p.User.Username != "" {
			s.setDevice(w, r, p.User.Username, device)
		}
		s.audit(r, audit.PasswordChange, "", "", fmt.Sprintf("%d API tokens revoked", revoked))
		if revoked > 0 { // the page says how many API tokens ended with the old password
			writeJSON(w, 200, map[string]any{"revokedTokens": revoked})
			return
		}
		w.WriteHeader(204)
	}
}

// ---- fleet ----

func (s *Server) withServer(h func(http.ResponseWriter, *http.Request, *instance.Instance)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		in, ok := s.d.Fleet.Get(r.PathValue("id"))
		if !ok {
			writeErr(w, 404, "not_found", nil)
			return
		}
		h(w, r, in)
	}
}

func (s *Server) listServers(w http.ResponseWriter, r *http.Request) {
	vis := s.visible(r)
	out := []instance.Summary{}
	for _, sum := range s.d.Fleet.List() {
		if vis[sum.ID] {
			out = append(out, sum)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) createServer(w http.ResponseWriter, r *http.Request) {
	var in fleet.Input
	if !decode(w, r, &in) {
		return
	}
	p := s.pr(r)
	if (len(in.Tags) > 0 && !p.Can(rbac.ServersTags, "", nil)) ||
		(in.UpdateCommand != "" && !p.Can(rbac.ServersUpdateCommand, "", nil)) ||
		(in.AutoUpdateWhenEmpty && !s.d.RBAC.All(p.Principal, rbac.ServerUpdate)) ||
		((in.PasswordFile != "" || in.Runtime != "" && in.Runtime != "none") && !p.Can(rbac.ServersConnection, "", nil)) {
		writeErr(w, 403, "forbidden", nil)
		return
	}
	s.adminMu.Lock() // the check of the file's names and the write are one step: a reload cannot slip in between
	defer s.adminMu.Unlock()
	if !s.mayHandOver(w, r, s.fileEntriesOfServer(in.Name, "")) {
		return
	}
	sum, err := s.d.Fleet.Add(in)
	if err != nil {
		s.failFleet(w, r, err)
		return
	}
	s.audit(r, audit.ServerCreate, sum.ID, sum.Name, "")
	if len(in.Tags) > 0 { // a new server with a tag widens every scope on that tag (sessions are judged live)
		s.revokeInvitesOf(s.d.RBAC.TagScopedUsers())
	}
	writeJSON(w, 201, sum)
}

func (s *Server) getServer(w http.ResponseWriter, r *http.Request, in *instance.Instance) {
	id := in.Config().ID
	d := in.Detail()
	if s.seesIdentifiers(r, id) {
		if hasIdentifiers(d) {
			s.openedIdentifiers(r, id, "server")
		}
	} else {
		d = d.Redacted(s.d.Keys)
	}
	if !s.pr(r).Can(rbac.ServersUpdateCommand, "", nil) {
		d = d.WithoutUpdateCommand()
	}
	writeJSON(w, 200, d)
}

// hasIdentifiers reports whether a detail carries any identifier value.
func hasIdentifiers(d instance.Detail) bool {
	for _, p := range d.PlayerList {
		if p.IP != "" || p.HWID != "" || p.UUID != "" || p.SteamID != "" {
			return true
		}
	}
	return false
}

// patchClass says which permissions a patch needs. A field needs its
// permission whenever it is present, whatever its value: an answer that
// differs for an unchanged value would let a caller who may not read the
// field (update command, password file) guess it. The UI sends only what the
// account may change.
type patchClass struct{ connection, updateCommand, tags, update, settings bool }

func classifyPatch(p fleet.Patch) patchClass {
	return patchClass{
		connection: p.Host != nil || p.RconPort != nil || p.Password != nil || p.PasswordFile != nil ||
			p.Runtime != nil || p.Unit != nil || p.UserUnit != nil,
		updateCommand: p.UpdateCommand != nil,
		tags:          p.Tags != nil,
		update:        p.AutoUpdateWhenEmpty != nil, // it runs the update command when the server is empty
		settings:      p.Name != nil || p.GamePort.Set,
	}
}

// failFleet is fail for a server write: a name that collides with a server
// the caller may not see is not confirmed (the same answer as any other
// refused name).
func (s *Server) failFleet(w http.ResponseWriter, r *http.Request, err error) {
	var nt *fleet.NameTakenError
	if errors.As(err, &nt) && !s.can(r, rbac.ServersView, nt.ID) {
		writeErr(w, 400, "invalid_server", map[string]string{"field": "name"})
		return
	}
	fail(w, err)
}

func (s *Server) patchServer(w http.ResponseWriter, r *http.Request) {
	var p fleet.Patch
	if !decode(w, r, &p) {
		return
	}
	id := r.PathValue("id")
	if _, ok := s.d.Fleet.Get(id); !ok {
		writeErr(w, 404, "not_found", nil)
		return
	}
	// Tags, host, port, password and the update command are global-only: they
	// grant access, reach the game server or run programs on the host.
	c := classifyPatch(p)
	pr := s.pr(r).Principal
	deny := func(perm rbac.Perm) {
		s.denied(r, perm, id)
		writeErr(w, 403, "forbidden", nil)
	}
	var changed []string
	for _, n := range []struct {
		on   bool
		perm rbac.Perm
	}{{c.connection, rbac.ServersConnection}, {c.updateCommand, rbac.ServersUpdateCommand}, {c.tags, rbac.ServersTags}} {
		if n.on {
			if !pr.Can(n.perm, "", nil) {
				deny(n.perm)
				return
			}
			changed = append(changed, string(n.perm))
		}
	}
	if c.update {
		if !s.can(r, rbac.ServerUpdate, id) {
			deny(rbac.ServerUpdate)
			return
		}
		changed = append(changed, string(rbac.ServerUpdate))
	}
	if c.settings || len(changed) == 0 {
		if !s.can(r, rbac.ServerSettings, id) {
			deny(rbac.ServerSettings)
			return
		}
		changed = append(changed, string(rbac.ServerSettings))
	}
	s.adminMu.Lock() // the check of the file's names and the write are one step: a reload cannot slip in between
	defer s.adminMu.Unlock()
	if in, ok := s.d.Fleet.Get(id); ok && p.Name != nil && !strings.EqualFold(strings.TrimSpace(*p.Name), in.Config().Name) &&
		!s.mayHandOver(w, r, s.fileEntriesOfServer(*p.Name, id)) { // a name the file uses is claimed by a rename too
		return
	}
	if in, ok := s.d.Fleet.Get(id); ok && p.Tags != nil && s.d.Fleet.TagsManaged(id) && !fleet.SameTags(in.Config().Tags, *p.Tags) {
		writeManaged(w, "tags")
		return
	}
	sum, err := s.d.Fleet.Update(id, p)
	if err != nil {
		s.failFleet(w, r, err)
		return
	}
	s.audit(r, audit.ServerUpdate, id, sum.Name, strings.Join(changed, ","))
	writeJSON(w, 200, sum)
}

func (s *Server) deleteServer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.d.Fleet.Remove(id); err != nil {
		fail(w, err)
		return
	}
	s.audit(r, audit.ServerDelete, id, id, "")
	w.WriteHeader(204)
}

// ---- one server ----

func (s *Server) actions(w http.ResponseWriter, r *http.Request, in *instance.Instance) {
	var b struct {
		Action   string `json:"action"`
		PlayerID string `json:"playerId"`
		Text     string `json:"text"`
		// what the dialog showed of the player (see instance.PlayerCheck); an API client may leave both out
		PlayerName     string     `json:"playerName"`
		PlayerJoinedAt *time.Time `json:"playerJoinedAt"`
		announceBody
	}
	if !decode(w, r, &b) {
		return
	}
	perm, known := actionPerm[b.Action]
	if !known {
		writeErr(w, 400, "unknown_action", nil)
		return
	}
	kind := announceKind[b.Action]
	if b.Announce && kind == "" {
		writeErr(w, 400, "bad_request", map[string]string{"field": "announce"})
		return
	}
	id := in.Config().ID
	if !s.can(r, perm, id) {
		s.denied(r, perm, id)
		writeErr(w, 403, "forbidden", nil)
		return
	}
	// nobody may get these rights because a player number changed hands, so here the name is not optional
	if b.Action == "makeadmin" && strings.TrimSpace(b.PlayerName) == "" {
		writeErr(w, 400, "bad_request", map[string]string{"field": "playerName"})
		return
	}
	if chk := (instance.PlayerCheck{Name: b.PlayerName, JoinedAt: b.PlayerJoinedAt}); b.PlayerID != "" && !chk.Empty() && !in.CheckPlayer(strings.TrimSpace(b.PlayerID), chk) {
		writeErr(w, 409, "player_changed", nil)
		return
	}
	// before the action: a kicked player is gone after it. The list may be one poll behind, so the log must agree on the
	// name; a player who is muted already is not announced again.
	target, tell := in.Player(strings.TrimSpace(b.PlayerID))
	tell = tell && !target.Bot && !(b.Action == "mute" && target.Muted) && in.CheckPlayer(target.ID, instance.PlayerCheck{Name: target.Name})
	ctx, cancel := rconCtx(r)
	defer cancel()
	ctx = instance.WithActor(ctx, s.actor(r))
	out, err := in.Do(ctx, b.Action, b.PlayerID, b.Text)
	if errors.Is(err, instance.ErrTextTooLong) {
		writeErr(w, 400, "bad_request", map[string]string{"field": "text"})
		return
	}
	// The audit row is written whatever the answer: a command whose caller hung up, timed out or got an error may
	// still have taken effect (the protocol has no ids and the game may have run it).
	if instance.Sent(err) {
		who, outcome := b.PlayerID, rconOutcome(err)
		if b.Action == "makeadmin" || b.Action == "revokeadmin" {
			who = strings.TrimSpace(who + " " + instance.Clean(b.PlayerName)) // a number alone does not say later who had these rights
		}
		if err == nil && instance.Refused(out) {
			outcome = "refused by the game"
		}
		s.audit(r, audit.PlayerAction, id, b.Action, joinDetail(who, outcome))
	}
	if err == nil && tell && !instance.Refused(out) {
		s.announce(r, b.announceBody, id, kind, target.Name, b.Text, 0)
	}
	if err != nil {
		s.failRedacted(w, r, id, err)
		return
	}
	if !s.seesIdentifiers(r, id) {
		out = s.d.Keys.RedactLine(out)
	}
	writeJSON(w, 200, map[string]string{"output": out})
}

func (s *Server) console(w http.ResponseWriter, r *http.Request, in *instance.Instance) {
	var b struct {
		Command string `json:"command"`
	}
	if !decode(w, r, &b) {
		return
	}
	ctx, cancel := rconCtx(r)
	defer cancel()
	ctx = instance.WithActor(ctx, s.actor(r))
	out, err := in.Console(ctx, b.Command)
	if instance.Sent(err) { // see actions: audited whatever the answer
		s.audit(r, audit.Console, in.Config().ID, b.Command, rconOutcome(err))
	}
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"output": out})
}

func (s *Server) commands(w http.ResponseWriter, r *http.Request, in *instance.Instance) {
	ctx, cancel := rconCtx(r)
	defer cancel()
	if r.URL.Query().Get("help") == "1" {
		h, err := in.CommandsHelp(ctx)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"commands": h})
		return
	}
	c, err := in.Commands(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"commands": c})
}

func (s *Server) commandHelp(w http.ResponseWriter, r *http.Request, in *instance.Instance) {
	ctx, cancel := rconCtx(r)
	defer cancel()
	h, err := in.HelpFor(ctx, r.PathValue("cmd"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"help": h})
}

func (s *Server) runtimeAction(w http.ResponseWriter, r *http.Request, in *instance.Instance) {
	var b struct {
		Action string `json:"action"`
	}
	if !decode(w, r, &b) {
		return
	}
	id := in.Config().ID
	need := rbac.ServerRuntime
	switch b.Action {
	case "update_when_empty":
		need = rbac.ServerUpdate
	case "cancel_pending":
		if p := in.Summary().Pending; p != nil && p.Kind == "update" {
			need = rbac.ServerUpdate
		}
	}
	if !s.can(r, need, id) {
		s.denied(r, need, id)
		writeErr(w, 403, "forbidden", nil)
		return
	}
	actor := s.actor(r)
	by := instance.Queuer{ID: s.pr(r).User.ID, Name: actor}
	var err error
	done := true
	switch b.Action {
	case "start", "stop", "restart":
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()
		_, err = in.Runtime(instance.WithActor(ctx, actor), b.Action)
	case "restart_when_empty":
		err = in.SetPendingBy(by, "restart")
	case "update_when_empty":
		err = in.SetPendingBy(by, "update")
	case "cancel_pending":
		done, err = in.CancelPendingBy(by)
	default:
		err = instance.ErrUnknownAction
	}
	if errors.Is(err, instance.ErrBusy) {
		writeErr(w, 409, "server_busy", nil)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	if done { // nothing waited: nothing was cancelled
		s.audit(r, audit.Runtime, id, b.Action, "")
	}
	in.Recheck() // an empty server starts a queued action now, after the row that says who queued it
	writeJSON(w, 200, in.Summary())
}

// mayRunQueued says whether the account that queued a restart or update may still do it now: it is not deleted or
// disabled (a token: not revoked or expired, its owner usable) and holds the permission on the server.
func (s *Server) mayRunQueued(serverID, kind, actorID string) (bool, error) {
	if s.d.RBAC.Stale() { // the bindings in memory may miss one or hold one too many: not known
		return false, rbac.ErrStale
	}
	need := rbac.ServerRuntime
	if kind == "update" {
		need = rbac.ServerUpdate
	}
	// what the provider still owes is read before the rights: an answer that comes in between is then seen by them
	owed := func(string) bool { return false }
	if s.d.IDP != nil {
		owed = s.d.IDP.RefreshDue
	}
	var p *rbac.Principal
	var due, unread bool
	if tid, isToken := strings.CutPrefix(actorID, "token:"); isToken {
		t, ok, err := s.d.Auth.TokenByID(tid)
		if err != nil || !ok || !t.Live(s.now()) {
			return false, err
		}
		due = owed(t.OwnerID)
		if ok, err := s.d.Auth.TokenUsable(t); err != nil || !ok {
			return false, err
		}
		p = s.d.RBAC.TokenPrincipal(t.ID, "", t.OwnerID) // no groups: the owner's own bindings limit it
	} else {
		due, unread = owed(actorID), s.d.IDP != nil && s.d.IDP.GroupsUnread(actorID)
		// the rule for the owner of a token is the rule of a session: it could log in, with a second factor if required
		if ok, err := s.d.Auth.TokenUsable(auth.Token{OwnerID: actorID}); err != nil || !ok {
			return false, err
		}
		p = s.d.RBAC.Principal(actorID, "")
	}
	may := s.d.RBAC.Can(p, rbac.ServersView, serverID) && s.d.RBAC.Can(p, need, serverID)
	if due || !may && unread { // due: also when the right is there, the account may be closed by now
		return false, errGroupsUnread
	}
	return may, nil
}

var errGroupsUnread = errors.New("api: the login provider has not answered for the account since the start")

// pageParams reads limit (default 50, max 200) and offset (default 0).
func pageParams(r *http.Request) (limit, offset int) {
	limit, _ = strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ = strconv.Atoi(r.URL.Query().Get("offset"))
	if limit <= 0 {
		limit = history.DefaultLimit
	}
	if limit > history.MaxLimit {
		limit = history.MaxLimit
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

// writePage answers a list with the total of all matches in X-Total-Count.
func writePage(w http.ResponseWriter, v any, total int) {
	w.Header().Set("X-Total-Count", strconv.Itoa(total))
	writeJSON(w, 200, v)
}

func (s *Server) history(w http.ResponseWriter, r *http.Request, in *instance.Instance) {
	limit, offset := pageParams(r)
	id := in.Config().ID
	ident := s.seesIdentifiers(r, id)
	q := history.Query{Server: id, Q: r.URL.Query().Get("q"), Limit: limit, Offset: offset, Allowed: []string{id}}
	if ident {
		q.Identifiers = []string{id}
	}
	rows, total, err := s.d.History.Find(r.Context(), q)
	if err != nil {
		writeInternal(w, err)
		return
	}
	if ident {
		if len(rows) > 0 {
			s.openedIdentifiers(r, id, "history")
		}
	} else {
		rows = s.redactSessions(rows, nil)
	}
	writePage(w, rows, total)
}

// historyScope: the servers whose history the caller may read, those of them where identifiers may be read and matched
// too, and every server with that permission.
func (s *Server) historyScope(r *http.Request) (allowed, both []string, identSet map[string]bool) {
	p := s.pr(r).Principal
	vis := s.visible(r) // lists show only servers with servers.view
	allowed = []string{}
	for _, id := range s.d.RBAC.ServersWith(p, rbac.HistoryView) {
		if vis[id] {
			allowed = append(allowed, id)
		}
	}
	identSet = map[string]bool{}
	for _, id := range s.d.RBAC.ServersWith(p, rbac.PlayersViewIdentifiers) {
		identSet[id] = true
	}
	for _, id := range allowed {
		if identSet[id] {
			both = append(both, id)
		}
	}
	return allowed, both, identSet
}

func (s *Server) historyAll(w http.ResponseWriter, r *http.Request) {
	limit, offset := pageParams(r)
	allowed, both, identSet := s.historyScope(r)
	rows, total, err := s.d.History.Find(r.Context(), history.Query{Q: r.URL.Query().Get("q"), Limit: limit, Offset: offset, Allowed: allowed, Identifiers: both})
	if err != nil {
		writeInternal(w, err)
		return
	}
	opened := map[string]bool{}
	for _, row := range rows {
		if identSet[row.ServerID] && !opened[row.ServerID] {
			opened[row.ServerID] = true
			s.openedIdentifiers(r, row.ServerID, "history")
		}
	}
	writePage(w, s.redactSessions(rows, identSet), total)
}

// redactSessions replaces identifier values by keys in every row whose
// server is not in sees.
func (s *Server) redactSessions(rows []history.Session, sees map[string]bool) []history.Session {
	out := make([]history.Session, len(rows))
	for i, row := range rows {
		out[i] = row
		if !sees[row.ServerID] {
			out[i] = row.Redacted(s.d.Keys)
		}
	}
	return out
}

// failRedacted is fail for game output that may carry identifiers: callers
// without players.view_identifiers get the text of a game error redacted.
func (s *Server) failRedacted(w http.ResponseWriter, r *http.Request, serverID string, err error) {
	var ge *rcon.GameError
	if errors.As(err, &ge) && !s.seesIdentifiers(r, serverID) {
		writeErr(w, 502, "rcon_error", map[string]string{"message": s.d.Keys.RedactLine(ge.Message)})
		return
	}
	fail(w, err)
}

// rconOutcome says in a word what became of an RCON command, for the audit row: "" when the game answered.
func rconOutcome(err error) string {
	var ge *rcon.GameError
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "caller left; the command may still have run"
	case errors.Is(err, rcon.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return "no answer in time; the command may still have run"
	case errors.Is(err, rcon.ErrNotConnected):
		return "not connected"
	case errors.As(err, &ge):
		return "game error"
	}
	return "failed"
}

func joinDetail(a, b string) string {
	if b == "" {
		return a
	}
	if a == "" {
		return b
	}
	return a + "; " + b
}

// actionPerm is the permission of each action of POST /servers/{id}/actions.
var actionPerm = map[string]rbac.Perm{
	"kick": rbac.PlayersKick, "forcekick": rbac.PlayersKick, "revokeadmin": rbac.PlayersKick,
	// an admin in the game may run every RCON command there, so only who has the console may make one
	"makeadmin": rbac.ConsoleRun,
	"mute":      rbac.PlayersMute, "unmute": rbac.PlayersMute,
	"kill": rbac.PlayersManage, "team": rbac.PlayersManage, "spectate": rbac.PlayersManage, "unspectate": rbac.PlayersManage,
	"warn": rbac.PlayersMessage, "message": rbac.PlayersMessage, "adminmessage": rbac.PlayersMessage,
	"say": rbac.ChatSend, "announce": rbac.ChatSend,
	"changemap": rbac.MapManage, "endmap": rbac.MapManage, "swapteams": rbac.MapManage,
}

// loginRowWindow is how long failed logins of one (username, client) share
// one audit row.
const loginRowWindow = 10 * time.Minute

// auditLoginFailed writes one login.failed row for the first failure of a
// (username, client) pair in a window and nothing for the later ones, so one
// address cannot fill the audit log. Rows are never edited: the count is in
// the lock row (login.locked) that the failure reaching a limit writes.
func (s *Server) auditLoginFailed(name, client string) {
	key := strings.ToLower(name) + "\x00" + auth.ClientKey(client)
	s.loginMu.Lock()
	_, seen := s.loginRows.Get(key, s.now())
	if !seen {
		s.loginRows.Put(key, s.now())
	}
	s.loginMu.Unlock()
	if !seen {
		s.d.Audit.Add(audit.Entry{TS: s.now(), Action: audit.LoginFailed, Target: name, Detail: client + " invalid"})
	}
}

// deviceCookieName is the device cookie of one account (by its lower-case
// login name), so a login as another account in the same browser keeps it.
func deviceCookieName(username string) string {
	h := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(username))))
	return DeviceCookieName + "_" + hex.EncodeToString(h[:6])
}

func (s *Server) setDevice(w http.ResponseWriter, r *http.Request, username, token string) {
	http.SetCookie(w, &http.Cookie{Name: deviceCookieName(username), Value: token, Path: "/api/auth/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: 365 * 24 * 3600, Secure: s.secure(r)})
}
