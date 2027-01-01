// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { firstIdleWarnings, parseLogLine, parseServerSay, parseWarning, viewKind } from './logparse'

// The shapes a real server writes; names invented.
describe('lines the game writes into the chat', () => {
  it('reads what the server told everybody', () => {
    expect(parseServerSay('CHAT | HostAdminMsg; | said: | Bob was kicked for AFK')).toEqual({
      admin: true,
      message: 'Bob was kicked for AFK',
    })
    expect(parseServerSay('CHAT | HostSay; | said: | a | b')).toEqual({ admin: false, message: 'a | b' })
    expect(parseServerSay('CHAT | Say; | GDI,5,Bob | HostSay; | said: | x')).toBeNull()
  })
  it('tells the idle warning from others, whatever number the game puts in', () => {
    for (const n of ['-10', '-1', '200', '207'])
      expect(
        parseWarning(
          `CHAT | PAdminWarn; | Nod,5,Bob | to | Nod,5,Bob | said: | You will be kicked in ${n} for being idle unless you show activity!`,
        )?.idle,
      ).toBe(true)
    expect(parseWarning('CHAT | PAdminWarn; | Nod,5,Bob | to | Nod,5,Bob | said: | Stop that')).toEqual({
      message: 'Stop that',
      idle: false,
    })
  })
  it('does not take a player for the game', () => {
    expect(parseWarning('CHAT | Say; | Nod,5,Bob | You will be kicked in 5 for being idle')).toBeNull()
  })
})

describe('the idle warning is an event, not chat', () => {
  const line = (
    sec: number,
    id: number,
    name: string,
    text = 'You will be kicked in -5 for being idle unless you show activity!',
  ) => {
    const l = {
      kind: 'chat',
      ts: new Date(Date.UTC(2026, 0, 1, 12, 0, sec)).toISOString(),
      text: `CHAT | PAdminWarn; | GDI,${id},${name} | to | GDI,${id},${name} | said: | ${text}`,
    }
    return { l, p: parseLogLine(l.text), warn: parseWarning(l.text) }
  }
  it('is not shown under chat; what an admin or a player wrote stays there', () => {
    expect(viewKind(line(0, 5, 'Bob').l)).toBe('player')
    expect(viewKind(line(0, 5, 'Bob', 'Stop that').l)).toBe('chat')
    expect(viewKind({ kind: 'chat', text: 'CHAT | Say; | GDI,5,Bob | You will be kicked in 5 for being idle' })).toBe(
      'chat',
    )
    expect(viewKind({ kind: 'vote', text: 'VOTE | x' })).toBe('vote')
  })
  it('shows once for each run and each player', () => {
    const all = [
      line(0, 5, 'Bob'),
      line(4, 5, 'Bob'),
      line(5, 6, 'Eve'),
      line(9, 5, 'Bob'),
      line(10, 5, 'Bob', 'Stop that'),
      line(200, 5, 'Bob'),
    ]
    expect(firstIdleWarnings(all)).toEqual([all[0], all[2], all[4], all[5]])
  })
})
