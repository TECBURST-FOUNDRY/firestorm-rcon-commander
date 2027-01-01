// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Groups history sessions into people: sessions that share a HWID, SteamID or UUID
// belong to one person, so one ban covers every alias. The IP is not used: players
// behind one router share it.
import type { IdKeys, Session } from '../api'

export interface Person {
  key: string
  name: string // newest name
  aliases: string[] // other names, newest first
  sessions: Session[] // newest first
  serverIds: string[] // newest first
  lastSeen: string | null // null = online now
  online: boolean
  hwid: string
  steamId: string
  uuid: string
  ip: string // newest non-empty value of each ('' without players.view_identifiers)
  /** Opaque keys of the newest identifier of each kind (only sent without the permission). */
  keys: IdKeys
  /** The newest session: what a ban without identifier values names (sessionId). */
  sessionId: number
  /** Sessions that carry an older, different identifier of the same person (another PC, another account): the ban names them and the server resolves them. */
  aliasSessions: number[]
  /** How many older alias sessions did not fit under MAX_ALIAS_SESSIONS (the dialog says so). */
  aliasLeftOut: number
}

/**
 * The most alias sessions one ban request may name. The server refuses more with 400 (`maxAliasKeys` in
 * internal/api/bans_api.go, which counts alias keys and alias sessions together; the history dialogs send sessions
 * only). Keep the two in step.
 */
export const MAX_ALIAS_SESSIONS = 20

type Kind = 'hwid' | 'steamId' | 'uuid'
/** An identifier's value, or its key when the viewer may not see values: both group the same way. */
const ident = (s: Session, k: Kind | 'ip') => s[k] || s.keys?.[k] || ''
const ids = (s: Session) =>
  [
    ident(s, 'hwid') && `h:${ident(s, 'hwid')}`,
    ident(s, 'steamId') && `s:${ident(s, 'steamId')}`,
    ident(s, 'uuid') && `u:${ident(s, 'uuid')}`,
    s.id && `i:${s.id}`,
  ]
    .filter(Boolean)
    .map((x) => (x as string).toLowerCase())

/**
 * by 'computer' only a HWID joins sessions: the list of computers with several names is counted and paged by the server
 * per computer, so two of them stay two entries even when they share a SteamID or UUID.
 */
export function groupPeople(sessions: readonly Session[], by: 'person' | 'computer' = 'person'): Person[] {
  const sorted = [...sessions].sort((a, b) => b.joinedAt.localeCompare(a.joinedAt))
  const parent = sorted.map((_, i) => i)
  const find = (i: number): number => (parent[i] === i ? i : (parent[i] = find(parent[i]!)))
  const owner = new Map<string, number>()
  sorted.forEach((s, i) => {
    for (const id of ids(s)) {
      if (by === 'computer' && /^[su]:/.test(id)) continue
      const o = owner.get(id)
      if (o === undefined) owner.set(id, i)
      else parent[find(i)] = find(o)
    }
  })
  const groups = new Map<number, Session[]>()
  // the same session twice (a search and the list of shared computers): it links the two, the first copy counts
  const had = new Set<number>()
  sorted.forEach((s, i) => {
    if (s.id && had.has(s.id)) return
    had.add(s.id)
    const r = find(i)
    ;(groups.get(r) ?? groups.set(r, []).get(r)!).push(s)
  })
  const out: Person[] = []
  for (const [root, list] of groups) {
    const first = <K extends 'hwid' | 'steamId' | 'uuid' | 'ip'>(k: K) => list.find((s) => s[k])?.[k] ?? ''
    const firstKey = (k: Kind | 'ip') => list.find((s) => s.keys?.[k])?.keys?.[k]
    const online = list.some((s) => !s.leftAt)
    const seen = [...new Set(list.map((s) => s.name))]
    const last =
      list
        .map((s) => s.leftAt ?? s.joinedAt)
        .sort()
        .at(-1) ?? null
    out.push({
      key: `${root}:${list[0]!.joinedAt}`,
      name: list[0]!.name,
      aliases: seen.filter((n) => n !== list[0]!.name),
      sessions: list,
      serverIds: [...new Set(list.map((s) => s.serverId))],
      lastSeen: online ? null : last,
      online,
      hwid: first('hwid'),
      steamId: first('steamId'),
      uuid: first('uuid'),
      ip: first('ip'),
      aliasSessions: aliasSessions(list),
      aliasLeftOut: aliasLeftOut(list),
      keys: { hwid: firstKey('hwid'), steamId: firstKey('steamId'), uuid: firstKey('uuid'), ip: firstKey('ip') },
      sessionId: list[0]!.id,
    })
  }
  // newest activity first; keep the order of the API (newest session first) for equal ones
  const rank = (p: Person) => p.sessions[0]!.joinedAt
  return out.sort((a, b) => rank(b).localeCompare(rank(a)))
}

/** Every alias session, newest first (see aliasSessions). */
function allAliasSessions(list: readonly Session[]): number[] {
  const want = new Set<number>()
  for (const k of ['hwid', 'steamId', 'uuid'] as const) {
    const seen = new Set<string>()
    for (const s of list) {
      const v = ident(s, k)
      if (!v || seen.has(v)) continue
      seen.add(v)
      if (seen.size > 1) want.add(s.id)
    }
  }
  want.delete(list[0]!.id)
  return list.map((s) => s.id).filter((id, i, a) => want.has(id) && a.indexOf(id) === i)
}

/**
 * The ids of the newest session that holds each older, different HWID, SteamID or UUID (beyond the newest of its kind),
 * newest first, without the newest session itself, at most MAX_ALIAS_SESSIONS of them (people who spoof their HWID
 * reach that number). Works on values or keys alike: the ban names sessions, never values.
 */
export function aliasSessions(list: readonly Session[]): number[] {
  return allAliasSessions(list).slice(0, MAX_ALIAS_SESSIONS)
}

/** How many alias sessions aliasSessions left out. */
export function aliasLeftOut(list: readonly Session[]): number {
  return Math.max(0, allAliasSessions(list).length - MAX_ALIAS_SESSIONS)
}
