// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import type { Player } from '../api'
import { DEFAULT_SORT, fmtKd, kd, loadSort, nextSort, saveSort, sortPlayers } from './playerSort'

const p = (id: string, o: Partial<Player>): Player => ({
  id,
  name: id,
  team: 'GDI',
  ping: 50,
  score: 0,
  kills: 0,
  deaths: 0,
  credits: 0,
  admin: false,
  muted: false,
  bot: false,
  ip: '',
  hwid: '',
  steamId: '',
  uuid: '',
  joinedAt: null,
  ...o,
})
const ids = (l: Player[]) => l.map((x) => x.id).join(',')

describe('K/D', () => {
  it('is kills when there are no deaths, else kills per death, one decimal', () => {
    expect(kd(p('a', { kills: 12, deaths: 0 }))).toBe(12)
    expect(fmtKd(p('a', { kills: 12, deaths: 0 }))).toBe('12.0')
    expect(fmtKd(p('a', { kills: 10, deaths: 3 }))).toBe('3.3')
    expect(fmtKd(p('a', { kills: 0, deaths: 0 }))).toBe('0.0')
  })
})

describe('sortPlayers', () => {
  const l = [
    p('a', { score: 10, kills: 9, deaths: 3, ping: 90, team: 'Nod' }),
    p('b', { score: 30, kills: 5, deaths: 0, ping: 20 }),
    p('c', { score: 20, kills: 8, deaths: 2, ping: 150, team: 'Spectator' }),
  ]
  it('default is score descending', () => expect(ids(sortPlayers(l, DEFAULT_SORT))).toBe('b,c,a'))
  it('by K/D with deaths 0 = kills', () => expect(ids(sortPlayers(l, { key: 'kd', dir: 'desc' }))).toBe('b,c,a')) // 5, 4, 3
  it('by ping ascending and descending', () => {
    expect(ids(sortPlayers(l, { key: 'ping', dir: 'asc' }))).toBe('b,a,c')
    expect(ids(sortPlayers(l, { key: 'ping', dir: 'desc' }))).toBe('c,a,b')
  })
  it('by team: GDI, Nod, rest', () => expect(ids(sortPlayers(l, { key: 'team', dir: 'asc' }))).toBe('b,a,c'))
  it('by name ignores case', () =>
    expect(ids(sortPlayers([p('x', { name: 'beta' }), p('y', { name: 'Alpha' })], { key: 'name', dir: 'asc' }))).toBe(
      'y,x',
    ))
  it('does not change its input and breaks ties by score', () => {
    const t = [p('a', { kills: 5, score: 1 }), p('b', { kills: 5, score: 9 })]
    expect(ids(sortPlayers(t, { key: 'kills', dir: 'desc' }))).toBe('b,a')
    expect(ids(t)).toBe('a,b')
  })
})

describe('nextSort and storage', () => {
  it('same column flips, a new column starts at its natural direction', () => {
    expect(nextSort({ key: 'score', dir: 'desc' }, 'score')).toEqual({ key: 'score', dir: 'asc' })
    expect(nextSort({ key: 'score', dir: 'desc' }, 'name')).toEqual({ key: 'name', dir: 'asc' })
    expect(nextSort({ key: 'name', dir: 'asc' }, 'kd')).toEqual({ key: 'kd', dir: 'desc' })
  })
  it('round-trips and falls back to the default on junk', () => {
    const m = new Map<string, string>()
    const st = { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v) }
    saveSort({ key: 'kd', dir: 'asc' }, st)
    expect(loadSort(st)).toEqual({ key: 'kd', dir: 'asc' })
    m.set('panel.playerSort', '{"key":"nope","dir":"up"}')
    expect(loadSort(st)).toEqual(DEFAULT_SORT)
    m.set('panel.playerSort', 'not json')
    expect(loadSort(st)).toEqual(DEFAULT_SORT)
  })
})
