// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/audit"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/config"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// maxConfigBody bounds an uploaded file: the file itself is at most config.MaxSize, JSON escaping adds some.
const maxConfigBody = 3 * config.MaxSize

// writeManaged answers an edit of an object the config file owns.
func writeManaged(w http.ResponseWriter, object string) {
	writeErr(w, 409, "managed_by_config", map[string]string{"object": object})
}

// settingManaged says whether the config file owns a setting.
func (s *Server) settingManaged(setting string) bool {
	return s.d.Config != nil && s.d.Config.Owns(setting)
}

// brokenOwners is config.Manager.BrokenOwners.
func (s *Server) brokenOwners() string {
	if s.d.Config == nil {
		return ""
	}
	return s.d.Config.BrokenOwners()
}

// refuseManaged answers the change of a setting the config file owns, and says whether it did.
func (s *Server) refuseManaged(w http.ResponseWriter, setting string) bool {
	if s.d.Config == nil {
		return false
	}
	owned, err := s.d.Config.OwnsErr(setting)
	var broken *config.BrokenStateError
	switch {
	case errors.As(err, &broken): // nobody can tell who owns it, and no change of the file helps
		writeErr(w, 409, "config_state_broken", map[string]string{"key": broken.Key})
	case owned:
		writeManaged(w, "setting")
	}
	return owned
}

func (s *Server) configReady(w http.ResponseWriter) bool {
	if s.d.Config == nil {
		writeErr(w, 404, "not_found", nil)
		return false
	}
	return true
}

// configProblems answers a refused file: the problems with file, line and column.
func configProblems(w http.ResponseWriter, status int, ps []config.Problem) {
	writeJSON(w, status, map[string]any{"error": map[string]any{"code": "config_invalid"}, "problems": ps})
}

func (s *Server) readConfigBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	var in struct {
		Content string `json:"content"`
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(bodyReadTimeout))
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxConfigBody)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", nil)
		return nil, false
	}
	return []byte(in.Content), true
}

func (s *Server) configGet(w http.ResponseWriter, r *http.Request) {
	if !s.configReady(w) {
		return
	}
	m := s.d.Config
	st := m.Status()
	var content, contentError any
	if b, err := m.Current(); err == nil {
		// an inline secret of a refused file is never shown, and a file that does not parse is not shown at all
		if out, why := config.Redact(string(b)); why != nil {
			contentError = why
		} else {
			content = out
		}
	}
	bs, roles := s.d.RBAC.Snapshot()
	counts := map[string]int{"roles": 0, "bindings": 0, "providers": 0, "serverTags": 0}
	for _, r := range roles {
		if r.Managed {
			counts["roles"]++
		}
	}
	for _, b := range bs {
		if b.Managed {
			counts["bindings"]++
		}
	}
	if s.d.IDP != nil {
		for _, p := range s.d.IDP.List() {
			if p.Managed {
				counts["providers"]++
			}
		}
	}
	for _, sum := range s.d.Fleet.List() {
		if sum.TagsManaged {
			counts["serverTags"]++
		}
	}
	writeJSON(w, 200, map[string]any{"status": st, "content": content, "contentError": contentError, "retentionDays": config.RetentionDays(s.d.Config.Engine.DB),
		"owned": m.Owned(), "brokenState": m.BrokenOwners(), "managed": counts, "version": config.Version})
}

func resultBody(res *config.Result) map[string]any {
	if res == nil {
		res = &config.Result{Changes: []config.Change{}, Pending: []config.Pending{}, Warnings: []config.Problem{}}
	}
	return map[string]any{"changes": res.Changes, "pending": res.Pending, "warnings": res.Warnings}
}

// configValidate checks a file against the live state and writes nothing.
func (s *Server) configValidate(w http.ResponseWriter, r *http.Request) {
	if !s.configReady(w) {
		return
	}
	data, ok := s.readConfigBody(w, r)
	if !ok {
		return
	}
	pre := s.d.Config.PrefetchUpload(data) // the secret files are read before any lock is taken
	unlock, ok := s.lockAdmin(w, r, rbac.AuthManage)
	if !ok {
		return
	}
	defer unlock()
	res, ps := s.d.Config.ValidateWith(data, s.pr(r).Principal, true, pre)
	body := resultBody(res)
	body["ok"], body["problems"] = len(ps) == 0, append([]config.Problem{}, ps...)
	writeJSON(w, 200, body)
}

