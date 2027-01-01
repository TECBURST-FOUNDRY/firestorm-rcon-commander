// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { beforeEach, describe, expect, it, vi } from 'vitest'
import { bulkEnd, closeJob, heldEnter, NotSent, runBulk, secondClick } from './bulk'
import { refusal, Refused, sendAction, sendBan, useInFlight } from './playerActions'

const { action, banPlayer } = vi.hoisted(() => ({ action: vi.fn(), banPlayer: vi.fn() }))
vi.mock('../api', () => ({ api: { action, banPlayer } }))

const players = [
  { id: '1', name: 'Ann', joinedAt: 'x' },
  { id: '2', name: 'Bob' },
  { id: '3', name: 'Cid' },
]

describe('bulk action', () => {
  beforeEach(() => {
    action.mockReset()
    banPlayer.mockReset()
  })
  it('goes on after a failure and says which player failed: an error of the API and a refusal of the game', async () => {
    action.mockImplementation((_s: string, b: { playerId: string }) =>
      b.playerId === '1'
        ? Promise.resolve({ output: 'Kicked Ann' })
        : b.playerId === '2'
          ? Promise.reject(new Error('409'))
          : Promise.resolve({ output: 'Error: Player not found' }),
    )
    const steps: number[] = []
    const r = await runBulk(
      players,
      (p) => sendAction('srv', 'kick', p),
      (n) => steps.push(n),
    )
    expect(r.ok.map((p) => p.name)).toEqual(['Ann'])
    expect(r.failed.map((f) => f.target.name)).toEqual(['Bob', 'Cid'])
    expect(r.failed[1]!.error).toBeInstanceOf(Refused)
    expect((r.failed[1]!.error as Error).message).toBe('Player not found')
    expect(steps).toEqual([1, 2, 3])
  })
  it('sends one request at a time, each with whom the list showed', async () => {
    let open = 0
    let most = 0
    action.mockImplementation(async () => {
      most = Math.max(most, ++open)
      await Promise.resolve()
      open--
      return { output: 'ok' }
    })
    await runBulk(players, (p) => sendAction('srv', 'warn', p, 'Hi'))
    expect(most).toBe(1)
    expect(action.mock.calls[0]).toEqual([
      'srv',
      { action: 'warn', playerId: '1', text: 'Hi', playerName: 'Ann', playerJoinedAt: 'x', announce: undefined },
    ])
  })
  it('stops when told to', async () => {
    action.mockResolvedValue({ output: 'ok' })
    let n = 0
    const r = await runBulk(
      players,
      (p) => sendAction('srv', 'kick', p),
      () => {
        n++
      },
      () => n >= 1,
    )
    expect(r.ok).toHaveLength(1)
    expect(r.unsent.map((p) => p.name)).toEqual(['Bob', 'Cid'])
    expect(action).toHaveBeenCalledTimes(1)
  })
  it('counts one as not sent that was stopped while it was still looking', async () => {
    let stop = false
    let sent = 0
    const r = await runBulk(
      players,
      async (p, stopped) => {
        if (p.id === '2') stop = true
        await Promise.resolve()
        if (stopped()) throw new NotSent()
        sent++
      },
      undefined,
      () => stop,
    )
    expect([r.ok.length, r.failed.length, sent]).toEqual([1, 0, 1])
    expect(r.unsent.map((p) => p.name)).toEqual(['Bob', 'Cid'])
  })
  it('bans through the call for one player, with name and time of joining', async () => {
    banPlayer.mockResolvedValue({})
    await sendBan('srv', players[0]!, { reason: 'Spam', identifiers: ['hwid'] })
    expect(banPlayer).toHaveBeenCalledWith('srv', '1', {
      reason: 'Spam',
      identifiers: ['hwid'],
      playerName: 'Ann',
      playerJoinedAt: 'x',
    })
  })
})

it('reads a refusal of the game', () => {
  expect(refusal('Error: Player is not human')).toBe('Player is not human')
  expect(refusal('Kicked Error: x')).toBeNull()
})

it('tells the end: quietly, by name, or in a message when the dialog is gone', () => {
  const r = { ok: [1], failed: [], unsent: [] }
  expect(bulkEnd(r, false)).toBe('ok')
  expect(bulkEnd({ ...r, unsent: [2] }, false)).toBe('show')
  expect(bulkEnd({ ...r, failed: [{ target: 2, error: 'x' }] }, false)).toBe('show')
  expect(bulkEnd({ ...r, unsent: [2] }, true)).toBe('gone')
})

it('a held Enter answers no question', () => {
  expect(heldEnter({ key: 'Enter', repeat: true, target: { tagName: 'INPUT' } })).toBe(true)
  expect(heldEnter({ key: 'Enter', repeat: false, target: { tagName: 'INPUT' } })).toBe(false)
  expect(heldEnter({ key: 'Enter', repeat: true, target: { tagName: 'TEXTAREA' } })).toBe(false)
  expect(heldEnter({ key: 'a', repeat: true })).toBe(false)
})

it('sends the same action for the same player once at a time, and holds up nobody else', async () => {
  const sent: string[] = []
  const ends: (() => void)[] = []
  const f = useInFlight()
  const go = (id: string, action: string, server = 'srv') =>
    f.once(server, id, action, () => {
      sent.push(`${server} ${id} ${action}`)
      return new Promise<void>((r) => {
        ends.push(r)
      })
    })
  const all = [go('1', 'team'), go('1', 'team'), go('2', 'team'), go('1', 'kill'), go('1', 'team', 'srv2')]
  expect(sent).toEqual(['srv 1 team', 'srv 2 team', 'srv 1 kill', 'srv2 1 team'])
  expect([
    f.busy('srv', '1'),
    f.busy('srv', '2'),
    f.busy('srv', '12'),
    f.busy('srv2', '2'),
    f.busy('srv', undefined),
  ]).toEqual([true, true, false, false, false])
  ends.forEach((e) => e())
  expect(await Promise.all(all)).toEqual([true, false, true, true, true])
  expect(f.busy('srv', '1')).toBe(false)
  await expect(f.once('srv', '1', 'team', () => Promise.reject(new Error('x')))).rejects.toThrow('x')
  expect(f.busy('srv', '1')).toBe(false)
})

it('closing stops the run, closing again leaves it although its request hangs', () => {
  const job = { stopped: false, hidden: false }
  closeJob(job)
  expect(job).toEqual({ stopped: true, hidden: false })
  closeJob(job)
  expect(job).toEqual({ stopped: true, hidden: true })
})

it('drops only the second click on a button', () => {
  const on = (button: boolean) => ({ closest: () => (button ? {} : null) })
  expect(secondClick({ detail: 2, target: on(true) })).toBe(true)
  expect(secondClick({ detail: 1, target: on(true) })).toBe(false)
  expect(secondClick({ detail: 0, target: on(true) })).toBe(false) // the keyboard
  expect(secondClick({ detail: 2, target: on(false) })).toBe(false)
})
