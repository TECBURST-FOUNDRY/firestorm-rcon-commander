// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"bytes"
	"database/sql"
	"errors"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// SecretPlaceholder is the clientSecretFile an exported provider gets: the export never holds a secret, whoever
// imports it puts the secret into that file (relative to the config file).
func SecretPlaceholder(providerID string) string { return "secrets/" + providerID + ".secret" }

const exportHeader = `# Exported from the Firestorm RCON Commander: what was set up in the UI, in the format of the configuration file.
# Every entry carries adopt: true, so loading this file takes the objects over (they become read-only in the UI).
# Secrets are not exported: put each client secret into the file named by clientSecretFile (relative to this file).
# Users are not part of the format: bindings name users that must exist.
`

// Export writes the roles, bindings, providers and server tags that the UI owns as a configuration file. What the
// file owns is left out (it is already in a file), and so are API tokens and bindings that name something that is
// gone (a deleted user or server).
func (e *Engine) Export() ([]byte, error) {
	f := File{Version: Version}
	bs, roles := e.RBAC.Snapshot()

	for _, r := range roles {
		if r.Builtin || r.Managed {
			continue
		}
		perms := make([]string, len(r.Perms))
		for i, p := range r.Perms {
			perms[i] = string(p)
		}
		f.Roles = append(f.Roles, Role{Name: r.Name, Permissions: perms, RequireTwoFactor: r.RequireTwoFactor, Adopt: true})
	}
	sort.Slice(f.Roles, func(i, j int) bool { return strings.ToLower(f.Roles[i].Name) < strings.ToLower(f.Roles[j].Name) })

	serverName := map[string]string{}
	for _, s := range e.Fleet.List() {
		serverName[s.ID] = s.Name
	}
	var discordGuild string
	if p, ok := e.IDP.Get(idp.DiscordID); ok {
		discordGuild = p.Config.GuildID
	}
	for _, b := range bs {
		if b.Managed {
			continue
		}
		role, ok := roles[b.RoleID]
		if !ok {
			continue
		}
		fb := Binding{Role: role.Name, Adopt: true, Scope: Scope{Kind: b.Scope.Kind}}
		switch {
		case strings.HasPrefix(b.Subject, "user:"):
			u, found, err := e.Auth.UserByIDErr(strings.TrimPrefix(b.Subject, "user:"))
			if err != nil { // a binding left out because its user could not be looked up would be a silent hole
				return nil, err
			}
			if !found {
				continue
			}
			fb.User = u.Username
		case strings.HasPrefix(b.Subject, "group:"):
			fb.Group = strings.TrimPrefix(b.Subject, "group:")
		case strings.HasPrefix(b.Subject, "discord:"):
			guild, roleID, _ := strings.Cut(strings.TrimPrefix(b.Subject, "discord:"), ":")
			if guild != discordGuild {
				continue
			}
			fb.DiscordRole = roleID
		default:
			continue // tokens
		}
		switch b.Scope.Kind {
		case rbac.ScopeServers:
			gone := false
			for _, id := range b.Scope.Servers {
				n, ok := serverName[id]
				gone = gone || !ok
				fb.Scope.Servers = append(fb.Scope.Servers, n)
			}
			if gone {
				continue
			}
		case rbac.ScopeTags:
			fb.Scope.Tags = append([]string{}, b.Scope.Tags...)
		}
		f.Bindings = append(f.Bindings, fb)
	}

	for _, p := range e.IDP.List() {
		if p.Managed {
			continue
		}
		fp := Provider{ID: p.ID, Kind: p.Kind, Name: p.Name, Enabled: p.Enabled, ClientID: p.Config.ClientID, ClientSecretFile: SecretPlaceholder(p.ID), Adopt: true}
		if p.Kind == idp.KindDiscord {
			fp.GuildID = p.Config.GuildID
		} else {
			fp.Issuer, fp.Scopes, fp.GroupClaim, fp.AllowedEmailDomains = p.Config.Issuer, p.Config.Scopes, p.Config.GroupClaim, p.Config.EmailDomains
		}
		f.Providers = append(f.Providers, fp)
	}

	for _, s := range e.Fleet.List() {
		if len(s.Tags) == 0 {
			continue
		}
		managed, err := e.Fleet.TagsManagedErr(s.ID)
		if errors.Is(err, sql.ErrNoRows) { // deleted since the list was made
			continue
		}
		if err != nil {
			return nil, err
		}
		if !managed {
			f.ServerTags = append(f.ServerTags, ServerTags{Server: s.Name, Tags: s.Tags, Adopt: true})
		}
	}
	sort.Slice(f.ServerTags, func(i, j int) bool { return f.ServerTags[i].Server < f.ServerTags[j].Server })

	var buf bytes.Buffer
	buf.WriteString(exportHeader)
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&f); err != nil {
		return nil, err
	}
	return buf.Bytes(), enc.Close()
}
