// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { banIdsBody, canBanBy, chosenList, defaultChosen, type KnownIds } from './banIds'

const all: KnownIds = { hwid: 'H', steamId: 'S', uuid: 'U', ip: '1.2.3.4' }
const ipOnly: KnownIds = { hwid: '', steamId: '', uuid: '', ip: '1.2.3.4' }

describe('ban identifiers', () => {
  it('checks every known hwid, steamId and uuid by default, never the ip', () => {
    expect(defaultChosen(all)).toEqual({ hwid: true, steamId: true, uuid: true, ip: false })
    expect(defaultChosen({ ...all, steamId: '' })).toEqual({ hwid: true, steamId: false, uuid: true, ip: false })
    expect(defaultChosen(ipOnly)).toEqual({ hwid: false, steamId: false, uuid: false, ip: false })
  })
  it('needs at least one known identifier checked', () => {
    expect(canBanBy(defaultChosen(all), all)).toBe(true)
    expect(canBanBy(defaultChosen(ipOnly), ipOnly)).toBe(false) // only the ip is known and it is unchecked
    expect(canBanBy({ hwid: false, steamId: false, uuid: false, ip: true }, ipOnly)).toBe(true)
    expect(canBanBy({ hwid: true, steamId: false, uuid: false, ip: false }, ipOnly)).toBe(false) // checked but unknown
  })
  it('lists only checked and known identifiers', () => {
    expect(chosenList({ hwid: true, steamId: true, uuid: false, ip: true }, { ...all, steamId: '' })).toEqual([
      'hwid',
      'ip',
    ])
  })
  it('sends only what is checked; the ip implies matchIp', () => {
    expect(banIdsBody(all, defaultChosen(all))).toEqual({
      hwid: 'H',
      steamId: 'S',
      uuid: 'U',
      ip: undefined,
      matchIp: false,
    })
    expect(banIdsBody(all, { hwid: false, steamId: false, uuid: true, ip: true })).toEqual({
      hwid: undefined,
      steamId: undefined,
      uuid: 'U',
      ip: '1.2.3.4',
      matchIp: true,
    })
  })
})
