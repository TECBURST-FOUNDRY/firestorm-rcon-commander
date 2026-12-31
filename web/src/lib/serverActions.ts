// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Start, stop and the queue of a server, for the table of servers: when an action applies and which right it needs. The
// same rules as on the server's own page (views/server/ServiceTab.vue); change both together. The API checks again.
import type { RuntimeAction, ServerSummary } from '../api'
import { targetsOf } from './bulk'
import type { Entry } from './tableState'

export const SERVER_ACTIONS = ['start', 'stop', 'restart', 'restart_when_empty', 'update_when_empty', 'cancel_pending'] as const satisfies readonly RuntimeAction[]
export type ServerRun = (typeof SERVER_ACTIONS)[number]
type State = Pick<ServerSummary, 'id' | 'runtime' | 'service' | 'pending'>
type Can = (perm: string, serverId: string) => boolean

/** These throw the players out: they always ask first. */
export const endsGames = (a: ServerRun) => a === 'stop' || a === 'restart'

export const permOf = (a: ServerRun, s: Pick<State, 'pending'>) => (a === 'update_when_empty' || (a === 'cancel_pending' && s.pending?.kind === 'update') ? 'server.update' : 'server.runtime')

/** The commander runs this server, and the action does something in its present state. */
export function applies(a: ServerRun, s: State): boolean {
  if (s.runtime !== 'systemd') return false
  switch (a) {
    case 'start': return s.service !== 'active'
    case 'stop': return s.service !== 'inactive'
    case 'restart': return true
    case 'cancel_pending': return !!s.pending
    default: return !s.pending // a second one would take the place of the first
  }
}
export const mayRun = (a: ServerRun, s: State, can: Can) => applies(a, s) && can(permOf(a, s), s.id)
/** Whom an action for the selection is sent for: still the servers that were picked, and of those the ones it applies to and the user may do it on. */
export const runTargets = (a: ServerRun, shown: readonly Entry<ServerSummary>[], isPicked: (e: Entry<ServerSummary>) => boolean, can: Can) => targetsOf(shown, isPicked, (s) => mayRun(a, s, can))
/** Is there anything to select this server for? */
export const controllable = (s: State, can: Can) => s.runtime === 'systemd' && (can('server.runtime', s.id) || can('server.update', s.id))

const DOWN: readonly ServerSummary['service'][] = ['inactive', 'failed', 'updating']
/**
 * Who is on these servers, as far as the commander knows. When only its own connection is lost the game goes on, and the
 * last number is the best there is; a game that does not run has nobody on it, whatever the last number was.
 */
export const playersOn = (servers: readonly (Pick<ServerSummary, 'service' | 'players'> | undefined)[]) => servers.reduce((n, s) => n + (s && !DOWN.includes(s.service) ? s.players : 0), 0)
