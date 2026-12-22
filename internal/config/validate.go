// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package config

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/fleet"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/history"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/idp"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rbac"
)

// envRef is the only form a client secret may take in the file itself.
var envRef = regexp.MustCompile(`^\$\{([A-Za-z_][A-Za-z0-9_]*)\}$`)

func sub(path, key string, i int) string {
	if i >= 0 {
		return fmt.Sprintf("%s[%d].%s", path, i, key)
	}
	return path + "." + key
}

// validate runs the checks that need no other state.
func (f *File) validate() []Problem {
	var ps []Problem
	add := func(path, code, msg string) { ps = append(ps, f.problem(path, code, msg)) }

	switch {
	case f.Version == 0:
		add("version", "version", fmt.Sprintf("version is required: start the file with version: %d", Version))
	case f.Version != Version:
		add("version", "version", fmt.Sprintf("version %d is not supported: this commander reads version %d", f.Version, Version))
	}

	if s := f.Settings; s != nil {
		if s.IdentifierRetentionDays != nil && (*s.IdentifierRetentionDays < 0 || *s.IdentifierRetentionDays > history.MaxRetentionDays) {
			add("settings.identifierRetentionDays", "range", fmt.Sprintf("identifierRetentionDays must be 0 (keep forever) or 1 to %d days", history.MaxRetentionDays))
		}
		if s.PublicURL != "" {
			if _, err := idp.ParsePublicURL(s.PublicURL); err != nil {
				add("settings.publicUrl", "public_url", err.Error())
			}
		}
	}

	builtin := map[string]bool{}
	for _, t := range rbac.Templates() {
		builtin[strings.ToLower(t.Name)] = true
	}
	roleSeen := map[string]bool{}
	for i, r := range f.Roles {
		np := sub("roles", "name", i)
		switch {
		case !rbac.ValidRoleName(strings.TrimSpace(r.Name)):
			add(np, "role_name", "the role name is empty, longer than 64 characters or holds control characters")
		case builtin[strings.ToLower(strings.TrimSpace(r.Name))]:
			add(np, "builtin_role", fmt.Sprintf("%q is a built-in role: name it in bindings, define a role with another name here", r.Name))
		case roleSeen[strings.ToLower(strings.TrimSpace(r.Name))]:
			add(np, "duplicate", fmt.Sprintf("the role %q is defined twice", r.Name))
		}
		roleSeen[strings.ToLower(strings.TrimSpace(r.Name))] = true
		var perms []rbac.Perm
		for j, p := range r.Permissions {
			if !rbac.Known(rbac.Perm(p)) {
				ps = append(ps, f.unknownPerm(fmt.Sprintf("roles[%d].permissions[%d]", i, j), p))
				continue
			}
			perms = append(perms, rbac.Perm(p))
		}
		if _, err := rbac.NormalizePerms(perms); err != nil && len(perms) == len(r.Permissions) {
			add(sub("roles", "permissions", i), "permission_dependency", strings.TrimPrefix(err.Error(), "rbac: "))
		}
	}

	for i, b := range f.Bindings {
		bp := fmt.Sprintf("bindings[%d]", i)
		if strings.TrimSpace(b.Role) == "" {
			add(bp, "role", "the binding names no role")
		}
		n := 0
		for _, v := range []string{b.User, b.Group, b.DiscordRole} {
			if v != "" {
				n++
			}
		}
		if n != 1 {
			add(bp, "subject", "a binding needs exactly one of user, group or discordRole")
		}
		if b.Group != "" {
			prov, name, ok := strings.Cut(b.Group, ":")
			if !ok || !rbac.ValidGroupSubject(rbac.GroupSubject(prov, name)) {
				add(sub("bindings", "group", i), "group", "a group is written provider-id:group-name, for example keycloak:moderators")
			}
		}
		if b.DiscordRole != "" && !rbac.ValidGroupSubject(rbac.DiscordSubject("10000", b.DiscordRole)) {
			add(sub("bindings", "discordRole", i), "discord_role", "a Discord role is its numeric id (5 to 25 digits)")
		}
		ps = append(ps, f.checkScope(fmt.Sprintf("bindings[%d].scope", i), b.Scope)...)
	}

	provIDs, provNames := map[string]bool{}, map[string]bool{}
	for i, p := range f.Providers {
		ps = append(ps, f.checkProvider(i, p)...)
		if provIDs[p.ID] {
			add(sub("providers", "id", i), "duplicate", fmt.Sprintf("the provider %q is defined twice", p.ID))
		}
		provIDs[p.ID] = true
		if ln := strings.ToLower(strings.TrimSpace(p.Name)); ln != "" && provNames[ln] {
			add(sub("providers", "name", i), "duplicate", fmt.Sprintf("two providers are named %q", p.Name))
		} else {
			provNames[ln] = true
		}
	}

	srvSeen := map[string]bool{}
	for i, st := range f.ServerTags {
		sp := sub("serverTags", "server", i)
		name := strings.TrimSpace(st.Server)
		if name == "" {
			add(sp, "server", "the entry names no server")
		} else if srvSeen[strings.ToLower(name)] {
			add(sp, "duplicate", fmt.Sprintf("the server %q appears twice", st.Server))
		}
		srvSeen[strings.ToLower(name)] = true
		for j, t := range st.Tags {
			if !validTag(t) {
				add(fmt.Sprintf("serverTags[%d].tags[%d]", i, j), "tag", "a tag is 1 to 40 characters without control characters or surrounding spaces")
			}
		}
		if len(fleet.NormTags(st.Tags)) > 20 {
			add(sub("serverTags", "tags", i), "tag", "a server has at most 20 tags")
		}
	}
	return ps
}

