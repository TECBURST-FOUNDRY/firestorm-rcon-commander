// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { parseServerSay, parseWarning } from './logparse'

// The shapes a real server writes; names invented.
describe('lines the game writes into the chat', () => {
  it('reads what the server told everybody', () => {
    expect(parseServerSay('CHAT | HostAdminMsg; | said: | Bob was kicked for AFK')).toEqual({ admin: true, message: 'Bob was kicked for AFK' })
    expect(parseServerSay('CHAT | HostSay; | said: | a | b')).toEqual({ admin: false, message: 'a | b' })
    expect(parseServerSay('CHAT | Say; | GDI,5,Bob | HostSay; | said: | x')).toBeNull()
  })
  it('tells the idle warning from others, whatever number the game puts in', () => {
    for (const n of ['-10', '-1', '200', '207'])
      expect(parseWarning(`CHAT | PAdminWarn; | Nod,5,Bob | to | Nod,5,Bob | said: | You will be kicked in ${n} for being idle unless you show activity!`)?.idle).toBe(true)
    expect(parseWarning('CHAT | PAdminWarn; | Nod,5,Bob | to | Nod,5,Bob | said: | Stop that')).toEqual({ message: 'Stop that', idle: false })
  })
  it('does not take a player for the game', () => {
    expect(parseWarning('CHAT | Say; | Nod,5,Bob | You will be kicked in 5 for being idle')).toBeNull()
  })
})
