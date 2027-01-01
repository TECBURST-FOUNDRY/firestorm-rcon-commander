// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { announceLine, gameReason, type AnnounceKind } from './announce'
import de from '../locales/de.json'

// The backend (internal/announce) is tested against the same file.
const cases = JSON.parse(
  readFileSync(new URL('../../../internal/announce/testdata/lines.json', import.meta.url), 'utf8'),
) as { kind: string; name: string; reason: string; minutes: number; line: string }[]

describe('the preview matches the line the server sends', () => {
  for (const c of cases.filter((x) => ['ban', 'kick', 'mute'].includes(x.kind)))
    it(`${c.kind} ${c.name} ${c.reason} ${c.minutes}`, () =>
      expect(announceLine(c.kind as AnnounceKind, c.name, c.reason, c.minutes)).toBe(c.line))
})

describe('gameReason', () => {
  const t = (key: string) => (de.players as Record<string, string>)[key.replace('players.', '')] ?? key
  it('sends a suggested reason in English', () => expect(gameReason('Beleidigungen im Chat', t)).toBe('Abusive chat'))
  it('keeps a typed reason', () => expect(gameReason(' Camping am Spawn ', t)).toBe('Camping am Spawn'))
})
