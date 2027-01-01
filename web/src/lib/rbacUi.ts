// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Pure helpers of the users, roles and access views (unit tested).
import type { CatalogueEntry, Scope } from '../api'

/** Groups of the role editor, in display order (the server names them in the catalogue). */
export const GROUP_ORDER = ['players', 'chat_log', 'map_server', 'bans', 'history_audit', 'admin'] as const

/** `players.view_identifiers` -> `players_view_identifiers`: a locale key (dots would nest). */
export const permKey = (perm: string) => perm.replace(/\./g, '_')

export interface PermGroup {
  group: string
  entries: CatalogueEntry[]
}

/** The catalogue grouped for the role editor: groups in GROUP_ORDER, entries in catalogue order; unknown groups last. */
export function groupCatalogue(cat: CatalogueEntry[]): PermGroup[] {
  const order = (g: string) => {
    const i = (GROUP_ORDER as readonly string[]).indexOf(g)
    return i < 0 ? GROUP_ORDER.length : i
  }
  const groups = new Map<string, CatalogueEntry[]>()
  for (const e of cat) groups.set(e.group, [...(groups.get(e.group) ?? []), e])
  return [...groups].map(([group, entries]) => ({ group, entries })).sort((a, b) => order(a.group) - order(b.group))
}

/**
 * Tick or untick a permission. Ticking one that needs another (console.run needs players.view_identifiers) ticks that
 * too; unticking one that others need unticks those. The server refuses a role that breaks this, so the editor never
 * offers it.
 */
export function togglePerm(selected: string[], perm: string, on: boolean, cat: CatalogueEntry[]): string[] {
  const set = new Set(selected)
  if (on) {
    set.add(perm)
    const req = cat.find((e) => e.permission === perm)?.requires
    if (req) set.add(req)
  } else {
    set.delete(perm)
    for (const e of cat) if (e.requires === perm) set.delete(e.permission)
  }
  // a permission the catalogue does not offer (settings.manage, which guards nothing) stays in a role that holds it
  const offered = new Set(cat.map((e) => e.permission))
  return [
    ...cat.map((e) => e.permission).filter((p) => set.has(p)),
    ...selected.filter((p) => !offered.has(p) && set.has(p)),
  ]
}

/** Permissions that cannot be unticked because another ticked one needs them. */
export function lockedPerms(selected: string[], cat: CatalogueEntry[]): Set<string> {
  const out = new Set<string>()
  for (const e of cat) if (e.requires && selected.includes(e.permission)) out.add(e.requires)
  return out
}

/** A new username: ASCII letters, digits, dot, dash, underscore, 3 to 32 characters (the server's rule, docs/api.md). */
export const validUsername = (s: string) => /^[A-Za-z0-9._-]{3,32}$/.test(s)

/** Number of servers a scope covers among `servers` (live tags). */
export function scopeCount(scope: Scope, servers: { id: string; tags: string[] }[]): number {
  if (scope.kind === 'all') return servers.length
  if (scope.kind === 'servers') return servers.filter((s) => scope.servers?.includes(s.id)).length
  return servers.filter((s) => s.tags.some((t) => scope.tags?.includes(t))).length
}

/** The scope as the server wants it: only the list of its kind, no duplicates. */
export function cleanScope(scope: Scope): Scope {
  if (scope.kind === 'servers') return { kind: 'servers', servers: [...new Set(scope.servers ?? [])] }
  if (scope.kind === 'tags') return { kind: 'tags', tags: [...new Set(scope.tags ?? [])] }
  return { kind: 'all' }
}

/** A scope can be saved when it names something (all servers always can). */
export const scopeValid = (scope: Scope) =>
  scope.kind === 'all' || (scope.kind === 'servers' ? !!scope.servers?.length : !!scope.tags?.length)

/** The invite link for a token. The token is in the fragment: it never goes to the server in a URL. */
export const inviteLink = (origin: string, token: string) => `${origin}/invite#${token}`

/** The token of a link's fragment; "" if it is not a well-formed token (43 URL-safe base64 characters). */
export function tokenFromHash(hash: string): string {
  const t = hash.replace(/^#/, '')
  return /^[A-Za-z0-9_-]{43}$/.test(t) ? t : ''
}

/** Every audit action the commander writes: the codes of internal/audit/testdata/actions.json (a test keeps them equal), for the filter
 *  and for the plain names (locale keys audit.act_<code with . as _>). */
export const AUDIT_ACTIONS = [
  'access.denied',
  'ban.create',
  'ban.lift',
  'binding.add',
  'binding.remove',
  'config.apply',
  'config.export',
  'config.host_mode',
  'config.rejected',
  'config.reload',
  'config.retention',
  'config.store',
  'console.run',
  'identifiers.open',
  'identifiers.purge',
  'invite.accept',
  'invite.create',
  'invite.revoke',
  'login',
  'login.2fa_failed',
  'login.failed',
  'login.local_switch',
  'login.locked',
  'logout',
  'passkey.add',
  'passkey.login_switch',
  'passkey.remove',
  'passkey.rename',
  'password.change',
  'player.action',
  'provider.create',
  'provider.delete',
  'provider.login',
  'provider.revoked',
  'provider.test',
  'provider.update',
  'rbac.change',
  'role.create',
  'role.delete',
  'role.require_two_factor',
  'role.update',
  'server.create',
  'server.delete',
  'server.runtime',
  'server.update',
  'session.revoke',
  'sessions.revoked',
  'setup.complete',
  'token.create',
  'token.revoke',
  'twofactor.disable',
  'twofactor.enable',
  'twofactor.recovery_regenerate',
  'twofactor.recovery_used',
  'twofactor.reset',
  'updates.check',
  'user.2fa_locked',
  'user.create',
  'user.delete',
  'user.disable',
  'user.enable',
  'user.update',
] as const

/** The locale key of an action's plain name. */
export const auditActionKey = (a: string) => `audit.act_${a.replace(/\./g, '_')}`

/** datetime-local value ("2026-12-20T10:00", the browser's local time) to the RFC 3339 instant the API wants. */
export function localToInstant(v: string): string | undefined {
  if (!v) return undefined
  const d = new Date(v)
  return Number.isNaN(d.getTime()) ? undefined : d.toISOString()
}

/** The only http(s) URLs may become the "Source code" link. */
export const safeLinkUrl = (u: string | undefined) => (u && /^https?:\/\/[^\s]+$/i.test(u) ? u : '')
