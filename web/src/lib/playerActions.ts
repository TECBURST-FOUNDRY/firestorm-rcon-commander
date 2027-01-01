// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// What is sent for one player. The dialogs for a single player and the bulk action use the same calls, so both go through
// the same checks of the server: the permission, and that the number still belongs to the player who was picked.
import { reactive } from 'vue'
import { api, type PlayerAction, type PlayerBanInput } from '../api'

/** The game's bots come back by themselves and have nothing to ban or to read: they are left out of these, and counted. */
export function playerTargets<P extends { bot?: boolean }>(
  kind: string,
  players: readonly P[],
): { targets: P[]; bots: number } {
  const targets = ['ban', 'warn', 'message'].includes(kind) ? players.filter((p) => !p.bot) : [...players]
  return { targets, bots: players.length - targets.length }
}

/** Whom the user picked, as the list showed them. */
export interface Picked {
  id: string
  name: string
  joinedAt?: string | null
}

/** The game answered a command it did not carry out: with a line of text, not with an error (routes.go `refused`). */
export class Refused extends Error {}
const REFUSED = /^\s*Error:\s*/i
export const refusal = (output: string): string | null => (REFUSED.test(output) ? output.replace(REFUSED, '') : null)

const who = (p: Picked) => ({ playerName: p.name, playerJoinedAt: p.joinedAt ?? undefined })

export async function sendAction(
  serverId: string,
  action: PlayerAction,
  p: Picked,
  text?: string,
  announce?: boolean,
): Promise<void> {
  const { output } = await api.action(serverId, {
    action,
    playerId: p.id,
    text,
    ...who(p),
    announce: announce || undefined,
  })
  const why = refusal(output)
  if (why !== null) throw new Refused(why)
}

export const sendBan = (serverId: string, p: Picked, input: Omit<PlayerBanInput, 'playerName' | 'playerJoinedAt'>) =>
  api.banPlayer(serverId, p.id, { ...input, ...who(p) })

/**
 * What is on its way, by server, player and action: the same one is not sent twice (a second "change team" would undo the first),
 * another player or another action does not wait for it.
 */
export function useInFlight() {
  const keys = reactive(new Set<string>())
  return {
    busy: (server: string, id: string | undefined) => [...keys].some((k) => k.startsWith(`${server}/${id}/`)),
    /** false: it was already on its way, nothing was done */
    async once(server: string, id: string, action: string, send: () => Promise<void>): Promise<boolean> {
      const key = `${server}/${id}/${action}`
      if (keys.has(key)) return false
      keys.add(key)
      try {
        await send()
      } finally {
        keys.delete(key)
      }
      return true
    },
  }
}
