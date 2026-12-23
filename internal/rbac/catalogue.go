// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Package rbac holds the permission catalogue, the built-in role templates
// and the evaluation of what a principal may do on which server.
package rbac

import "sort"

// Perm is one permission of the fixed catalogue.
type Perm string

// Scopable permissions: granted per server through a binding's scope.
const (
	ServersView            Perm = "servers.view"
	LogView                Perm = "log.view"
	HistoryView            Perm = "history.view"
	PlayersViewIdentifiers Perm = "players.view_identifiers"
	PlayersKick            Perm = "players.kick"
	PlayersBan             Perm = "players.ban"
	PlayersMute            Perm = "players.mute"
	PlayersMessage         Perm = "players.message"
	PlayersManage          Perm = "players.manage"
	ChatSend               Perm = "chat.send"
	// ChatReview decides on the chat messages the moderation service flagged (internal/chatmod); it needs log.view.
	ChatReview     Perm = "chat.review"
	MapManage      Perm = "map.manage"
	ConsoleRun     Perm = "console.run"
	ServerRuntime  Perm = "server.runtime"
	ServerUpdate   Perm = "server.update"
	ServerSettings Perm = "server.settings"
	BansView       Perm = "bans.view"
	BansLift       Perm = "bans.lift"
	AuditView      Perm = "audit.view"
)

// Global-only permissions: effective only from a binding scoped to all servers.
const (
	ServersCreate        Perm = "servers.create"
	ServersDelete        Perm = "servers.delete"
	ServersConnection    Perm = "servers.connection"
	ServersUpdateCommand Perm = "servers.update_command"
	ServersTags          Perm = "servers.tags"
	UsersManage          Perm = "users.manage"
	RBACManage           Perm = "rbac.manage"
	AuthManage           Perm = "auth.manage"
	SettingsManage       Perm = "settings.manage"
	// PlayersErase removes a person's data for good (internal/erase); only Super admin holds it, from a scope-all binding.
	PlayersErase Perm = "players.erase"
)

// Info describes a permission for the role editor.
type Info struct {
	Perm   Perm
	Global bool // global-only
	Group  string
}

// Groups of the role editor, in display order.
const (
	GroupPlayers      = "players"
	GroupChatLog      = "chat_log"
	GroupMapServer    = "map_server"
	GroupBans         = "bans"
	GroupHistoryAudit = "history_audit"
	GroupAdmin        = "admin"
)

// Catalogue lists every permission in display order, grouped for the role editor.
var Catalogue = []Info{
	{PlayersViewIdentifiers, false, GroupPlayers}, {PlayersKick, false, GroupPlayers}, {PlayersBan, false, GroupPlayers},
	{PlayersMute, false, GroupPlayers}, {PlayersMessage, false, GroupPlayers}, {PlayersManage, false, GroupPlayers}, {PlayersErase, true, GroupPlayers},
	{LogView, false, GroupChatLog}, {ChatReview, false, GroupChatLog}, {ChatSend, false, GroupChatLog}, {ConsoleRun, false, GroupChatLog},
	{ServersView, false, GroupMapServer}, {MapManage, false, GroupMapServer}, {ServerRuntime, false, GroupMapServer},
	{ServerUpdate, false, GroupMapServer}, {ServerSettings, false, GroupMapServer},
	{ServersCreate, true, GroupMapServer}, {ServersDelete, true, GroupMapServer}, {ServersConnection, true, GroupMapServer},
	{ServersUpdateCommand, true, GroupMapServer}, {ServersTags, true, GroupMapServer},
	{BansView, false, GroupBans}, {BansLift, false, GroupBans},
	{HistoryView, false, GroupHistoryAudit}, {AuditView, false, GroupHistoryAudit},
	{UsersManage, true, GroupAdmin}, {RBACManage, true, GroupAdmin}, {AuthManage, true, GroupAdmin}, {SettingsManage, true, GroupAdmin},
}

var info = func() map[Perm]Info {
	m := map[Perm]Info{}
	for _, i := range Catalogue {
		m[i.Perm] = i
	}
	return m
}()

// Known reports whether p is in the catalogue.
func Known(p Perm) bool { _, ok := info[p]; return ok }

// IsGlobal reports whether p is global-only.
func IsGlobal(p Perm) bool { return info[p].Global }

// Built-in role ids.
const (
	RoleViewer     = "viewer"
	RoleModerator  = "moderator"
	RoleAdmin      = "admin"
	RoleSuperAdmin = "super_admin"
)

// Role is a named set of permissions.
type Role struct {
	ID      string
	Name    string
	Builtin bool
	Perms   []Perm
	// RequireTwoFactor: whoever holds this role must have a second factor (local accounts; provider accounts are
	// exempt, their provider handles it).
	RequireTwoFactor bool
	// Managed: the role belongs to the config file (read-only in the API and UI).
	Managed bool
}

func scopable() []Perm {
	var out []Perm
	for _, i := range Catalogue {
		if !i.Global {
			out = append(out, i.Perm)
		}
	}
	return out
}

func all() []Perm {
	out := make([]Perm, 0, len(Catalogue))
	for _, i := range Catalogue {
		out = append(out, i.Perm)
	}
	return out
}

// Templates returns the built-in roles.
func Templates() []Role {
	viewer := []Perm{ServersView, LogView, HistoryView, BansView}
	mod := append(append([]Perm{}, viewer...), PlayersKick, PlayersBan, PlayersMute, PlayersMessage, ChatSend, ChatReview)
	return []Role{
		{RoleViewer, "Viewer", true, viewer, false, false},
		{RoleModerator, "Moderator", true, mod, false, false},
		{RoleAdmin, "Admin", true, scopable(), false, false},
		{RoleSuperAdmin, "Super admin", true, all(), false, false},
	}
}

// requires names, for each permission that cannot work without another, that other one. Console output carries
// identifiers verbatim; the chat the moderation shows is the chat of the log.
var requires = map[Perm]Perm{ConsoleRun: PlayersViewIdentifiers, ChatReview: LogView}

// Requires is the permission p cannot work without ("" = none). It holds in the evaluation (Principal.Can, Explain), in
// the roles (a role that has p must have it too) and in the catalogue the role editor reads.
func Requires(p Perm) Perm { return requires[p] }

// SortedPerms returns the permissions as sorted strings.
func SortedPerms(m map[Perm]bool) []string {
	out := make([]string, 0, len(m))
	for p, ok := range m {
		if ok {
			out = append(out, string(p))
		}
	}
	sort.Strings(out)
	return out
}
