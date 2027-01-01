// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { beforeAll, describe, expect, it, vi } from 'vitest'
import { createMockTransport } from './index'
import type { Session } from '../api'
import { groupPeople } from '../lib/people'
import type { Player, ServerDetail, ServerSummary } from '../api/types'

// the made-up world stands still: its ticker would let players come and go between two requests
vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
const t = createMockTransport()
vi.useRealTimers()
const code = (p: Promise<unknown>) =>
  p.then(
    () => 'ok',
    (e) => `${e.code}${e.params?.field ? ':' + e.params.field : ''}`,
  )
let online: ServerDetail
let ipOnly: Player
let known: Player

beforeAll(async () => {
  await t.request('POST', '/auth/login', { username: 'admin', password: 'x' })
  const list = await t.request<ServerSummary[]>('GET', '/servers')
  for (const s of list.filter((x) => x.state === 'online' && x.players > 0)) {
    const d = await t.request<ServerDetail>('GET', `/servers/${s.id}`)
    const a = d.playerList.find((p) => !p.bot && !p.hwid && !p.steamId && !p.uuid)
    const b = d.playerList.find((p) => !p.bot && p.hwid)
    if (a && b) {
      online = d
      ipOnly = a
      known = b
      break
    }
  }
})

describe('mock behaves like the backend', () => {
  it('several names on one computer: a search for one name brings the others, one name alone is not listed', async () => {
    const all = await t.requestPaged<Session>('/history/shared?limit=200')
    const names = new Map<string, Set<string>>()
    for (const s of all.items) (names.get(s.hwid) ?? names.set(s.hwid, new Set()).get(s.hwid)!).add(s.name)
    expect(all.items.length).toBeGreaterThan(0)
    expect([...names.values()].every((n) => n.size > 1)).toBe(true)
    const joe = await t.requestPaged<Session>('/history/shared?q=joenitro')
    expect(joe.total).toBe(1)
    // the total counts all computers, whatever the page holds, and the list shows one entry for each
    expect((await t.requestPaged<Session>('/history/shared?limit=1')).total).toBe(all.total)
    expect(groupPeople(all.items, 'computer')).toHaveLength(Math.min(all.total, 200))
    // a wide search finds more computers than one answer holds: the notice about missing names shows in the mock
    expect((await t.requestPaged<Session>('/history/shared?q=.1&limit=200')).total).toBeGreaterThan(200)
    expect(groupPeople(joe.items)[0]).toMatchObject({ name: 'Nitro_Joe', aliases: ['JoeNitro', 'xX_Joe_Xx'] })
  })
  it('player ban: 400 no_identifier for an IP-only player, ok with matchIp', async () => {
    const path = `/servers/${online.id}/players/${ipOnly.id}/ban`
    expect(await code(t.request('POST', path, { reason: 'x', allServers: true, playerName: ipOnly.name }))).toBe(
      'no_identifier',
    )
    const ban = await t.request<{ matchIp: boolean; serverId: string | null }>('POST', path, {
      reason: 'x',
      allServers: true,
      matchIp: true,
      playerName: ipOnly.name,
    })
    expect(ban).toMatchObject({ matchIp: true, serverId: null })
  })
  it('player ban with an identifier needs no matchIp', async () => {
    const ban = await t.request<{ serverId: string | null }>('POST', `/servers/${online.id}/players/${known.id}/ban`, {
      reason: 'x',
      playerName: known.name,
    })
    expect(ban.serverId).toBe(online.id)
  })
  it('player ban: a session names the player; another name is 409 player_changed', async () => {
    const other = (await t.request<ServerDetail>('GET', `/servers/${online.id}`)).playerList.find(
      (p) => !p.bot && p.hwid,
    )!
    const path = `/servers/${online.id}/players/${other.id}/ban`
    expect(await code(t.request('POST', path, { reason: 'x' }))).toBe('bad_request:playerName')
    expect(await code(t.request('POST', path, { reason: 'x', playerName: 'Somebody Else' }))).toBe('player_changed')
  })
  it('ban limits: duration above ten years, no identifier', async () => {
    expect(await code(t.request('POST', '/bans', { reason: 'x', ip: '1.2.3.4', durationMinutes: 5256001 }))).toBe(
      'bad_request:durationMinutes',
    )
    expect(await code(t.request('POST', '/bans', { reason: 'x' }))).toBe('no_identifier')
  })
  it('edit server: changing host or port needs the password', async () => {
    const path = `/servers/${online.id}`
    expect(await code(t.request('PATCH', path, { host: 'new.example.com' }))).toBe('bad_request:password')
    expect(await code(t.request('PATCH', path, { rconPort: online.config.rconPort + 1 }))).toBe('bad_request:password')
    expect(await code(t.request('PATCH', path, { host: 'new.example.com', password: 'pw' }))).toBe('ok')
    expect(await code(t.request('PATCH', path, { tags: ['a'] }))).toBe('ok')
  })
  it('auto update and update_when_empty need an update command', async () => {
    const list = await t.request<ServerSummary[]>('GET', '/servers')
    const sys = list.find((s) => s.runtime === 'systemd')!
    await t.request('PATCH', `/servers/${sys.id}`, { updateCommand: '', autoUpdateWhenEmpty: false })
    expect(await code(t.request('PATCH', `/servers/${sys.id}`, { autoUpdateWhenEmpty: true }))).toBe(
      'bad_request:updateCommand',
    )
    expect(await code(t.request('POST', `/servers/${sys.id}/runtime`, { action: 'update_when_empty' }))).toBe(
      'bad_request:updateCommand',
    )
  })
  it('password change: 12 to 72 bytes', async () => {
    expect(await code(t.request('POST', '/auth/password', { current: 'a', next: 'short' }))).toBe('bad_request:next')
    expect(await code(t.request('POST', '/auth/password', { current: 'a', next: 'x'.repeat(73) }))).toBe(
      'bad_request:next',
    )
  })
})

