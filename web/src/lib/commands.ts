// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// The console's command list: search and the commands that deserve a second look.
import type { CommandHelp } from '../api'

/** Commands that end rounds, remove or promote players, or reshape the server: marked in the list and confirmed before they run. */
export const RISKY_COMMANDS = new Set([
  'adminspawn',
  'kickban',
  'fkick',
  'kill',
  'changemap',
  'map',
  'endmap',
  'swapteams',
  'travel',
  'restore',
  'cheatbots',
  'makeadmin',
  'makemoderator',
  'addmap',
  'removemap',
  'lockbuildings',
  'loadmutator',
  'removemutator',
  'forceseamless',
  'forcenonseamless',
  'setcommander',
])

/** Commands that ban in the game's own list: the Bans page never sees those bans (the confirmation says so). */
export const GAME_BAN_COMMANDS = new Set(['kickban'])
export const isGameBan = (input: string) => GAME_BAN_COMMANDS.has((input.trim().split(/\s+/)[0] ?? '').toLowerCase())

/** A bare `map` only reports the current map: risky only when it has an argument. */
export function isRisky(input: string): boolean {
  const [word = '', ...rest] = input.trim().split(/\s+/)
  const w = word.toLowerCase()
  if (w === 'map' || w === 'lockbuildings' || w === 'cheatbots') return rest.length > 0
  return RISKY_COMMANDS.has(w)
}
/** The list marks a command risky by name alone. */
export const isRiskyName = (name: string) => RISKY_COMMANDS.has(name.toLowerCase())

/** Matches the query against name, description and syntax, names that start with it first. */
export function filterCommands(list: readonly CommandHelp[], query: string): CommandHelp[] {
  const q = query.trim().toLowerCase()
  const sorted = [...list].sort((a, b) => a.name.toLowerCase().localeCompare(b.name.toLowerCase()))
  if (!q) return sorted
  const rank = (c: CommandHelp) => (c.name.toLowerCase().startsWith(q) ? 0 : c.name.toLowerCase().includes(q) ? 1 : 2)
  return sorted
    .filter((c) => `${c.name} ${c.help} ${c.syntax}`.toLowerCase().includes(q))
    .sort((a, b) => rank(a) - rank(b))
}

/** What goes into the input when a command is picked: its name and a space for the arguments. */
export const commandLine = (name: string) => `${name} `

/** The list entry of the command a typed first word names, if any. */
export function commandOf(list: readonly CommandHelp[], word: string): CommandHelp | undefined {
  const w = word.toLowerCase()
  return w ? list.find((c) => c.name.toLowerCase() === w) : undefined
}
