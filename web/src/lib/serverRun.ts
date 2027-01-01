// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Start, stop and the queue as they are sent, from the table of servers and from the server's own page.
import { i18n } from '../i18n'
import { api, ApiError } from '../api'
import { useAuth } from '../stores/auth'
import { useFleet } from '../stores/fleet'
import { NotSent } from './bulk'
import { Refused } from './playerActions'
import { playersOn, refusalOf, type ServerRun } from './serverActions'

const REFUSED = {
  changed: 'fleet.changed',
  joined: 'fleet.joined',
  counted: 'fleet.counted',
  lost: 'fleet.lost',
  noCommand: 'service.updateNeedsCommand',
} as const

/**
 * What was asked for may not fit any more, and the list may be old: a hidden tab has no stream. So the API is asked first,
 * for the list: the detail has the players in it, and reading their identifiers is an entry in the audit log. `stopped`:
 * asked again once that answer is there, the last moment before the request.
 */
export async function runServer(
  a: ServerRun,
  id: string,
  o: { bulk: boolean; seen?: number | null; stopped?: () => boolean },
): Promise<void> {
  const fleet = useFleet(),
    auth = useAuth()
  const asked = fleet.mark()
  let now
  try {
    now = (await api.servers()).find((s) => s.id === id)
    if (!now) throw new ApiError(404, 'not_found')
    fleet.upsert(now, asked)
    now = fleet.byId(id) ?? now // the stream may have told something newer than this answer
  } catch (e) {
    if (o.stopped?.()) throw new NotSent()
    throw e
  }
  if (o.stopped?.()) throw new NotSent()
  const why = refusalOf(a, now, auth.can, o)
  if (why) throw new Refused(i18n.global.t(REFUSED[why], { n: playersOn(now) ?? 0 }))
  const mark = fleet.mark()
  fleet.upsert(await api.runtime(id, a), mark)
}
