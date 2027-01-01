// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// The request that bans someone from a history row or a found person (HistoryBanDialog).
// A row always names its session: the server reads the identifiers from it and records the
// session's server as their source, whether or not this account may see the values. Typed values
// have no source, so they only belong in the create form of the Bans view.
import type { BanInput, Session } from '../api'
import { chosenList, type ChosenIds, type KnownIds } from './banIds'

export interface HistoryBanTarget {
  hwid: string
  steamId: string
  uuid: string
  ip: string
  sessionId: number
  aliasSessions?: number[]
}

/** The body for POST /api/bans; `common` carries name, reason, reach and duration. */
export function historyBanBody(
  target: HistoryBanTarget,
  common: Omit<BanInput, 'reason'> & { reason: string },
  chosen: ChosenIds,
  known: KnownIds,
): BanInput {
  const body: BanInput = { ...common, sessionId: target.sessionId, identifiers: chosenList(chosen, known) }
  if (target.aliasSessions?.length) body.aliasSessions = target.aliasSessions
  return body
}

/** A visit as the ban dialog takes it. */
export const banTargetOf = (s: Session) => ({
  name: s.name,
  hwid: s.hwid,
  steamId: s.steamId,
  uuid: s.uuid,
  ip: s.ip,
  serverId: s.serverId,
  online: !s.leftAt,
  keys: s.keys,
  sessionId: s.id,
})
