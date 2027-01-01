// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import type { Session } from '../api'
import { aliasLeftOut, aliasSessions, groupPeople, MAX_ALIAS_SESSIONS } from './people'

let nextId = 1_000_000 // like in the database, every session has its own id
const s = (o: Partial<Session>): Session => ({
  id: nextId++,
  serverId: 's1',
  playerId: '1',
  name: 'A',
  team: 'GDI',
  ip: '',
  hwid: '',
  uuid: '',
  steamId: '',
  joinedAt: '2026-12-01T10:00:00Z',
  leftAt: '2026-12-01T11:00:00Z',
  ...o,
})

describe('groupPeople', () => {
  it('joins sessions that share an identifier, across servers, and lists aliases', () => {
    const l = [
      s({ name: 'Old', hwid: 'H1', joinedAt: '2026-12-01T10:00:00Z' }),
      s({ name: 'Mid', hwid: 'H1', steamId: 'S1', serverId: 's2', joinedAt: '2026-12-02T10:00:00Z' }),
      s({ name: 'New', steamId: 's1', serverId: 's3', joinedAt: '2026-12-03T10:00:00Z' }), // case-insensitive, links via the steam id
      s({ name: 'Other', hwid: 'H9', joinedAt: '2026-12-02T12:00:00Z' }),
    ]
    const p = groupPeople(l)
    expect(p).toHaveLength(2)
    expect(p[0]).toMatchObject({
      name: 'New',
      aliases: ['Mid', 'Old'],
      serverIds: ['s3', 's2', 's1'],
      hwid: 'H1',
      steamId: 's1',
    })
    expect(p[1]!.name).toBe('Other')
  })
  it('links a computer whose shared keys match nothing else by the session both lists hold', () => {
    const hit = s({ id: 5, name: 'Joe', hwid: 'H1' })
    const p = groupPeople([
      hit,
      s({ id: 5, name: 'Joe', keys: { hwid: 'k_x' } }),
      s({ id: 6, name: 'Smurf', serverId: 's2', joinedAt: '2026-11-01T00:00:00Z', keys: { hwid: 'k_x' } }),
    ])
    expect(p).toHaveLength(1)
    expect(p[0]).toMatchObject({ name: 'Joe', aliases: ['Smurf'], hwid: 'H1' })
    expect(p[0]!.sessions).toHaveLength(2)
    expect(p[0]!.sessions[0]).toBe(hit)
  })
  it('keeps two computers of one person apart in the list of computers, by value or by key', () => {
    const l = [
      s({ name: 'Joe', hwid: 'H1', steamId: 'S1', uuid: 'U1' }),
      s({ name: 'Smurf', hwid: 'h1', steamId: 'S1' }),
      s({ name: 'Laptop', hwid: 'H2', steamId: 'S1', uuid: 'U1' }),
      s({ name: 'Lap2', hwid: 'H2' }),
    ]
    const hidden = l.map((x) => ({
      ...x,
      hwid: '',
      steamId: '',
      uuid: '',
      keys: { hwid: x.hwid.toLowerCase(), steamId: x.steamId, uuid: x.uuid },
    }))
    for (const rows of [l, hidden]) {
      expect(groupPeople(rows)).toHaveLength(1)
      const pcs = groupPeople(rows, 'computer')
      expect(pcs.map((p) => [p.name, ...p.aliases].sort())).toEqual([
        ['Joe', 'Smurf'],
        ['Lap2', 'Laptop'],
      ])
    }
  })
  it('does not join on IP or on empty identifiers', () => {
    const p = groupPeople([
      s({ name: 'A', ip: '1.1.1.1' }),
      s({ name: 'B', ip: '1.1.1.1', joinedAt: '2026-12-02T10:00:00Z' }),
    ])
    expect(p).toHaveLength(2)
  })
  it('is online while a session is open', () => {
    const p = groupPeople([s({ hwid: 'H', leftAt: null }), s({ hwid: 'H', joinedAt: '2026-11-01T00:00:00Z' })])
    expect(p[0]).toMatchObject({ online: true, lastSeen: null })
  })
})

describe('aliasSessions', () => {
  it('names the session of every older, different identifier so every alias gets banned', () => {
    const base = { serverId: 'a', playerId: '1', team: 'GDI', ip: '', leftAt: '2026-01-01T00:00:00Z' }
    const people = groupPeople([
      { ...base, id: 3, name: 'New', hwid: 'h2', steamId: 's1', uuid: '', joinedAt: '2026-01-03T00:00:00Z' },
      { ...base, id: 2, name: 'Old', hwid: 'h1', steamId: 's1', uuid: 'u1', joinedAt: '2026-01-02T00:00:00Z' },
    ])
    expect(people).toHaveLength(1)
    expect(people[0]!.hwid).toBe('h2')
    expect(people[0]!.sessionId).toBe(3)
    expect(people[0]!.aliasSessions).toEqual([2]) // h1 is older; s1 and u1 are the newest of their kind seen
  })
})

describe('people without identifier values (keys only)', () => {
  const k = (hwid?: string, uuid?: string) => ({ ip: 'k_ip', hwid, uuid })
  it('groups aliases by key, shows nothing but keys, and offers the alias sessions for the ban', () => {
    const l = [
      s({ id: 3, name: 'New', keys: k('k_h2', 'k_u1'), joinedAt: '2026-12-03T10:00:00Z' }),
      s({ id: 2, name: 'Old', keys: k('k_h1', 'k_u1'), joinedAt: '2026-12-02T10:00:00Z' }),
      s({ id: 1, name: 'Other', keys: k('k_h9'), joinedAt: '2026-12-01T10:00:00Z' }),
    ]
    const p = groupPeople(l)
    expect(p).toHaveLength(2)
    expect(p[0]).toMatchObject({ name: 'New', aliases: ['Old'], sessionId: 3, hwid: '', ip: '' })
    expect(p[0]!.keys).toMatchObject({ hwid: 'k_h2', uuid: 'k_u1' })
    expect(p[0]!.aliasSessions).toEqual([2])
  })
})

describe('people with more alias sessions than the server takes (m-b)', () => {
  // an HWID spoofer: 25 sessions with a new HWID each, linked by one UUID
  const spoofer = Array.from({ length: 25 }, (_, i) =>
    s({
      id: i + 1,
      name: `P${i}`,
      hwid: `h${i}`,
      uuid: 'u',
      joinedAt: `2026-12-01T10:${String(i).padStart(2, '0')}:00Z`,
    }),
  )
  it('names at most the server limit, newest first, and counts what was left out', () => {
    const [p] = groupPeople(spoofer)
    expect(p!.sessionId).toBe(25)
    expect(p!.aliasSessions).toHaveLength(MAX_ALIAS_SESSIONS)
    expect(p!.aliasSessions[0]).toBe(24)
    expect(p!.aliasSessions.at(-1)).toBe(25 - MAX_ALIAS_SESSIONS)
    expect(p!.aliasLeftOut).toBe(25 - 1 - MAX_ALIAS_SESSIONS)
    expect(aliasSessions(spoofer.slice().reverse())).toEqual(p!.aliasSessions)
    expect(aliasLeftOut(spoofer.slice(0, 5))).toBe(0)
  })
})
