// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Sorting of the live player list (Players tab). Pure, so it is unit tested.
import type { Player } from '../api'
import { sortAfterClick, type Sort, type SortDir } from './dataTable'

export const SORT_KEYS = ['score', 'kd', 'kills', 'deaths', 'ping', 'name', 'team'] as const
export type SortKey = (typeof SORT_KEYS)[number]
export type { SortDir }
export type SortState = Sort<SortKey>

export const DEFAULT_SORT: SortState = { key: 'score', dir: 'desc' }
export const SORT_STORAGE_KEY = 'panel.playerSort'

/** Kills per death; with no deaths the ratio is the kills. */
export const kd = (p: Pick<Player, 'kills' | 'deaths'>) => (p.deaths > 0 ? p.kills / p.deaths : p.kills)
export const fmtKd = (p: Pick<Player, 'kills' | 'deaths'>) => kd(p).toFixed(1)

const teamRank = (x: string) => (x === 'GDI' ? 0 : x === 'Nod' ? 1 : 2)

/** The direction a column starts with when it is chosen: text ascending, numbers descending. */
export const naturalDir = (k: SortKey): SortDir => (k === 'name' || k === 'team' || k === 'ping' ? 'asc' : 'desc')

const value = (p: Player, k: SortKey): number | string => {
  switch (k) {
    case 'score':
      return p.score
    case 'kd':
      return kd(p)
    case 'kills':
      return p.kills
    case 'deaths':
      return p.deaths
    case 'ping':
      return p.ping
    case 'name':
      return p.name.toLowerCase()
    case 'team':
      return teamRank(p.team)
  }
}

/** A new array; ties break by score (high first), then name, so the order is stable between updates. */
export function sortPlayers(list: readonly Player[], s: SortState): Player[] {
  const sign = s.dir === 'asc' ? 1 : -1
  return [...list].sort((a, b) => {
    const x = value(a, s.key)
    const y = value(b, s.key)
    const c = typeof x === 'string' ? x.localeCompare(y as string) : x - (y as number)
    return sign * c || b.score - a.score || a.name.localeCompare(b.name) || a.id.localeCompare(b.id)
  })
}

export function loadSort(storage: Pick<Storage, 'getItem'> | undefined = globalThis.localStorage): SortState {
  try {
    const v = JSON.parse(storage?.getItem(SORT_STORAGE_KEY) ?? 'null')
    if (v && SORT_KEYS.includes(v.key) && (v.dir === 'asc' || v.dir === 'desc')) return { key: v.key, dir: v.dir }
  } catch {
    /* unreadable: default */
  }
  return { ...DEFAULT_SORT }
}

export function saveSort(s: SortState, storage: Pick<Storage, 'setItem'> | undefined = globalThis.localStorage) {
  try {
    storage?.setItem(SORT_STORAGE_KEY, JSON.stringify(s))
  } catch {
    /* ignore */
  }
}

/** Clicking a header: the same column flips the direction, another one starts at its natural direction. */
export const nextSort = (cur: SortState, key: SortKey): SortState => sortAfterClick(cur, key, naturalDir)