// configSet validates, applies and stores a file set in the UI.
func (s *Server) configSet(w http.ResponseWriter, r *http.Request) {
	if !s.configReady(w) {
		return
	}
	data, ok := s.readConfigBody(w, r)
	if !ok {
		return
	}
	pre := s.d.Config.PrefetchUpload(data)
	unlock, ok := s.lockAdmin(w, r, rbac.AuthManage)
	if !ok {
		return
	}
	defer unlock()
	if !s.needFresh(w, r) { // creates or widens access: a stolen cookie is not enough, the person checks again
		return
	}
	res, ps, err := s.d.Config.SetWith(data, s.pr(r).Principal, true, pre)
	switch {
	case errors.Is(err, config.ErrReadOnly):
		writeErr(w, 409, "config_readonly", nil)
		return
	case err != nil:
		writeInternal(w, err)
		return
	case len(ps) > 0:
		s.audit(r, audit.ConfigRejected, "", config.StoredFile, fmt.Sprintf("set in the UI: %d problem(s), first: %s", len(ps), ps[0].String(config.StoredFile)))
		configProblems(w, 422, ps)
		return
	}
	s.audit(r, audit.ConfigStore, "", config.StoredFile, fmt.Sprintf("set in the UI: %d change(s)", len(res.Changes)))
	body := resultBody(res)
	body["status"] = s.d.Config.Status()
	writeJSON(w, 200, body)
}

// configReload reads the file again (the button).
func (s *Server) configReload(w http.ResponseWriter, r *http.Request) {
	if !s.configReady(w) {
		return
	}
	pre := s.d.Config.PrefetchActive()
	unlock, ok := s.lockAdmin(w, r, rbac.AuthManage)
	if !ok {
		return
	}
	defer unlock()
	if s.d.Config.ActiveFile() == "" {
		writeErr(w, 409, "config_none", nil)
		return
	}
	st := s.d.Config.ReloadWith("button", nil, true, pre)
	detail := "no change"
	switch {
	case st.Error != nil:
		detail = fmt.Sprintf("refused: %d problem(s)", len(st.Error.Problems))
	case st.Changes > 0:
		detail = fmt.Sprintf("%d change(s)", st.Changes)
	}
	s.audit(r, audit.ConfigReload, "", "", detail)
	writeJSON(w, 200, map[string]any{"status": st})
}

// configHostMode switches the file stored in the data directory back to host authority (a Super admin only): until
// then it runs with the grants of the account that uploaded it. The file is applied again at once.
func (s *Server) configHostMode(w http.ResponseWriter, r *http.Request) {
	if !s.configReady(w) {
		return
	}
	pre := s.d.Config.PrefetchHostMode()
	unlock, ok := s.lockAdmin(w, r, rbac.AuthManage)
	if !ok {
		return
	}
	defer unlock()
	if !s.needFresh(w, r) { // creates or widens access: a stolen cookie is not enough, the person checks again
		return
	}
	if !s.pr(r).Principal.HoldsDirectSuperAdmin() {
		s.audit(r, audit.AccessDenied, "", "POST /api/config/host-mode", "super admin")
		writeErr(w, 403, "forbidden", nil)
		return
	}
	switch err := s.d.Config.UseHostAuthority(); {
	case errors.Is(err, config.ErrNotUploaded):
		writeErr(w, 409, "config_not_uploaded", nil)
		return
	case err != nil:
		writeInternal(w, err)
		return
	}
	s.audit(r, audit.ConfigHostMode, "", config.StoredFile, "the stored file runs with host authority from now on")
	st := s.d.Config.ReloadWith("host mode", nil, true, pre)
	writeJSON(w, 200, map[string]any{"status": st})
}

