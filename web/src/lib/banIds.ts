// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Which identifiers a ban stores and matches on: the admin sees them and chooses.
import type { BanIdentifier } from '../api'

export const ID_KEYS: readonly BanIdentifier[] = ['hwid', 'steamId', 'uuid', 'ip']
export type KnownIds = Record<BanIdentifier, string>
export type ChosenIds = Record<BanIdentifier, boolean>

/** Default choice: every known HWID, SteamID and UUID; the IP only when asked, because it is shared by whole networks. */
export function defaultChosen(known: KnownIds): ChosenIds {
  return { hwid: !!known.hwid, steamId: !!known.steamId, uuid: !!known.uuid, ip: false }
}

/** The checked identifiers that are known; unknown ones can not be checked. */
export const chosenList = (chosen: ChosenIds, known: KnownIds): BanIdentifier[] =>
  ID_KEYS.filter((k) => chosen[k] && !!known[k])

/** At least one known identifier must be checked. */
export const canBanBy = (chosen: ChosenIds, known: KnownIds) => chosenList(chosen, known).length > 0

/** The body of POST /api/bans for the identifiers that are checked (ip implies matchIp). */
export function banIdsBody(known: KnownIds, chosen: ChosenIds) {
  const on = (k: BanIdentifier) => chosen[k] && !!known[k]
  return {
    hwid: on('hwid') ? known.hwid : undefined,
    steamId: on('steamId') ? known.steamId : undefined,
    uuid: on('uuid') ? known.uuid : undefined,
    ip: on('ip') ? known.ip : undefined,
    matchIp: on('ip'),
  }
}