describe('mock multiplexed stream', () => {
  it('/events?server= carries fleet, detail and log lines in one stream; without server only the fleet', async () => {
    const run = (path: string) =>
      new Promise<string[]>((resolve) => {
        const seen = new Set<string>()
        const h = t.stream('/events', {
          on: Object.fromEntries(['servers', 'detail', 'line'].map((n) => [n, () => seen.add(n)])),
          resolvePath: () => path,
        })
        setTimeout(() => {
          h.close()
          resolve([...seen].sort())
        }, 500)
      })
    expect(await run(`/events?server=${online.id}`)).toEqual(['detail', 'line', 'servers'])
    expect(await run('/events')).toEqual(['servers'])
  })
})

describe('fleet-wide history', () => {
  it('searches all servers, newest first, and honours the limit', async () => {
    const all = (await t.requestPaged<{ serverId: string; name: string; joinedAt: string }>('/history?limit=200')).items
    expect(new Set(all.map((s) => s.serverId)).size).toBeGreaterThan(5)
    expect(all.every((s, i) => i === 0 || all[i - 1]!.joinedAt >= s.joinedAt)).toBe(true)
    const one = all.find((s) => s.name.length > 3)!
    const hit = (
      await t.requestPaged<{ name: string }>(`/history?q=${encodeURIComponent(one.name.toLowerCase())}&limit=5`)
    ).items
    expect(hit.length).toBeGreaterThan(0)
    expect(hit.length).toBeLessThanOrEqual(5)
  })
})

describe('mock paging, commands and identifiers', () => {
  it('pages history with a total and a stable order, offset past the end gives an empty page', async () => {
    const a = await t.requestPaged<{ joinedAt: string }>('/history?limit=25&offset=0')
    const b = await t.requestPaged<{ joinedAt: string }>('/history?limit=25&offset=25')
    expect(a.items).toHaveLength(25)
    expect(a.total).toBe(b.total)
    expect(a.total).toBeGreaterThan(50)
    expect(a.items.at(-1)!.joinedAt >= b.items[0]!.joinedAt).toBe(true)
    const end = await t.requestPaged('/history?limit=25&offset=99999999')
    expect(end.items).toEqual([])
    expect(end.total).toBe(a.total)
    expect((await t.requestPaged('/history?limit=9999')).items).toHaveLength(200)
  })
  it('pages bans and filters the all-servers ones', async () => {
    const all = await t.requestPaged<{ serverId: string | null }>('/bans?limit=1')
    expect(all.total).toBeGreaterThan(1)
    const global = await t.requestPaged<{ serverId: string | null }>('/bans?serverId=*&limit=200')
    expect(global.items.every((x) => x.serverId === null)).toBe(true)
  })
  it('lists commands with description and syntax only for ?help=1', async () => {
    const plain = await t.request<{ commands: string[] }>('GET', `/servers/${online.id}/commands`)
    expect(typeof plain.commands[0]).toBe('string')
    expect(plain.commands.length).toBeGreaterThanOrEqual(62)
    const rich = await t.request<{ commands: { name: string; help: string; syntax: string }[] }>(
      'GET',
      `/servers/${online.id}/commands?help=1`,
    )
    const kb = rich.commands.find((c) => c.name === 'kickban')!
    expect(kb.help).not.toContain('Syntax')
    expect(kb.syntax).toMatch(/^KickBan /)
  })
  it('player ban with identifiers stores only the chosen ones', async () => {
    const fresh = (await t.request<ServerDetail>('GET', `/servers/${online.id}`)).playerList.find(
      (p) => !p.bot && p.hwid,
    )!
    const path = `/servers/${online.id}/players/${fresh.id}/ban`
    expect(await code(t.request('POST', path, { reason: 'x', identifiers: ['bogus'], playerName: fresh.name }))).toBe(
      'bad_request:identifiers',
    )
    expect(await code(t.request('POST', path, { reason: 'x', identifiers: [], playerName: fresh.name }))).toBe(
      'no_identifier',
    )
    const ban = await t.request<{ hwid: string; ip: string; matchIp: boolean }>('POST', path, {
      reason: 'x',
      identifiers: ['hwid'],
      playerName: fresh.name,
    })
    expect(ban).toMatchObject({ hwid: fresh.hwid, ip: '', matchIp: false })
  })
})

