// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Pulls a player reference ("GDI,256,Name") and a message out of a game log line.
// Lines look like: "CHAT | Say; | GDI,256,Name | hello", "PLAYER | Enter; | Nod,12,Bob | from | ..."
export interface ParsedLine {
  team: string
  playerId: string
  name: string
  message: string
  event: string
}

const REF = /(GDI|Nod|Spectator|[A-Za-z]+),(\d+),([^|]+?)\s*(?:\||$)/

export function parseLogLine(text: string): ParsedLine | null {
  const m = REF.exec(text)
  if (!m) return null
  const after = text.slice((m.index ?? 0) + m[0].length).trim()
  const ev = /(?:^|\|)\s*([A-Za-z]+);/.exec(text.slice(0, m.index))
  return { team: m[1]!, playerId: m[2]!, name: m[3]!.trim(), message: after, event: ev?.[1] ?? '' }
}

export const LOG_KINDS = ['chat', 'player', 'admin', 'vote', 'map', 'game', 'rcon', 'panel', 'other'] as const

/** A vote that started ("VOTE | Start; | Kick player | by | Name"). Any other shape is not guessed: the line shows as it is. */
export function parseVoteStart(text: string): { what: string; by: string } | null {
  const m = /^VOTE\s*\|\s*Start;\s*\|\s*(.+?)\s*\|\s*by\s*\|\s*(.+?)\s*$/.exec(text)
  return m ? { what: m[1]!, by: m[2]! } : null
}

/** What the server told everybody: "CHAT | HostAdminMsg; | said: | text" (AMsg) or "CHAT | HostSay; | said: | text". */
export function parseServerSay(text: string): { admin: boolean; message: string } | null {
  const m = /^CHAT\s*\|\s*(HostAdminMsg|HostSay);\s*\|\s*said:\s*\|\s*(.*)$/.exec(text)
  return m ? { admin: m[1] === 'HostAdminMsg', message: m[2]! } : null
}

/**
 * A warning only the player sees: "CHAT | PAdminWarn; | Nod,5,Bob | to | Nod,5,Bob | said: | text". The game names the
 * player as the sender, too, so without this the line reads as if the player had said it. `idle` is the game's own
 * warning before it kicks somebody who does nothing.
 */
export function parseWarning(text: string): { message: string; idle: boolean } | null {
  const m = /^CHAT\s*\|\s*PAdminWarn;.*?\|\s*said:\s*\|\s*(.*)$/.exec(text)
  return m ? { message: m[1]!, idle: /^You will be kicked in -?\d+ for being idle/.test(m[1]!) } : null
}

/** The kind a line is shown and filtered under: the idle warning comes as chat, but nobody said it, so it is an event of the player. */
export function viewKind(l: { kind: string; text: string }): string {
  return l.kind === 'chat' && parseWarning(l.text)?.idle ? 'player' : l.kind
}

/** The game repeats the idle warning every few seconds until the kick; this keeps the first of each run. */
export const IDLE_RUN_MS = 60_000
export function firstIdleWarnings<
  T extends { l: { ts: string }; p: ParsedLine | null; warn: { idle: boolean } | null },
>(items: T[]): T[] {
  const last = new Map<string, number>()
  return items.filter((x) => {
    if (!x.warn?.idle) return true
    const key = `${x.p?.playerId}/${x.p?.name}`
    const at = Date.parse(x.l.ts)
    const before = last.get(key)
    last.set(key, at)
    return before === undefined || at - before > IDLE_RUN_MS
  })
}
