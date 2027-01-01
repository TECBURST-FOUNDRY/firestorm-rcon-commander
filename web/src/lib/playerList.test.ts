// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import type { Player } from '../api'
import { filterPlayers } from './playerList'

describe('filterPlayers', () => {
  const list = [
    { name: 'Tanya', team: 'GDI', ip: '198.18.0.1' },
    { name: 'Kane', team: 'Nod' },
    { name: 'tank', team: 'Nod' },
  ] as Player[]
  const names = (q: string, team: 'all' | 'GDI' | 'Nod') => filterPlayers(list, q, team).map((p) => p.name)
  it('takes the team and a part of the name together', () => {
    expect(names('', 'all')).toEqual(['Tanya', 'Kane', 'tank'])
    expect(names(' TAN ', 'all')).toEqual(['Tanya', 'tank'])
    expect(names('tan', 'Nod')).toEqual(['tank'])
  })
  it('does not search the identifiers', () => {
    expect(names('198.18', 'all')).toEqual([])
  })
})
