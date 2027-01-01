// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import type { CatalogueEntry } from '../api'
import {
  cleanScope,
  groupCatalogue,
  inviteLink,
  localToInstant,
  lockedPerms,
  safeLinkUrl,
  scopeCount,
  scopeValid,
  togglePerm,
  tokenFromHash,
  validUsername,
} from './rbacUi'

const e = (permission: string, group: string, requires = '', global = false): CatalogueEntry => ({
  permission,
  group,
  requires,
  global,
})
const cat = [
  e('players.view_identifiers', 'players'),
  e('players.kick', 'players'),
  e('console.run', 'chat_log', 'players.view_identifiers'),
  e('bans.view', 'bans'),
  e('users.manage', 'admin', '', true),
  e('x.y', 'zzz'),
]

describe('role editor', () => {
  it('groups in the display order, unknown groups last', () => {
    expect(groupCatalogue([cat[4]!, cat[3]!, cat[2]!, cat[5]!, cat[0]!]).map((g) => g.group)).toEqual([
      'players',
      'chat_log',
      'bans',
      'admin',
      'zzz',
    ])
  })
  it('ticking console.run ticks the identifiers it needs', () => {
    expect(togglePerm([], 'console.run', true, cat)).toEqual(['players.view_identifiers', 'console.run'])
  })
  it('unticking identifiers unticks console.run', () => {
    expect(
      togglePerm(['players.view_identifiers', 'console.run', 'bans.view'], 'players.view_identifiers', false, cat),
    ).toEqual(['bans.view'])
  })
  it('identifiers are locked while console.run is ticked', () => {
    expect([...lockedPerms(['console.run', 'players.view_identifiers'], cat)]).toEqual(['players.view_identifiers'])
    expect(lockedPerms(['players.view_identifiers'], cat).size).toBe(0)
  })
  it('keeps a permission the catalogue does not offer (settings.manage) when the role is edited and saved', () => {
    expect(togglePerm(['bans.view', 'settings.manage'], 'players.kick', true, cat)).toEqual([
      'players.kick',
      'bans.view',
      'settings.manage',
    ])
    expect(togglePerm(['bans.view', 'settings.manage'], 'bans.view', false, cat)).toEqual(['settings.manage'])
  })
  it('keeps catalogue order and drops duplicates', () => {
    expect(togglePerm(['bans.view', 'players.kick'], 'players.kick', true, cat)).toEqual(['players.kick', 'bans.view'])
  })
})

describe('scopes', () => {
  const fleet = [
    { id: 'a', tags: ['eu'] },
    { id: 'b', tags: ['eu', 'pvp'] },
    { id: 'c', tags: [] },
  ]
  it('counts what a scope covers now', () => {
    expect(scopeCount({ kind: 'all' }, fleet)).toBe(3)
    expect(scopeCount({ kind: 'servers', servers: ['a', 'zz'] }, fleet)).toBe(1)
    expect(scopeCount({ kind: 'tags', tags: ['eu', 'pvp'] }, fleet)).toBe(2)
    expect(scopeCount({ kind: 'tags', tags: ['ghost'] }, fleet)).toBe(0)
  })
  it('sends only the list of the chosen kind, once each', () => {
    expect(cleanScope({ kind: 'all', servers: ['a'], tags: ['x'] })).toEqual({ kind: 'all' })
    expect(cleanScope({ kind: 'tags', tags: ['x', 'x'], servers: ['a'] })).toEqual({ kind: 'tags', tags: ['x'] })
  })
  it('an empty list is not a scope', () => {
    expect(scopeValid({ kind: 'servers', servers: [] })).toBe(false)
    expect(scopeValid({ kind: 'tags' })).toBe(false)
    expect(scopeValid({ kind: 'all' })).toBe(true)
  })
})

describe('links', () => {
  const tok = 'A'.repeat(43)
  it('puts the token in the fragment', () => {
    expect(inviteLink('https://panel.example', tok)).toBe(`https://panel.example/invite#${tok}`)
    expect(tokenFromHash(`#${tok}`)).toBe(tok)
  })
  it('refuses a malformed token', () => {
    for (const bad of ['', '#', '#abc', `#${tok}x`, `#${'é'.repeat(43)}`]) expect(tokenFromHash(bad)).toBe('')
  })
  it('only http(s) becomes the source link', () => {
    expect(safeLinkUrl('https://github.com/x/y')).toBe('https://github.com/x/y')
    for (const bad of ['javascript:alert(1)', 'data:text/html,x', '', undefined, 'https://a b'])
      expect(safeLinkUrl(bad as string)).toBe('')
  })
  it('turns a local date-time into an instant, and garbage into nothing', () => {
    expect(localToInstant('')).toBeUndefined()
    expect(localToInstant('nope')).toBeUndefined()
    expect(localToInstant('2026-12-20T10:00')).toMatch(/^2026-12-20T\d\d:00:00.000Z$/)
  })
})

describe('usernames', () => {
  it('accepts the server rule and nothing else', () => {
    for (const ok of ['abc', 'A.b-c_9', 'a'.repeat(32)]) expect(validUsername(ok), ok).toBe(true)
    for (const bad of ['ab', 'a'.repeat(33), 'has space', 'аdmin', 'a​b', 'a/b', ''])
      expect(validUsername(bad), bad).toBe(false)
  })
})
