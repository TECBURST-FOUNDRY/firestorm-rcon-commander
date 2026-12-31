// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import type { Ban } from '../api'
import { BAN_ORDER, banStatus, banValue, liftable, onlyThisPage, parseBanFilter, type BanSort } from './banList'
import { sortRows } from './dataTable'

const ban = (id: number, o: Partial<Ban> = {}): Ban => ({ id, name: `P${id}`, reason: 'Spam', active: true, canLift: true, liftedAt: null, expiresAt: null, createdAt: '2026-01-01T00:00:00Z', createdBy: 'admin', hits: 0, ...o }) as Ban
const order = (list: Ban[], k: BanSort, dir: 'asc' | 'desc' = 'asc') => sortRows(list, (b) => banValue(b, k, ''), dir, (b) => String(b.id)).map((b) => b.id)

describe('the ban table', () => {
  it('names the state, and offers to lift only what is active and allowed', () => {
    expect(banStatus(ban(1))).toBe('active')
    expect(banStatus(ban(1, { active: false }))).toBe('expired')
    expect(banStatus(ban(1, { active: false, liftedAt: 'x' }))).toBe('lifted')
    expect([ban(1), ban(2, { canLift: false }), ban(3, { active: false })].filter(liftable).map((b) => b.id)).toEqual([1])
  })
  it('sorts by time and number, not by text; a permanent ban ends last', () => {
    expect(order([ban(1), ban(2, { expiresAt: '2026-10-01T00:00:00Z' }), ban(3, { expiresAt: '2026-09-01T00:00:00Z' })], 'until')).toEqual([3, 2, 1])
    expect(order([ban(1, { hits: 9 }), ban(2, { hits: 10 })], 'hits', 'desc')).toEqual([2, 1])
  })
  it('keeps rows that are equal in one order, whatever order they came in', () => {
    expect(order([ban(10), ban(9)], 'reason')).toEqual([9, 10])
    expect(order([ban(9), ban(10)], 'reason')).toEqual([9, 10])
  })
  it('says that only the page is sorted, unless the page is everything or in the order of the server', () => {
    const byName = { key: 'name', dir: 'asc' } as const
    expect(onlyThisPage(byName, BAN_ORDER, 50, 120)).toBe(true)
    expect(onlyThisPage({ key: 'created', dir: 'asc' }, BAN_ORDER, 50, 120)).toBe(true)
    expect(onlyThisPage(byName, BAN_ORDER, 26, 26)).toBe(false)
    expect(onlyThisPage(BAN_ORDER, BAN_ORDER, 50, 120)).toBe(false)
  })
  it('takes only known filters from an address', () => expect(['all', 'inactive', 'x', ''].map(parseBanFilter)).toEqual(['all', 'inactive', 'active', 'active']))
})
