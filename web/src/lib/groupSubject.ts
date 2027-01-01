// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Composing and reading the subject of a group binding (unit tested). The rules
// mirror internal/rbac/subject.go: a Discord role is its numeric id, never its
// name; an OIDC group is the name exactly as the provider sends it.
import type { BindingProvider } from '../api/types'

/** Longest group name the server accepts (rbac.MaxGroupName). */
export const MAX_GROUP_NAME = 128
const ROLE_ID = /^\d{5,25}$/

export type SubjectProblem =
  | 'empty' // nothing typed yet
  | 'role_name' // a Discord role must be an id: anything but digits
  | 'role_length' // digits, but not 5 to 25
  | 'group_padded' // spaces around a group name: the provider would never send them
  | 'group_long'
  | 'no_guild' // the Discord provider has no server id

export type SubjectResult = { ok: true; subject: string } | { ok: false; problem: SubjectProblem }

/** The subject of a Discord role id, or of every member of the server (`everyone`). */
export function discordSubject(guildId: string, role: string, everyone: boolean): SubjectResult {
  if (!ROLE_ID.test(guildId)) return { ok: false, problem: 'no_guild' }
  if (everyone) return { ok: true, subject: `discord:${guildId}:${guildId}` }
  const r = role.trim()
  if (!r) return { ok: false, problem: 'empty' }
  if (!/^\d+$/.test(r)) return { ok: false, problem: 'role_name' }
  if (!ROLE_ID.test(r)) return { ok: false, problem: 'role_length' }
  return { ok: true, subject: `discord:${guildId}:${r}` }
}

/** The subject of a group an OIDC provider sends, as typed (not trimmed: it must match what the provider sends). */
export function oidcSubject(providerId: string, group: string): SubjectResult {
  if (!group.trim()) return { ok: false, problem: 'empty' }
  if (group !== group.trim()) return { ok: false, problem: 'group_padded' }
  if (group.length > MAX_GROUP_NAME) return { ok: false, problem: 'group_long' }
  return { ok: true, subject: `group:${providerId}:${group}` }
}

export interface FormInput {
  role: string
  everyone: boolean
  group: string
}

/** The subject the form would send for the chosen provider. */
export function composeSubject(p: BindingProvider | undefined, f: FormInput): SubjectResult {
  if (!p) return { ok: false, problem: 'empty' }
  return p.kind === 'discord' ? discordSubject(p.guildId ?? '', f.role, f.everyone) : oidcSubject(p.id, f.group)
}

export interface SubjectView {
  providerName: string
  /** the group name, or the role id; empty for every member */
  label: string
  /** a Discord role id, or the whole server */
  kind: 'discord-role' | 'discord-all' | 'group'
}

/** A stored subject, readable. The provider is found by id (OIDC) or by server id (Discord); unknown ones keep their id. */
export function describeSubject(subject: string, providers: BindingProvider[]): SubjectView {
  const d = /^discord:(\d+):(\d+)$/.exec(subject)
  if (d) {
    const p = providers.find((x) => x.kind === 'discord' && x.guildId === d[1])
    return {
      providerName: p?.name ?? 'Discord',
      label: d[1] === d[2] ? '' : d[2],
      kind: d[1] === d[2] ? 'discord-all' : 'discord-role',
    }
  }
  const g = /^group:([^:]+):(.*)$/s.exec(subject)
  if (g) return { providerName: providers.find((x) => x.id === g[1])?.name ?? g[1], label: g[2], kind: 'group' }
  return { providerName: '', label: subject, kind: 'group' }
}
