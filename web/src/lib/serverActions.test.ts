// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import type { ServerSummary } from '../api'
import { controllable, endsGames, mayRun, permOf, playersOn, runTargets, SERVER_ACTIONS } from './serverActions'

const server = (o: Partial<ServerSummary> = {}) => ({ id: 'eu-1', runtime: 'systemd', service: 'active', pending: null, state: 'online', players: 5, ...o }) as ServerSummary
const queued = (kind: 'restart' | 'update') => ({ kind, when: 'empty' as const, since: '' })
const all = () => true
const offered = (s: ServerSummary, can: (p: string, id: string) => boolean = all) => SERVER_ACTIONS.filter((a) => mayRun(a, s, can))

describe('what can be done with a server', () => {
  it('follows its state, as on its own page', () => {
    expect(offered(server())).toEqual(['stop', 'restart', 'restart_when_empty', 'update_when_empty'])
    expect(offered(server({ service: 'inactive' }))).toEqual(['start', 'restart', 'restart_when_empty', 'update_when_empty'])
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
    const shown = [server(), server({ id: 'eu-2', service: 'inactive' }), server({ id: 'eu-3', runtime: 'none' }), server({ id: 'us-1' }), server({ id: 'eu-4' })].map((of) => ({ id: of.id, joinedAt: '', of }))
    const r = runTargets('stop', shown, (e) => e.id !== 'eu-4', (_p, id) => id.startsWith('eu'))
    expect(r.targets.map((s) => s.id)).toEqual(['eu-1'])
    expect(r.leftOut).toBe(3)
  })
  it('asks before players are thrown out', () => expect(SERVER_ACTIONS.filter(endsGames)).toEqual(['stop', 'restart']))
  it('counts the players of a game that runs, also while its connection is lost, and forgets a deleted server', () => {
    expect(playersOn([server(), server({ state: 'connecting', players: 7 }), server({ state: 'auth_failed', players: 1 }), undefined])).toBe(13)
    expect(playersOn([server({ state: 'offline', service: 'inactive', players: 9 }), server({ service: 'updating' })])).toBe(0)
  })
})
