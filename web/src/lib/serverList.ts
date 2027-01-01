// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// What the table of servers shows, and in which order.
import { searchText } from '../i18n/bidi'
import type { LocationQuery } from 'vue-router'
import type { ServerState, ServerSummary } from '../api'
import type { Sort, SortDir } from './dataTable'
import { one, parseSort } from './urlState'

export type StateFilter = 'all' | 'online' | 'offline'
export interface ServerFilter {
  state: StateFilter
  players: boolean
  update: boolean
  tag: string
}
/** Search and filters as the phone's layout has them. */
export interface ServerStart {
  q: string
  filter: ServerFilter
}
export const ALL_SERVERS: ServerFilter = { state: 'all', players: false, update: false, tag: '' }

export function parseServerFilter(q: LocationQuery): ServerFilter {
  const state = one(q.state)
  return {
    state: state === 'online' || state === 'offline' ? state : 'all',
    players: one(q.players) === '1',
    update: one(q.update) === '1',
    tag: one(q.tag),
  }
}
export const fmtServerFilter = (f: ServerFilter) => ({
  state: f.state === 'all' ? undefined : f.state,
  players: f.players ? '1' : undefined,
  update: f.update ? '1' : undefined,
  tag: f.tag || undefined,
})
export const isFiltered = (f: ServerFilter) => f.state !== 'all' || f.players || f.update || !!f.tag

/** `hideHost`: private mode; finding a server by a piece of its address would tell the address. */
export function filterServers(
  list: readonly ServerSummary[],
  text: string,
  f: ServerFilter,
  hideHost: boolean,
): ServerSummary[] {
  const needle = searchText(text.trim())
  return list.filter(
    (s) =>
      (!needle ||
        [s.name, s.map, hideHost ? '' : s.host, s.serverName, ...s.tags].some((v) => searchText(v).includes(needle))) &&
      (f.state === 'all' || (s.state === 'online') === (f.state === 'online')) &&
      (!f.players || s.players > 0) &&
      (!f.update || s.updateAvailable) &&
      (!f.tag || s.tags.includes(f.tag)),
  )
}

export const SERVER_SORTS = ['name', 'state', 'map', 'players', 'fill', 'version', 'service'] as const
export type ServerSort = (typeof SERVER_SORTS)[number]
export const serverDir = (k: ServerSort): SortDir => (k === 'players' || k === 'fill' ? 'desc' : 'asc')
const RANK: Record<ServerState, number> = { online: 0, connecting: 1, auth_failed: 2, offline: 3 }
/** null: not known (docs/api.md `playersKnown`), so nothing that looks like an empty server may be shown. */
export const playersIn = (s: Pick<ServerSummary, 'players' | 'playersKnown'>) => (s.playersKnown ? s.players : null)
/** In percent. 0 when the players are not known. */
export const fillOf = (s: Pick<ServerSummary, 'playersKnown' | 'players' | 'maxPlayers'>) =>
  s.playersKnown && s.maxPlayers ? Math.round((s.players / s.maxPlayers) * 100) : 0
export function serverValue(s: ServerSummary, k: ServerSort): string | number {
  switch (k) {
    case 'name':
      return s.name
    case 'state':
      return RANK[s.state]
    case 'map':
      return s.map
    case 'players':
      return playersIn(s) ?? -1
    case 'fill':
      return s.playersKnown ? fillOf(s) : -1
    case 'version':
      return s.build ?? 0
    case 'service':
      return s.runtime === 'systemd' ? s.service : '~'
  }
}

/** What this browser remembers of the table, as "name.asc". Before that was kept, the phone's order (`panel.fleet.sort`) held for both. */
export const savedServerSort = (own: string | null, phone: string | null): Sort<ServerSort> =>
  parseSort<ServerSort>(own, SERVER_SORTS) ??
  (phone === 'players' || phone === 'fill' || phone === 'state'
    ? { key: phone, dir: serverDir(phone) }
    : { key: 'name', dir: 'asc' })
