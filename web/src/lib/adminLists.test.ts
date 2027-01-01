// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import type { AdminUser } from '../api'
import { actorInAddress, actorsOf, filterUsers, userValue } from './adminLists'
import { sortRows } from './dataTable'

const user = (username: string, o: Partial<AdminUser> = {}) =>
  ({
    username,
    displayName: username,
    status: 'active',
    lastLoginAt: null,
    createdAt: '2026-01-01T00:00:00Z',
    ...o,
  }) as AdminUser

describe('the account table', () => {
  it('puts who waits for access first, and who never signed in last when the newest sign-in is first', () => {
    const l = [
      user('a'),
      user('b', { status: 'waiting', lastLoginAt: '2026-02-01T00:00:00Z' }),
      user('c', { status: 'disabled', lastLoginAt: '2026-03-01T00:00:00Z' }),
    ]
    expect(
      sortRows(
        l,
        (u) => userValue(u, 'status'),
        'asc',
        (u) => u.username,
      ).map((u) => u.username),
    ).toEqual(['b', 'a', 'c'])
    expect(
      sortRows(
        l,
        (u) => userValue(u, 'login'),
        'desc',
        (u) => u.username,
      ).map((u) => u.username),
    ).toEqual(['c', 'b', 'a'])
  })
  it('searches both names', () =>
    expect(filterUsers([user('mod1', { displayName: 'Night' }), user('ann')], ' NIG').map((u) => u.username)).toEqual([
      'mod1',
    ]))
})

describe('the actor in the address of the audit log', () => {
  const known = actorsOf([{ actor: 'mod1' }, { actor: 'Ann@example.org' }, { actor: '' }])
  it('is written when it is a name, or one the log knows', () => {
    expect(actorInAddress('admin', new Set())).toBe('admin')
    expect(actorInAddress('Mod1 ', known)).toBe('Mod1')
    expect(actorInAddress('ann@example.org', known)).toBe('ann@example.org')
  })
  it('is not written when it could be a piece of an identifier', () => {
    for (const x of ['192.168', 'mod1', 'mEFD82363000001A4', '']) expect(actorInAddress(x, new Set(['']))).toBe('')
  })
})
