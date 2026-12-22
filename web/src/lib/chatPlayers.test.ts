// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import type { Player } from '../api'
import { playerLink, resolveChatPlayer } from './chatPlayers'

const p = (id: string, name: string) => ({ id, name }) as Player
const online = [p('5', 'Anna'), p('7', 'Bob'), p('9', 'Twin'), p('10', 'Twin')]

describe('chat name resolution', () => {
  it('matches by id when the name fits', () => {
    expect(resolveChatPlayer(online, { playerId: '7', name: 'Bob' })?.id).toBe('7')
  })
  it('falls back to the exact name when the id is gone or taken by someone else', () => {
    expect(resolveChatPlayer(online, { playerId: '99', name: 'Anna' })?.id).toBe('5')
    expect(resolveChatPlayer(online, { playerId: '7', name: 'Anna' })?.id).toBe('5')
  })
  it('does not hand an id reused by another person to the one who spoke', () => {
    expect(resolveChatPlayer(online, { playerId: '7', name: 'Carl' })).toBeUndefined()
  })
  it('is case-exact and treats a name shared by two players as unknown', () => {
    expect(resolveChatPlayer(online, { playerId: '99', name: 'anna' })).toBeUndefined()
    expect(resolveChatPlayer(online, { playerId: '99', name: 'Twin' })).toBeUndefined()
    expect(resolveChatPlayer(online, { playerId: '10', name: 'Twin' })?.id).toBe('10')
  })
  it('nobody online resolves to nothing', () => {
    expect(resolveChatPlayer([], { playerId: '1', name: 'Anna' })).toBeUndefined()
  })
  it('links to the players tab with ?player=', () => {
    expect(playerLink('my srv', '5')).toEqual({ path: '/servers/my%20srv/players', query: { player: '5' } })
  })
})
