// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package rbac

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/textsafe"
)

// Subject kinds besides user:<id>: a group of a generic OIDC provider and a
// Discord role of a guild. A user holds them while its linked identity says so
// (internal/idp keeps them for a bounded time).
const (
	groupPrefix   = "group:"
	discordPrefix = "discord:"
	// MaxGroupName is the longest group name of a subject, in bytes.
	MaxGroupName = 128
)

var (
	providerIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,23}$`)
	snowflakeRe  = regexp.MustCompile(`^[0-9]{5,25}$`)
)

// GroupSubject is the subject of a group of an OIDC provider.
func GroupSubject(providerID, group string) string { return groupPrefix + providerID + ":" + group }

// DiscordSubject is the subject of a Discord role (the guild id itself stands
// for the @everyone role: every member).
func DiscordSubject(guildID, roleID string) string { return discordPrefix + guildID + ":" + roleID }

// IsGroupSubject says whether a subject is a provider group or a Discord role.
func IsGroupSubject(s string) bool {
	return strings.HasPrefix(s, groupPrefix) || strings.HasPrefix(s, discordPrefix)
}

// ValidGroupSubject accepts group:<provider>:<group> and
// discord:<guild-id>:<role-id> only. Direct user and token subjects are made
// by the routes that check the user (grant ceiling), never through here.
func ValidGroupSubject(s string) bool {
	if rest, ok := strings.CutPrefix(s, groupPrefix); ok {
		prov, name, ok := strings.Cut(rest, ":")
		return ok && providerIDRe.MatchString(prov) && prov != "local" && validGroupName(name)
	}
	if rest, ok := strings.CutPrefix(s, discordPrefix); ok {
		guild, role, ok := strings.Cut(rest, ":")
		return ok && snowflakeRe.MatchString(guild) && snowflakeRe.MatchString(role)
	}
	return false
}

func validGroupName(n string) bool {
	return n != "" && len(n) <= MaxGroupName && n == strings.TrimSpace(n) && utf8.ValidString(n) && textsafe.Plain(n)
}

// ValidGroupName says whether a group name from a provider can be used in a
// subject (others are dropped, they could not be bound).
func ValidGroupName(n string) bool { return validGroupName(n) }

// SubjectProvider returns the provider id a group subject belongs to
// ("discord" for a Discord role) and whether s is a group subject.
func SubjectProvider(s string) (string, bool) {
	if rest, ok := strings.CutPrefix(s, groupPrefix); ok {
		prov, _, _ := strings.Cut(rest, ":")
		return prov, true
	}
	if strings.HasPrefix(s, discordPrefix) {
		return "discord", true
	}
	return "", false
}
