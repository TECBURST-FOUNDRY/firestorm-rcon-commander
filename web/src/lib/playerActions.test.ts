// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { playerTargets } from './playerActions'

describe('whom a bulk action for players is sent for', () => {
  const list = [{ id: '1', bot: false }, { id: '2', bot: true }, { id: '3' }]
  it('leaves the bots out where they have nothing to lose or to read, and counts them', () => {
    for (const kind of ['ban', 'warn', 'message'])
      expect(playerTargets(kind, list)).toEqual({ targets: [list[0], list[2]], bots: 1 })
  })
  it('takes them for everything else', () => {
    for (const kind of ['kick', 'mute', 'team', 'kill'])
      expect(playerTargets(kind, list)).toEqual({ targets: list, bots: 0 })
  })
})
