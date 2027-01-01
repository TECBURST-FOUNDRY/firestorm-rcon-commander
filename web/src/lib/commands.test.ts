// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import type { CommandHelp } from '../api'
import { COMMAND_HELP, COMMAND_NAMES } from '../mock/commands'
import { splitHelp } from '../mock'
import { commandLine, commandOf, filterCommands, isGameBan, isRisky, isRiskyName } from './commands'

const list: CommandHelp[] = Object.entries(COMMAND_HELP).map(([name, text]) => ({ name, ...splitHelp(text) }))

describe('help parsing (game format "<description> Syntax: <syntax>")', () => {
  it('splits description and syntax', () => {
    expect(splitHelp('Removes a player. Syntax: Kick <PlayerID> [Reason]')).toEqual({
      help: 'Removes a player.',
      syntax: 'Kick <PlayerID> [Reason]',
    })
  })
  it('keeps a text without syntax as description', () => {
    expect(splitHelp('  Just words. ')).toEqual({ help: 'Just words.', syntax: '' })
  })
  it('every mock command has a description and a syntax starting with its name', () => {
    expect(COMMAND_NAMES.length).toBeGreaterThanOrEqual(62)
    for (const c of list) {
      expect(c.help.length, c.name).toBeGreaterThan(5)
      expect(c.syntax.toLowerCase().startsWith(c.name.toLowerCase()), c.name).toBe(true)
    }
  })
})

describe('command list', () => {
  it('is sorted by name and filters on name, description and syntax', () => {
    expect(filterCommands(list, '').map((c) => c.name.toLowerCase())).toEqual(
      [...COMMAND_NAMES].map((n) => n.toLowerCase()).sort(),
    )
    expect(filterCommands(list, 'mute').map((c) => c.name)).toEqual(['textmute', 'textunmute'])
    expect(filterCommands(list, 'ban')[0]!.name).toBe('kickban')
    expect(filterCommands(list, 'rotation').map((c) => c.name)).toContain('addmap') // found in a description
    expect(filterCommands(list, 'zzzz')).toEqual([])
  })
  it('puts names that start with the query before other matches', () => {
    const r = filterCommands(list, 'kick').map((c) => c.name)
    expect(r.slice(0, 2)).toEqual(['kick', 'kickban'])
  })
  it('puts the name and a space into the input and finds the command again', () => {
    expect(commandLine('kick')).toBe('kick ')
    expect(commandOf(list, 'KICKBAN')?.syntax).toContain('KickBan')
    expect(commandOf(list, 'nope')).toBeUndefined()
    expect(commandOf(list, '')).toBeUndefined()
  })
})

describe('risky commands', () => {
  it('flags the ones that change rounds, players or the server', () => {
    for (const n of [
      'kickban',
      'endmap',
      'changemap',
      'travel',
      'restore',
      'cheatbots',
      'makeadmin',
      'removemap',
      'lockbuildings',
    ])
      expect(isRiskyName(n), n).toBe(true)
    for (const n of ['ping', 'gameinfo', 'warn', 'kick', 'help']) expect(isRiskyName(n), n).toBe(false)
  })
  it('kickban is the one that bans in the game own list', () => {
    expect(isGameBan('KickBan 5 grief')).toBe(true)
    expect(isGameBan('kick 5')).toBe(false)
    expect(isGameBan('')).toBe(false)
  })
  it('a typed line is risky by its first word, case-insensitive; map only with an argument', () => {
    expect(isRisky('KickBan 5 grief')).toBe(true)
    expect(isRisky('  endmap')).toBe(true)
    expect(isRisky('map')).toBe(false)
    expect(isRisky('Map CNC-Field')).toBe(true)
    expect(isRisky('ping')).toBe(false)
    expect(isRisky('')).toBe(false)
  })
})
