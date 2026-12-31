// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { beforeEach, describe, expect, it, vi } from 'vitest'
import { runBulk } from './bulk'
import { refusal, Refused, sendAction, sendBan } from './playerActions'

const { action, banPlayer } = vi.hoisted(() => ({ action: vi.fn(), banPlayer: vi.fn() }))
vi.mock('../api', () => ({ api: { action, banPlayer } }))

const players = [{ id: '1', name: 'Ann', joinedAt: 'x' }, { id: '2', name: 'Bob' }, { id: '3', name: 'Cid' }]

describe('bulk action', () => {
  beforeEach(() => { action.mockReset(); banPlayer.mockReset() })
  it('goes on after a failure and says which player failed: an error of the API and a refusal of the game', async () => {
    action.mockImplementation((_s: string, b: { playerId: string }) => (b.playerId === '1' ? Promise.resolve({ output: 'Kicked Ann' }) : b.playerId === '2' ? Promise.reject(new Error('409')) : Promise.resolve({ output: 'Error: Player not found' })))
    const steps: number[] = []
    const r = await runBulk(players, (p) => sendAction('srv', 'kick', p), (n) => steps.push(n))
    expect(r.ok.map((p) => p.name)).toEqual(['Ann'])
    expect(r.failed.map((f) => f.target.name)).toEqual(['Bob', 'Cid'])
    expect(r.failed[1]!.error).toBeInstanceOf(Refused)
    expect((r.failed[1]!.error as Error).message).toBe('Player not found')
    expect(steps).toEqual([1, 2, 3])
  })
  it('sends one request at a time, each with whom the list showed', async () => {
    let open = 0; let most = 0
    action.mockImplementation(async () => { most = Math.max(most, ++open); await Promise.resolve(); open--; return { output: 'ok' } })
    await runBulk(players, (p) => sendAction('srv', 'warn', p, 'Hi'))
    expect(most).toBe(1)
    expect(action.mock.calls[0]).toEqual(['srv', { action: 'warn', playerId: '1', text: 'Hi', playerName: 'Ann', playerJoinedAt: 'x', announce: undefined }])
  })
  it('stops when told to', async () => {
    action.mockResolvedValue({ output: 'ok' })
    let n = 0
    const r = await runBulk(players, (p) => sendAction('srv', 'kick', p), () => { n++ }, () => n >= 1)
    expect(r.ok).toHaveLength(1)
    expect(action).toHaveBeenCalledTimes(1)
  })
  it('bans through the call for one player, with name and time of joining', async () => {
    banPlayer.mockResolvedValue({})
    await sendBan('srv', players[0]!, { reason: 'Spam', identifiers: ['hwid'] })
    expect(banPlayer).toHaveBeenCalledWith('srv', '1', { reason: 'Spam', identifiers: ['hwid'], playerName: 'Ann', playerJoinedAt: 'x' })
  })
})

it('reads a refusal of the game', () => {
  expect(refusal('Error: Player is not human')).toBe('Player is not human')
  expect(refusal('Kicked Error: x')).toBeNull()
})
