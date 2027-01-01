// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { effectScope, nextTick, ref, watch } from 'vue'
import type { LocationQuery } from 'vue-router'
import type { Ban } from '../api'
import {
  BAN_ORDER,
  banPatch,
  banStart,
  banStatus,
  banValue,
  liftable,
  liftTargets,
  onlyThisPage,
  parseBanFilter,
  type BanSort,
  type BanStart,
} from './banList'
import { useCrossing } from './crossing'
import { sortRows } from './dataTable'
import { patched } from './urlState'

const ban = (id: number, o: Partial<Ban> = {}): Ban =>
  ({
    id,
    name: `P${id}`,
    reason: 'Spam',
    active: true,
    canLift: true,
    liftedAt: null,
    expiresAt: null,
    createdAt: '2026-01-01T00:00:00Z',
    createdBy: 'admin',
    hits: 0,
    ...o,
  }) as Ban
const order = (list: Ban[], k: BanSort, dir: 'asc' | 'desc' = 'asc') =>
  sortRows(
    list,
    (b) => banValue(b, k, ''),
    dir,
    (b) => String(b.id),
  ).map((b) => b.id)

describe('the ban table', () => {
  it('names the state, and offers to lift only what is active and allowed', () => {
    expect(banStatus(ban(1))).toBe('active')
    expect(banStatus(ban(1, { active: false }))).toBe('expired')
    expect(banStatus(ban(1, { active: false, liftedAt: 'x' }))).toBe('lifted')
    expect([ban(1), ban(2, { canLift: false }), ban(3, { active: false })].filter(liftable).map((b) => b.id)).toEqual([
      1,
    ])
  })
  it('sorts by time and number, not by text; a permanent ban ends last', () => {
    expect(
      order(
        [ban(1), ban(2, { expiresAt: '2026-10-01T00:00:00Z' }), ban(3, { expiresAt: '2026-09-01T00:00:00Z' })],
        'until',
      ),
    ).toEqual([3, 2, 1])
    expect(order([ban(1, { hits: 9 }), ban(2, { hits: 10 })], 'hits', 'desc')).toEqual([2, 1])
  })
  it('does not tell a hidden address by the order of the rows', () => {
    const l = [ban(1, { name: 'IP 192.0.2.9' }), ban(2, { name: 'IP 192.0.2.1' }), ban(3, { name: 'IP 192.0.2.5' })]
    const by = (hide: boolean) =>
      sortRows(
        l,
        (b) => banValue(b, 'name', '', hide),
        'asc',
        (b) => String(b.id),
      ).map((b) => b.id)
    expect(by(false)).toEqual([2, 3, 1])
    expect(by(true)).toEqual([1, 2, 3])
    expect(banValue(ban(1, { reason: 'same PC as 192.0.2.9' }), 'reason', '', true)).not.toContain('192')
  })
  it('lifts of the selection only what is still picked, shown, active and allowed', () => {
    const shown = [ban(1), ban(2, { active: false }), ban(3, { canLift: false }), ban(4), ban(5)].map((of) => ({
      id: String(of.id),
      joinedAt: of.createdAt,
      of,
    }))
    const picked = new Set(['1', '2', '3', '5', '99'])
    const r = liftTargets(shown, (e) => picked.has(e.id))
    expect(r.targets.map((b) => b.id)).toEqual([1, 5])
    expect(r.leftOut).toBe(2)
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
  it('hands search and filters from one layout to the other and back', async () => {
    const wide = ref(true)
    let address: LocationQuery = { state: 'inactive', server: 'eu-1', page: '2' }
    const phone = ref<BanStart>({ q: '', filter: 'active', server: '' })
    const c = effectScope().run(() =>
      useCrossing(wide, {
        take: () => {
          phone.value = banStart(address, 'Nova12')
        },
        give: () => phone.value,
      }),
    )!
    wide.value = false
    await nextTick()
    await nextTick()
    expect(phone.value).toEqual({ q: 'Nova12', filter: 'inactive', server: 'eu-1' })
    phone.value = { q: 'Dave', filter: 'active', server: '*' }
    let got: BanStart | undefined
    watch(
      wide,
      () => {
        got = c.start.value
      },
      { flush: 'post' },
    )
    wide.value = true
    await nextTick()
    await nextTick()
    address = patched(address, banPatch(got!)) as LocationQuery
    expect(got!.q).toBe('Dave')
    expect(address).toEqual({ server: '*', page: '2' })
  })
  it('takes only known filters from an address', () =>
    expect(['all', 'inactive', 'x', ''].map(parseBanFilter)).toEqual(['all', 'inactive', 'active', 'active']))
})
