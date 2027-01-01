// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { defaultChosen, type KnownIds } from './banIds'
import { historyBanBody } from './historyBan'

const common = { name: 'Zed', reason: 'cheat', reach: 'tags' as const, tags: ['eu'], durationMinutes: 10080 }
const seen: KnownIds = { hwid: 'H', steamId: '', uuid: 'U', ip: '10.9.9.9' }
const target = { hwid: 'H', steamId: '', uuid: 'U', ip: '10.9.9.9', sessionId: 41, aliasSessions: [40, 39] }

describe('history ban request (HistoryBanDialog)', () => {
  it('names the session even when the values are visible, and sends no values', () => {
    const body = historyBanBody(target, common, defaultChosen(seen), seen)
    expect(body).toMatchObject({
      sessionId: 41,
      identifiers: ['hwid', 'uuid'],
      aliasSessions: [40, 39],
      reach: 'tags',
      tags: ['eu'],
    })
    for (const k of ['hwid', 'steamId', 'uuid', 'ip', 'matchIp', 'aliasKeys']) expect(body).not.toHaveProperty(k)
  })
  it('sends the same request for a row whose values are hidden', () => {
    const hidden: KnownIds = { hwid: 'k_h', steamId: '', uuid: 'k_u', ip: 'k_i' }
    const body = historyBanBody({ ...target, hwid: '', uuid: '', ip: '' }, common, defaultChosen(hidden), hidden)
    expect(body).toMatchObject({ sessionId: 41, identifiers: ['hwid', 'uuid'] })
  })
  it('asks for the ip only when it is checked, and names no alias sessions when there are none', () => {
    const body = historyBanBody(
      { ...target, aliasSessions: [] },
      common,
      { hwid: false, steamId: false, uuid: true, ip: true },
      seen,
    )
    expect(body.identifiers).toEqual(['uuid', 'ip'])
    expect(body).not.toHaveProperty('aliasSessions')
  })
})

// The dialog is used by Find player, the offline sheet and the history tab. There is no component test harness here,
// so pin that it builds its request with historyBanBody and never with typed values.
describe('HistoryBanDialog', () => {
  const src = readFileSync(new URL('../components/HistoryBanDialog.vue', import.meta.url), 'utf8')
  it('bans through historyBanBody and does not send typed values', () => {
    expect(src).toContain('historyBanBody(')
    expect(src).not.toContain('banIdsBody')
    expect(src).not.toMatch(/createBan\(\{[^}]*\.\.\.x/)
    expect(src.match(/api\.createBan\(/g)).toHaveLength(1)
  })
})