func (s *Server) configExport(w http.ResponseWriter, r *http.Request) {
	if !s.configReady(w) {
		return
	}
	b, err := s.d.Config.Engine.Export()
	if err != nil {
		writeInternal(w, err)
		return
	}
	s.audit(r, audit.ConfigExport, "", "", "")
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="rcon-commander-config.yaml"`)
	w.Write(b)
}

func (s *Server) configRetention(w http.ResponseWriter, r *http.Request) {
	if !s.configReady(w) {
		return
	}
	var in struct {
		Days *int `json:"days"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Days == nil || *in.Days < 0 || *in.Days > history.MaxRetentionDays {
		writeErr(w, 400, "bad_request", map[string]string{"field": "days"})
		return
	}
	unlock, ok := s.lockAdmin(w, r, rbac.AuthManage)
	if !ok {
		return
	}
	defer unlock()
	if s.refuseManaged(w, config.SettingRetention) {
		return
	}
	if err := s.d.Config.SetRetention(*in.Days); err != nil {
		writeInternal(w, err)
		return
	}
	s.audit(r, audit.ConfigRetention, "", config.SettingRetention, fmt.Sprintf("%d days", *in.Days))
	writeJSON(w, 200, map[string]any{"retentionDays": *in.Days})
}

func (s *Server) fileBindingsOfUser(name string) []config.Waiting {
	if s.d.Config == nil {
		return nil
	}
	return s.d.Config.FileBindingsOfUser(name)
}

// fileBindingsOfRoleName: the bindings of the file that name a role, as they would apply to role.
func (s *Server) fileBindingsOfRoleName(name string, role rbac.Role) []config.Waiting {
	if s.d.Config == nil {
		return nil
	}
	return s.d.Config.FileBindingsOfRoleName(name, role)
}

// fileBindingsOfRole: the bindings of the file whose role name resolves to role (its id), as they would apply to role.
func (s *Server) fileBindingsOfRole(role rbac.Role) []config.Waiting {
	if s.d.Config == nil {
		return nil
	}
	return s.d.Config.FileBindingsOfRole(role)
}

// fileEntriesOfServer: id is the server that asks ("" while it is being created).
func (s *Server) fileEntriesOfServer(name, id string) []config.Waiting {
	if s.d.Config == nil {
		return nil
	}
	return s.d.Config.FileEntriesOfServer(name, id)
}

// handOverRefusal says what the caller may not hand over of the entries a file keeps for a name: tags need
// servers.tags, bindings pass the same grant ceiling as a binding made in the UI (a direct binding only from direct
// authority, Super admin only from a direct Super admin). "" = all of it.
func (s *Server) handOverRefusal(p *rbac.Principal, ws []config.Waiting) (reason, what string) {
	for _, wt := range ws {
		if len(wt.Tags) > 0 && !p.Can(rbac.ServersTags, "", nil) {
			return "waiting_tags", wt.Description
		}
		if wt.Role.ID != "" && s.d.RBAC.CheckBindingRole(p, wt.Subject, wt.Role, wt.Scope) != nil {
			return "waiting_binding", wt.Description
		}
	}
	return "", ""
}

func (s *Server) mayGrantAll(p *rbac.Principal, ws []config.Waiting) bool {
	reason, _ := s.handOverRefusal(p, ws)
	return reason == ""
}

// mayHandOver answers 403 (reason waiting_binding or waiting_tags, naming the entry) when the file keeps entries for
// the name that the caller could not grant: whoever creates the account or the server hands them over.
func (s *Server) mayHandOver(w http.ResponseWriter, r *http.Request, ws []config.Waiting) bool {
	reason, what := s.handOverRefusal(s.pr(r).Principal, ws)
	if reason == "" {
		return true
	}
	perm := rbac.RBACManage // a binding is refused by the grant ceiling of the rbac page
	if reason == "waiting_tags" {
		perm = rbac.ServersTags
	}
	s.denied(r, perm, "")
	writeErr(w, 403, "forbidden", map[string]string{"reason": reason, "binding": what})
	return false
}