describe('mock role: moderator bound to one tag', () => {
  const m = createMockTransport('moderator')
  /** The players come and go with the time: on a nearly empty server nobody may have a hardware id. */
  const fullest = (list: ServerSummary[]) =>
    list.filter((s) => s.state === 'online').sort((a, b) => b.players - a.players)[0]!
  it('sees only servers with the tag, and no identifier value anywhere', async () => {
    await m.request('POST', '/auth/login', { username: 'mod', password: 'x' })
    const me = await m.request<{
      user: string
      servers: Record<string, string[]>
      globalPermissions: string[]
      ban: { all: boolean }
    }>('GET', '/auth/me')
    expect(me.user).toBe('mod')
    expect(me.globalPermissions).toEqual([])
    expect(me.ban.all).toBe(false)
    const list = await m.request<ServerSummary[]>('GET', '/servers')
    expect(list.length).toBeGreaterThan(0)
    expect(list.length).toBeLessThan(130)
    expect(list.every((s) => s.tags.includes('eu'))).toBe(true)
    expect(Object.keys(me.servers).sort()).toEqual(list.map((s) => s.id).sort())
    const on = fullest(list)
    const d = await m.request<ServerDetail>('GET', `/servers/${on.id}`)
    expect(
      JSON.stringify(
        d.playerList
          .map((p) => [p.ip, p.hwid, p.uuid, p.steamId])
          .flat()
          .filter(Boolean),
      ),
    ).toBe('[]')
    expect(d.playerList.some((p) => p.keys?.hwid?.startsWith('k_'))).toBe(true)
    const hist = await m.requestPaged<{ ip: string; hwid: string; id: number; keys?: unknown }>(
      `/servers/${on.id}/history`,
    )
    expect(hist.items.every((s) => !s.ip && !s.hwid && s.id > 0)).toBe(true)
    const bans = await m.requestPaged<{ hwid: string; ip: string; canLift: boolean }>('/bans')
    expect(bans.items.every((b) => !b.hwid && !b.ip && !b.canLift)).toBe(true)
  })
  it('a server outside the tag does not exist, global-only things and bans beyond the reach are forbidden', async () => {
    const list = await m.request<ServerSummary[]>('GET', '/servers')
    expect(await code(m.request('POST', '/servers', { name: 'x', host: 'h', rconPort: 1, password: 'p' }))).toBe(
      'forbidden',
    )
    expect(await code(m.request('POST', '/bans', { reason: 'x', hwid: 'h1', reach: 'all' }))).toBe('forbidden')
    // a tag nobody carries answers like one outside the scope (no oracle for names), and typed values need the permission (C1)
    expect(await code(m.request('POST', '/bans', { reason: 'x', reach: 'tags', tags: ['nowhere'] }))).toBe('forbidden')
    expect(await code(m.request('POST', '/bans', { reason: 'x', reach: 'server', serverId: 'no-such-server' }))).toBe(
      'forbidden',
    )
    expect(await code(m.request('POST', '/bans', { reason: 'x', hwid: 'h1', reach: 'tags', tags: ['eu'] }))).toBe(
      'forbidden',
    )
    const on = fullest(list)
    const hist = await m.requestPaged<Session>(`/servers/${on.id}/history`)
    const known = hist.items.find((s) => s.keys?.hwid)! // the players are random: not everyone has a hardware id
    expect(
      await code(
        m.request('POST', '/bans', {
          reason: 'x',
          sessionId: known.id,
          identifiers: ['hwid'],
          reach: 'tags',
          tags: ['eu'],
        }),
      ),
    ).toBe('ok')
    const rows = await m.requestPaged<Record<string, unknown>>('/bans')
    expect(rows.items.every((b) => !('keys' in b) && b.known && !b.hwid && !b.ip)).toBe(true)
    expect(await code(m.request('GET', '/updates'))).toBe('forbidden')
    expect(await code(m.request('POST', `/servers/${list[0]!.id}/console`, { command: 'ping' }))).toBe('forbidden')
  })
})
