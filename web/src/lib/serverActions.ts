// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Start, stop and the queue of a server, for the table of servers: when an action applies and which right it needs. The
// same rules as on the server's own page (views/server/ServiceTab.vue); change both together. The API checks again.
import type { RuntimeAction, ServerSummary } from '../api'
import { targetsOf } from './bulk'
import { playersIn } from './serverList'
import type { Entry } from './tableState'

export const SERVER_ACTIONS = [
  'start',
  'stop',
  'restart',
  'restart_when_empty',
  'update_when_empty',
  'cancel_pending',
] as const satisfies readonly RuntimeAction[]
export type ServerRun = (typeof SERVER_ACTIONS)[number]
type State = Pick<ServerSummary, 'id' | 'runtime' | 'service' | 'pending' | 'updateCommandSet'>
type Can = (perm: string, serverId: string) => boolean

/** These throw the players out: they always ask first. */
export const endsGames = (a: ServerRun) => a === 'stop' || a === 'restart'

export const permOf = (a: ServerRun, s: Pick<State, 'pending'>) =>
  a === 'update_when_empty' || (a === 'cancel_pending' && s.pending?.kind === 'update')
    ? 'server.update'
    : 'server.runtime'

/** The commander runs this server, and the action does something in its present state. */
export function applies(a: ServerRun, s: State): boolean {
  if (s.runtime !== 'systemd') return false
  switch (a) {
    case 'start':
      return s.service !== 'active'
    case 'stop':
      return s.service !== 'inactive'
    case 'restart':
      return true
    case 'cancel_pending':
      return !!s.pending
    default:
      return !s.pending // a second one would take the place of the first
  }
}
export const mayRun = (a: ServerRun, s: State, can: Can) => applies(a, s) && can(permOf(a, s), s.id)
/** The game runs, or it may: what systemd does not tell ("unknown") counts as running. During an update it is stopped. */
const isUp = (s: Pick<ServerSummary, 'service'>) => !['inactive', 'failed', 'updating'].includes(s.service)
const lacksCommand = (a: ServerRun, s: State) => a === 'update_when_empty' && !s.updateCommandSet
/** For a selection. Restart would start what somebody stopped, and nobody asked for that; an update without a command is refused, which one server alone is told. */
export const mayRunBulk = (a: ServerRun, s: State, can: Can) =>
  mayRun(a, s, can) && (a !== 'restart' || isUp(s)) && !lacksCommand(a, s)
/** Whom an action for the selection is sent for: still the servers that were picked, and of those the ones it applies to and the user may do it on. */
export const runTargets = (
  a: ServerRun,
  shown: readonly Entry<ServerSummary>[],
  isPicked: (e: Entry<ServerSummary>) => boolean,
  can: Can,
) => targetsOf(shown, isPicked, (s) => mayRunBulk(a, s, can))
/** Is there anything to select this server for? */
export const controllable = (s: State, can: Can) =>
  s.runtime === 'systemd' && (can('server.runtime', s.id) || can('server.update', s.id))

/* ---- Who is on them ---- */

type Crowded = Pick<ServerSummary, 'state' | 'service' | 'players' | 'playersKnown'>
/** null: unknown. Without its RCON connection, and until the first player list after it, the commander knows no player, while the game may go on. */
export const playersOn = (s: Crowded): number | null => playersIn(s) ?? (s.state === 'online' || isUp(s) ? null : 0)
/** The lines of the question before a stop or restart, as text keys with their number. `one`: about a single server. */
export function crowdLines(
  servers: readonly (Crowded | undefined)[],
  one: boolean,
): { key: 'service.stopBody' | 'service.stopUnknown' | 'service.stopUnknownN'; n: number }[] {
  const known = servers.flatMap((s) => (s ? [playersOn(s)] : []))
  const unknown = known.filter((n) => n === null).length
  const players = known.reduce<number>((sum, n) => sum + (n ?? 0), 0)
  return [
    ...(players || !unknown ? [{ key: 'service.stopBody' as const, n: players }] : []),
    ...(unknown
      ? [{ key: one ? ('service.stopUnknown' as const) : ('service.stopUnknownN' as const), n: unknown }]
      : []),
  ]
}

/* ---- Right before the request, with what the API says about the server at that moment ---- */

/**
 * Why it is not sent after all. `seen`: how many players the question named for this server (null: unknown); who confirmed
 * an empty server did not agree to throw anybody out. `counted`: the number was unknown and is not 0 now. `lost`: it was 0
 * and is unknown now.
 */
export function refusalOf(
  a: ServerRun,
  now: State & Crowded,
  can: Can,
  o: { bulk: boolean; seen?: number | null },
): 'changed' | 'joined' | 'counted' | 'lost' | 'noCommand' | null {
  if (!mayRun(a, now, can)) return 'changed'
  if (lacksCommand(a, now)) return 'noCommand'
  if (o.bulk && !mayRunBulk(a, now, can)) return 'changed'
  if (!endsGames(a) || o.seen === undefined || o.seen) return null
  const n = playersOn(now)
  if (o.seen === null) return n ? 'counted' : null
  return n === null ? 'lost' : n ? 'joined' : null
}