func validTag(t string) bool {
	return t != "" && strings.TrimSpace(t) == t && fleet.ValidTag(t)
}

func (f *File) unknownPerm(path, p string) Problem {
	pr := f.problem(path, "unknown_permission", fmt.Sprintf("unknown permission %q", p))
	pr.Hint = "see the list in docs/config.md"
	return pr
}

func (f *File) checkScope(path string, sc Scope) []Problem {
	var ps []Problem
	add := func(p, code, msg string) { ps = append(ps, f.problem(p, code, msg)) }
	switch sc.Kind {
	case "":
		add(path, "scope", "the scope needs a kind: all, servers or tags")
	case rbac.ScopeAll:
		if len(sc.Servers)+len(sc.Tags) > 0 {
			add(path, "scope", "a scope of kind all takes no servers or tags")
		}
	case rbac.ScopeServers:
		if len(sc.Servers) == 0 {
			add(path, "scope", "a scope of kind servers needs a list of server names")
		}
		if len(sc.Tags) > 0 {
			add(path+".tags", "scope", "a scope of kind servers takes no tags")
		}
	case rbac.ScopeTags:
		if len(sc.Tags) == 0 {
			add(path, "scope", "a scope of kind tags needs a list of tags")
		}
		if len(sc.Servers) > 0 {
			add(path+".servers", "scope", "a scope of kind tags takes no servers")
		}
		for j, t := range sc.Tags {
			if !validTag(t) {
				add(fmt.Sprintf("%s.tags[%d]", path, j), "tag", "a tag is 1 to 40 characters without control characters or surrounding spaces")
			}
		}
	default:
		add(path+".kind", "scope", fmt.Sprintf("unknown scope kind %q: use all, servers or tags", sc.Kind))
	}
	return ps
}

func (f *File) checkProvider(i int, p Provider) []Problem {
	var ps []Problem
	path := fmt.Sprintf("providers[%d]", i)
	add := func(sub, code, msg string) { ps = append(ps, f.problem(path+sub, code, msg)) }
	switch p.Kind {
	case idp.KindOIDC, idp.KindDiscord:
	default:
		add(".kind", "kind", fmt.Sprintf("unknown provider kind %q: use oidc or discord", p.Kind))
		return ps
	}
	if p.Kind == idp.KindDiscord && p.ID != idp.DiscordID {
		add(".id", "provider_id", `the id of the Discord provider is always "discord"`)
	} else if p.Kind == idp.KindOIDC && (!idp.ValidProviderID(p.ID) || p.ID == idp.DiscordID) {
		add(".id", "provider_id", "a provider id is 2 to 24 lower-case letters, digits or dashes, starts with a letter, and is not local or discord")
	}
	if strings.TrimSpace(p.Name) == "" {
		add(".name", "name", "the provider needs a name")
	}
	switch {
	case p.ClientSecret != "" && p.ClientSecretFile != "":
		add(".clientSecretFile", "secret", "give either clientSecret (${ENV_NAME}) or clientSecretFile, not both")
	case p.ClientSecret == "" && p.ClientSecretFile == "":
		add("", "secret", "the provider needs a client secret reference: clientSecretFile: /path or clientSecret: ${ENV_NAME}")
	case p.ClientSecret != "" && !envRef.MatchString(p.ClientSecret):
		// never echo the value: it is most likely the secret itself
		add(".clientSecret", "inline_secret", "a client secret must not be written in the file: use clientSecretFile: /path/to/file or clientSecret: ${ENV_NAME}")
	}
	// the fields of the other kind
	if p.Kind == idp.KindDiscord {
		for key, set := range map[string]bool{"issuer": p.Issuer != "", "scopes": len(p.Scopes) > 0, "groupClaim": p.GroupClaim != "", "allowedEmailDomains": len(p.AllowedEmailDomains) > 0} {
			if set {
				add("."+key, "field_kind", key+" belongs to OIDC providers, not Discord")
			}
		}
	} else if p.GuildID != "" {
		add(".guildId", "field_kind", "guildId belongs to the Discord provider, not OIDC")
	}
	// the same rules as the UI's form, one field at a time so the problem names it
	base := idp.Config{ClientID: "x", Issuer: "https://base.example", GuildID: "10000"}
	try := func(key string, in idp.Input) {
		if _, err := idp.PrepareConfig(p.Kind, base, in); err != nil {
			add("."+key, key, fmt.Sprintf("invalid value for %s", key))
		}
	}
	try("clientId", idp.Input{ClientID: &p.ClientID})
	if p.Kind == idp.KindOIDC {
		try("issuer", idp.Input{Issuer: &p.Issuer})
		if p.Scopes != nil {
			try("scopes", idp.Input{Scopes: &p.Scopes})
		}
		if p.GroupClaim != "" {
			try("groupClaim", idp.Input{GroupClaim: &p.GroupClaim})
		}
		if p.AllowedEmailDomains != nil {
			try("allowedEmailDomains", idp.Input{EmailDomains: &p.AllowedEmailDomains})
		}
	} else {
		try("guildId", idp.Input{GuildID: &p.GuildID})
	}
	return ps
}
