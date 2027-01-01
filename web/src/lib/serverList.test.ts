// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import type { LocationQuery } from 'vue-router'
import type { ServerSummary } from '../api'
import { sortRows } from './dataTable'
import {
  ALL_SERVERS,
  filterServers,
  fmtServerFilter,
  isFiltered,
  parseServerFilter,
  savedServerSort,
  serverValue,
  type ServerSort,
} from './serverList'
import { patched } from './urlState'

const server = (name: string, o: Partial<ServerSummary> = {}) =>
  ({
    id: name.toLowerCase(),
    name,
    serverName: '',
    state: 'online',
    playersKnown: (o.state ?? 'online') === 'online',
    host: '192.0.2.7',
    map: 'CQ-Field',
    players: 0,
    maxPlayers: 32,
    build: 1,
    tags: [],
    runtime: 'none',
    service: 'unknown',
    updateAvailable: false,
    ...o,
  }) as unknown as ServerSummary
const list = [
  server('EU 2', { players: 4, maxPlayers: 8, tags: ['eu'] }),
  server('EU 10', { players: 10, updateAvailable: true, tags: ['eu'] }),
  server('US 1', { state: 'offline', players: 30 }),
]
const names = (l: ServerSummary[]) => l.map((s) => s.name)
const order = (k: ServerSort, dir: 'asc' | 'desc') =>
  names(
    sortRows(
      list,
      (s) => serverValue(s, k),
      dir,
      (s) => s.name,
    ),
  )

describe('the table of servers', () => {
  it('filters by state, players, update and tag together', () => {
    const f = (o: object) => names(filterServers(list, '', { ...ALL_SERVERS, ...o }, false))
    expect(f({ state: 'offline' })).toEqual(['US 1'])
    expect(f({ state: 'online', players: true, tag: 'eu' })).toEqual(['EU 2', 'EU 10'])
    expect(f({ update: true })).toEqual(['EU 10'])
  })
  it('does not find a server by its address in private mode', () => {
    expect(filterServers(list, '192.0', ALL_SERVERS, false)).toHaveLength(3)
    expect(filterServers(list, '192.0', ALL_SERVERS, true)).toHaveLength(0)
  })
  it('keeps the filter in the address, and an old link to a tag works', () => {
    expect(parseServerFilter({ tag: 'eu' })).toEqual({ ...ALL_SERVERS, tag: 'eu' })
    const f = { state: 'online', players: true, update: true, tag: 'eu' } as const
    expect(parseServerFilter(patched({}, fmtServerFilter(f)) as LocationQuery)).toEqual(f)
    expect(Object.values(fmtServerFilter(ALL_SERVERS)).filter(Boolean)).toEqual([])
    expect([isFiltered(ALL_SERVERS), isFiltered(f)]).toEqual([false, true])
  })
  it('sorts numbers in names as numbers, and old numbers of an offline server last', () => {
    expect(order('name', 'asc')).toEqual(['EU 2', 'EU 10', 'US 1'])
    expect(order('players', 'desc')).toEqual(['EU 10', 'EU 2', 'US 1'])
    expect(order('fill', 'desc')).toEqual(['EU 2', 'EU 10', 'US 1'])
    expect(order('state', 'asc')).toEqual(['EU 2', 'EU 10', 'US 1'])
  })
  it('begins in the order this browser knows, from before the table too', () => {
    expect(savedServerSort('map.desc', 'players')).toEqual({ key: 'map', dir: 'desc' })
    expect(savedServerSort(null, 'fill')).toEqual({ key: 'fill', dir: 'desc' })
    expect(savedServerSort('x.asc', 'x')).toEqual({ key: 'name', dir: 'asc' })
  })
})
