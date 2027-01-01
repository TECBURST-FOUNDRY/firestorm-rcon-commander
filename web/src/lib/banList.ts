// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// The rules of the ban table: what a ban's state is, how its columns sort, which bans can be lifted.
import type { LocationQuery } from 'vue-router'
import type { Ban } from '../api'
import { targetsOf } from './bulk'
import type { Sort, SortDir } from './dataTable'
import { maskShown } from './masker'
import type { Entry } from './tableState'
import { one } from './urlState'

export type BanStatus = 'active' | 'lifted' | 'expired'
export const banStatus = (b: Pick<Ban, 'active' | 'liftedAt'>): BanStatus =>
  b.active ? 'active' : b.liftedAt ? 'lifted' : 'expired'
/** Only where the account may lift it on its whole reach (the server says so per ban). */
export const liftable = (b: Pick<Ban, 'active' | 'canLift'>) => b.active && b.canLift

/** Whom "lift" for the selection sends: still the bans that were picked, and of those the ones that can be lifted. */
export const liftTargets = (shown: readonly Entry<Ban>[], isPicked: (e: Entry<Ban>) => boolean) =>
  targetsOf(shown, isPicked, liftable)

export const BAN_FILTERS = ['active', 'inactive', 'all'] as const
export type BanFilterKey = (typeof BAN_FILTERS)[number]
export const parseBanFilter = (v: string): BanFilterKey =>
  (BAN_FILTERS as readonly string[]).includes(v) ? (v as BanFilterKey) : 'active'

export const BAN_SORTS = ['name', 'reason', 'scope', 'status', 'until', 'created', 'by', 'hits'] as const
export type BanSort = (typeof BAN_SORTS)[number]
/** Search and filters as the phone's layout has them. */
export interface BanStart {
  q: string
  filter: BanFilterKey
  server: string
}
/** The two layouts hand it to each other (lib/crossing.ts): from the address of the table, `text` being what its search field holds, ... */
export const banStart = (query: LocationQuery, text?: string): BanStart => ({
  q: text ?? one(query.q),
  filter: parseBanFilter(one(query.state)),
  server: one(query.server),
})
/** ... and into it. The search is not in it: it may not stand in the address (useSearchText). */
export const banPatch = (s: BanStart) => ({
  state: s.filter === 'active' ? undefined : s.filter,
  server: s.server || undefined,
})
/** The order the server sends its pages in. */
export const BAN_ORDER: Sort<BanSort> = { key: 'created', dir: 'desc' }
export const banDir = (k: BanSort): SortDir => (k === 'created' || k === 'hits' ? 'desc' : 'asc')
/** A permanent ban ends after every other one. `hide`: private mode; sorted by the hidden text, the order would tell it. */
export function banValue(b: Ban, k: BanSort, scope: string, hide = false): string | number {
  switch (k) {
    case 'name':
      return hide ? maskShown(b.name) : b.name
    case 'reason':
      return hide ? maskShown(b.reason) : b.reason
    case 'scope':
      return scope
    case 'status':
      return { active: 0, expired: 1, lifted: 2 }[banStatus(b)]
    case 'until':
      return b.expiresAt ? Date.parse(b.expiresAt) : Infinity
    case 'created':
      return Date.parse(b.createdAt)
    case 'by':
      return b.createdBy
    case 'hits':
      return b.hits
  }
}
/** The server cuts the pages and knows one order only. Any other one is that of the page shown, and has to be called that. */
export const onlyThisPage = (sort: Sort, order: Sort, shown: number, total: number) =>
  total > shown && (sort.key !== order.key || sort.dir !== order.dir)
