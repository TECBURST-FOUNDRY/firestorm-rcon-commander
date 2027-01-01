// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { readdirSync, readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { searchesSensitive, searchTerm } from './searchTerm'

describe('a text the server searches for', () => {
  it('is what can be seen of it', () => {
    expect(searchTerm(' \u2068B\u2069 ')).toBe('B') // one letter, not three: too short for "Find player"
    expect(searchTerm('Bor\u2069\u202eabc42')).toBe('Borabc42')
    expect(searchTerm(' \u2069\u202e ')).toBe('\u2069\u202e')
    expect(searchTerm('  ')).toBe('')
  })
  it('is held back in privacy mode when it holds an identifier, whatever stands inside', () => {
    for (const id of ['203.0.113.77', '0a1b2c3d-4e5f-6789-abcd-ef0123456789', '0x0110000100ABCDEF']) {
      expect(searchesSensitive(id)).toBe(true)
      for (const c of ['\u200b', '\u2069', '\u200e', '\u0001', '\ufe0f'])
        for (let i = 1; i < id.length; i++)
          expect(searchesSensitive(id.slice(0, i) + c + id.slice(i)), `${id} at ${i}`).toBe(true)
    }
    expect(searchesSensitive('abc\u200b1.2.3.4')).toBe(true)
    expect(searchesSensitive('Bor\u2069abc42')).toBe(false)
  })
  it('every search that privacy mode can hold back uses that check', () => {
    const src = new URL('..', import.meta.url)
    const bad = readdirSync(src, { recursive: true, encoding: 'utf8' }).filter(
      (f) => f.endsWith('.vue') && /\bcontainsSensitive\b/.test(readFileSync(new URL(f, src), 'utf8')),
    )
    expect(bad).toEqual([])
  })
  it('"Find player" counts and sends the letters that can be seen', () => {
    expect(readFileSync(new URL('../components/PlayerSearch.vue', import.meta.url), 'utf8')).toContain(
      'const term = computed(() => searchTerm(q.value))',
    )
  })
})
