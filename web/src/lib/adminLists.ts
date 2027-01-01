// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// The rules of the account table and of the audit table.
import { searchText } from '../i18n/bidi'
import type { AdminUser, AuditEntry } from '../api'
import type { Sort, SortDir } from './dataTable'
import { shareable } from './urlState'

export const USER_SORTS = ['name', 'username', 'status', 'login', 'created'] as const
export type UserSort = (typeof USER_SORTS)[number]
export const USER_ORDER: Sort<UserSort> = { key: 'username', dir: 'asc' }
export const userDir = (k: UserSort): SortDir => (k === 'login' || k === 'created' ? 'desc' : 'asc')
/** Who waits for access stands before everybody else; who never signed in before the first who did. */
export function userValue(u: AdminUser, k: UserSort): string | number {
  switch (k) {
    case 'name':
      return u.displayName
    case 'username':
      return u.username
    case 'status':
      return { waiting: 0, invited: 1, active: 2, disabled: 3 }[u.status]
    case 'login':
      return u.lastLoginAt ? Date.parse(u.lastLoginAt) : 0
    case 'created':
      return Date.parse(u.createdAt)
  }
}
export function filterUsers(list: readonly AdminUser[], q: string): AdminUser[] {
  const f = searchText(q.trim())
  return list.filter((u) => !f || searchText(u.username).includes(f) || searchText(u.displayName).includes(f))
}

/**
 * The actor of the audit filter as it may stand in the address: a text that is no identifier (`shareable`), or one that the
 * log just answered with, which is then the name of an account ("mod1", "ann@example.org") and nothing a person typed by mistake.
 */
export const actorInAddress = (text: string, known: ReadonlySet<string>) =>
  shareable(text) || (known.has(text.trim().toLowerCase()) ? text.trim() : '')
export const actorsOf = (rows: readonly Pick<AuditEntry, 'actor'>[]) =>
  new Set(rows.map((e) => e.actor.toLowerCase()).filter(Boolean))
