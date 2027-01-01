// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Which online player a name in the chat feed stands for.
import type { Player } from '../api'

export interface ChatRef {
  playerId: string
  name: string
}

/**
 * By player id first, but only while the name still fits: the game reuses ids, so an id that now belongs
 * to someone else is not the person who spoke. Then by exact name (someone who changed name or rejoined
 * under a new id). Two players with the same name are ambiguous, so no match.
 */
export function resolveChatPlayer(online: readonly Player[], ref: ChatRef): Player | undefined {
  const byId = online.find((p) => p.id === ref.playerId)
  if (byId && byId.name === ref.name) return byId
  const named = online.filter((p) => p.name === ref.name)
  if (named.length === 1) return named[0]
  return undefined
}

/** The route that shows a player on the Players tab, linkable. */
export const playerLink = (serverId: string, playerId: string) => ({
  path: `/servers/${encodeURIComponent(serverId)}/players`,
  query: { player: playerId },
})
