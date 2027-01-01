// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import type { ServerSummary } from '../api'
import {
  controllable,
  crowdLines,
  endsGames,
  mayRun,
  mayRunBulk,
  permOf,
  playersOn,
  refusalOf,
  runTargets,
  SERVER_ACTIONS,
} from './serverActions'

const server = (o: Partial<ServerSummary> = {}) =>
  ({
    id: 'eu-1',
    runtime: 'systemd',
    service: 'active',
    pending: null,
    state: 'online',
    players: 5,
    playersKnown: true,
    updateCommandSet: true,
    ...o,
  }) as ServerSummary
const queued = (kind: 'restart' | 'update') => ({ kind, when: 'empty' as const, since: '' })
const all = () => true
const offered = (s: ServerSummary, can: (p: string, id: string) => boolean = all) =>
  SERVER_ACTIONS.filter((a) => mayRun(a, s, can))

describe('what can be done with a server', () => {
  it('follows its state, as on its own page', () => {
    expect(offered(server())).toEqual(['stop', 'restart', 'restart_when_empty', 'update_when_empty'])
    expect(offered(server({ service: 'inactive' }))).toEqual([
      'start',
      'restart',
      'restart_when_empty',
      'update_when_empty',
    ])
    expect(offered(server({ service: 'failed' }))).toContain('start')
  })
  it('never puts one queued action in the place of another', () => {
    expect(offered(server({ pending: queued('update') }))).toEqual(['stop', 'restart', 'cancel_pending'])
  })
  it('is nothing when the commander does not run it', () => {
    expect(offered(server({ runtime: 'none' }))).toEqual([])
    expect(controllable(server({ runtime: 'none' }), all)).toBe(false)
  })
  it('needs the right on this very server', () => {
    const only = (perm: string, on: string) => (p: string, id: string) => p === perm && id === on
    expect(offered(server(), only('server.update', 'eu-1'))).toEqual(['update_when_empty'])
    expect(offered(server(), only('server.runtime', 'us-1'))).toEqual([])
    expect(offered(server({ pending: queued('update') }), only('server.runtime', 'eu-1'))).toEqual(['stop', 'restart'])
    expect(permOf('cancel_pending', { pending: queued('restart') })).toBe('server.runtime')
    expect(controllable(server(), only('server.runtime', 'us-1'))).toBe(false)
  })
  it('is sent, for a selection, only for picked servers it applies to and with the right on them', () => {
    const shown = [
      server(),
      server({ id: 'eu-2', service: 'inactive' }),
      server({ id: 'eu-3', runtime: 'none' }),
      server({ id: 'us-1' }),
      server({ id: 'eu-4' }),
    ].map((of) => ({ id: of.id, joinedAt: '', of }))
    const r = runTargets(
      'stop',
      shown,
      (e) => e.id !== 'eu-4',
      (_p, id) => id.startsWith('eu'),
    )
    expect(r.targets.map((s) => s.id)).toEqual(['eu-1'])
    expect(r.leftOut).toBe(3)
  })
  it('asks before players are thrown out', () => expect(SERVER_ACTIONS.filter(endsGames)).toEqual(['stop', 'restart']))
  it('restarts, for a selection, no server that somebody stopped; alone it may', () => {
    for (const service of ['inactive', 'failed', 'updating'] as const)
      expect(mayRunBulk('restart', server({ service }), all), service).toBe(false)
    for (const service of ['active', 'activating', 'unknown'] as const)
      expect(mayRunBulk('restart', server({ service }), all), service).toBe(true)
    expect(mayRun('restart', server({ service: 'inactive' }), all)).toBe(true)
    expect(
      runTargets(
        'restart',
        [server(), server({ id: 'eu-2', service: 'inactive' })].map((of) => ({ id: of.id, joinedAt: '', of })),
        () => true,
        all,
      ),
    ).toMatchObject({ targets: [{ id: 'eu-1' }], leftOut: 1 })
  })
})

// without its RCON connection the backend sends 0 players, whatever the game does (Instance.onState clears them)
const cut = (o: Partial<ServerSummary> = {}) => server({ state: 'connecting', players: 0, playersKnown: false, ...o })
describe('the question before a stop or restart', () => {
  it('does not call an unknown number 0', () => {
    expect(
      [server(), cut(), cut({ state: 'auth_failed' }), cut({ state: 'offline', service: 'unknown' })].map(playersOn),
    ).toEqual([5, null, null, null])
    expect(
      [cut({ service: 'inactive' }), cut({ service: 'failed' }), cut({ service: 'updating' })].map(playersOn),
    ).toEqual([0, 0, 0])
  })
  it('knows no number between the connection and the first player list', () => {
    expect(playersOn(server({ players: 0, playersKnown: false }))).toBeNull()
    expect(crowdLines([server({ players: 0, playersKnown: false })], true)).toEqual([
      { key: 'service.stopUnknown', n: 1 },
    ])
  })
  it('sums what is known and says of how many servers it is not', () => {
    expect(crowdLines([server(), server({ players: 7 }), cut(), undefined], false)).toEqual([
      { key: 'service.stopBody', n: 12 },
      { key: 'service.stopUnknownN', n: 1 },
    ])
    expect(crowdLines([cut()], true)).toEqual([{ key: 'service.stopUnknown', n: 1 }])
    expect(crowdLines([server({ players: 0 })], true)).toEqual([{ key: 'service.stopBody', n: 0 }])
  })
})

describe('right before the request', () => {
  it('leaves out a server that was confirmed as empty or unknown and has players now', () => {
    expect(refusalOf('stop', server(), all, { bulk: true, seen: 0 })).toBe('joined')
    expect(refusalOf('restart', server(), all, { bulk: true, seen: null })).toBe('counted')
    expect(refusalOf('restart', cut(), all, { bulk: true, seen: null })).toBeNull()
    expect(refusalOf('stop', server(), all, { bulk: true, seen: 3 })).toBeNull()
    expect(refusalOf('stop', server({ players: 0 }), all, { bulk: true, seen: 0 })).toBeNull()
    expect(refusalOf('restart_when_empty', server(), all, { bulk: true, seen: 0 })).toBeNull()
  })
  it('leaves out one that was confirmed as empty and is not known to be any more', () => {
    expect(refusalOf('stop', cut(), all, { bulk: true, seen: 0 })).toBe('lost')
    expect(refusalOf('stop', server({ players: 0, playersKnown: false }), all, { bulk: false, seen: 0 })).toBe('lost')
    expect(refusalOf('stop', cut(), all, { bulk: true, seen: 3 })).toBeNull()
  })
  it('leaves out one that somebody stopped meanwhile, from a bulk restart only', () => {
    expect(refusalOf('restart', server({ service: 'inactive' }), all, { bulk: true, seen: 5 })).toBe('changed')
    expect(refusalOf('restart', server({ service: 'inactive' }), all, { bulk: false })).toBeNull()
    expect(refusalOf('stop', server(), () => false, { bulk: false })).toBe('changed')
  })
  it('queues no update without a command, and tells so', () => {
    const none = server({ updateCommandSet: false })
    expect([mayRun('update_when_empty', none, all), mayRunBulk('update_when_empty', none, all)]).toEqual([true, false])
    expect(refusalOf('update_when_empty', server({ updateCommandSet: false }), all, { bulk: true })).toBe('noCommand')
    expect(refusalOf('update_when_empty', server(), all, { bulk: true })).toBeNull()
  })
})
