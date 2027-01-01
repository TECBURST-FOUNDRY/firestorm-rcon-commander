// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// In-memory implementation of docs/api.md for development, screenshots and demos.
// Only imported through a dynamic import behind VITE_MOCK === '1' (see api/index.ts).
import { notifyUnauthorized } from '../api/http'
import { announceLine, type AnnounceKind } from '../lib/announce'
import { checkNewPassword, MAX_BAN_MINUTES } from '../lib/rules'
import { ApiError, type Method, type StreamHandle, type StreamOptions, type Transport } from '../api/transport'
import type { Paged } from '../api/transport'
import type {
  Ban,
  BanReach,
  IdKeys,
  LogLine,
  Player,
  ServerConfig,
  ServerDetail,
  ServerSummary,
  Session,
  UpdateStatus,
} from '../api/types'
import { COMMAND_HELP } from './commands'
import { createSecurity } from './security'
import { configMode, createConfig, type ConfigMode } from './config'
import { createRbac, NO_MATCH, PagedResult, SCOPABLE as ALL_SCOPABLE, GLOBALS as ALL_GLOBALS } from './rbac'
import { CHAT, LATEST, TAGS, MAPS, makeBans, makeHistory, makePlayer, makeServers, rng, slug, type Row } from './data'

/** The players of the demo joined at the same moment after a reload, as on a real server; for an hour, then it starts anew. */
function startOf(): number {
  const now = Date.now()
  try {
    const was = Number(sessionStorage.getItem('panel.mock.start'))
    if (was && now - was < 3_600_000 && was <= now) return was
    sessionStorage.setItem('panel.mock.start', String(now))
  } catch {
    /* no storage: a new start each time */
  }
  return now
}
const iso = (t = Date.now()) => new Date(t).toISOString()
const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))
const SESSION_KEY = 'panel.mock.session'

const COMMANDS = COMMAND_HELP

/** Splits the game's "<description> Syntax: <syntax>" like the backend does. */
export function splitHelp(text: string): { help: string; syntax: string } {
  const i = text.indexOf('Syntax:')
  return i < 0
    ? { help: text.trim(), syntax: '' }
    : { help: text.slice(0, i).trim(), syntax: text.slice(i + 'Syntax:'.length).trim() }
}

/** An array result that carries the number of all matches (X-Total-Count). */
const pageOf = (all: unknown[], qp: URLSearchParams) => {
  const limit = Math.min(200, Math.max(1, Number(qp.get('limit')) || 50))
  const offset = Math.max(0, Number(qp.get('offset')) || 0)
  return new PagedResult(all.slice(offset, offset + limit), all.length)
}

// ---- accounts (demo): users, roles and bindings live in ./rbac; ?as=admin | moderator | viewer picks the account that signs in ----
const ROLE_KEY = 'panel.mock.role'
/** The moderator of the demo is bound to this tag only (like a binding with a tag scope). */
export const MOCK_MOD_TAG = TAGS[1]!
const SEEDED: Record<string, string> = { admin: 'admin', moderator: 'mod', viewer: 'viewer' }
function demoUser(forced?: string) {
  let name = forced ?? 'admin'
  if (!forced)
    try {
      const q = new URLSearchParams(location.search).get('as')
      if (q) sessionStorage.setItem(ROLE_KEY, q)
      name = sessionStorage.getItem(ROLE_KEY) ?? 'admin'
    } catch {
      /* ignore */
    }
  return SEEDED[name] ?? 'admin'
}

// opaque keys: a keyed hash of kind and value, like the backend (not cryptographic here)
const fnv = (s: string, seed = 0x811c9dc5) => {
  let h = seed
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i)
    h = Math.imul(h, 0x01000193)
  }
  return (h >>> 0).toString(16).padStart(8, '0')
}
const keyOf = (kind: string, v: string) =>
  v ? `k_${fnv(`${kind}\0${v.toLowerCase()}`)}${fnv(`${v.toLowerCase()}\0${kind}`, 7)}` : undefined
type Ids = { ip: string; hwid: string; uuid: string; steamId: string }
const keysOf = (o: Ids): IdKeys | undefined => {
  const k: IdKeys = {
    ip: keyOf('ip', o.ip),
    hwid: keyOf('hwid', o.hwid),
    uuid: keyOf('uuid', o.uuid),
    steamId: keyOf('steamId', o.steamId),
  }
  return Object.values(k).some(Boolean) ? k : undefined
}
const redactIds = <T extends Ids>(o: T): T => ({ ...o, keys: keysOf(o), ip: '', hwid: '', uuid: '', steamId: '' })
// Free text (log lines, ban reasons) loses identifiers like the backend's RedactLine: key-less tags, because a key
// computed from text anyone can write would confirm a guessed value. The same input/output pairs are tested on both sides
// (internal/privacy/testdata/redact.json).
const isIPv4 = (m: string) => {
  const p = m.split('.')
  return p.length === 4 && p.every((x) => +x <= 255)
}
const isIPv6 = (m: string) => {
  try {
    new URL(`http://[${m}]/`)
    return true
  } catch {
    return false
  }
}
const isWordChar = (c: string | undefined) => c !== undefined && /[0-9A-Za-z_]/.test(c)
const isTwoColonAddress = (c: string, before: string | undefined, after: string | undefined) =>
  (c.match(/:/g) ?? []).length === 2 && c.includes('::') && /[0-9]/.test(c) && !isWordChar(before) && !isWordChar(after)
const VERSION_WORDS = new Set(['v', 'ver', 'version', 'build', 'patch', 'release', 'rev', 'revision'])
const hasDigitAndLetter = (m: string) => /[0-9]/.test(m) && /[^0-9]/.test(m)
export const redactText = (text: string): string => {
  const f = text.split(' | ')
  for (let i = 0; i + 1 < f.length; i++) {
    const v = f[i + 1]!
    if (!v.trim()) continue
    if (f[i] === 'from') f[i + 1] = '[ip]'
    else if (f[i] === 'hwid' || f[i] === 'HWID') f[i + 1] = v.startsWith('steamid ') ? 'steamid [steamId]' : '[hwid]'
    else if (f[i] === 'UUID') f[i + 1] = '[uuid]'
    else if (f[i] === 'steamid' || f[i] === 'steamId' || f[i] === 'SteamID') f[i + 1] = '[steamId]'
  }
  return (
    f
      .join(' | ')
      // a real IPv6 address has at least three colons ("std::vector", "12:30:45" are not addresses); with two ("2600::1") it
      // needs a "::", a digit and no letter or digit next to it ("Vec3::Zero"); punctuation around it is not part of it
      .replace(/[0-9A-Fa-f:.]{3,}/g, (m, off: number, str: string) => {
        const lead = m.length - m.replace(/^[.:]+/, '').length,
          end = m.replace(/[.:]+$/, '').length
        for (const [from, to] of [
          [0, m.length],
          [0, end],
          [lead, m.length],
          [lead, end],
        ] as const) {
          const c = m.slice(from, to)
          if (to <= from || !isIPv6(c)) continue
          if ((c.match(/:/g) ?? []).length < 3 && !isTwoColonAddress(c, str[off + from - 1], str[off + to])) continue
          return m.slice(0, from) + '[ip]' + m.slice(to)
        }
        return m
      })
      // dotted quads: not inside a longer number, not after a version word ("patch 1.0.0.12", "v5.0.0.1")
      .replace(/(?:\d{1,3}\.){3}\d{1,3}/g, (m, off: number, str: string) => {
        const before = str.slice(0, off),
          after = str[off + m.length] ?? ''
        if (!isIPv4(m) || /[0-9]$/.test(before) || /[0-9]\.$/.test(before) || /^[0-9]/.test(after)) return m
        return VERSION_WORDS.has(/([A-Za-z]*)[\s:#=]*$/.exec(before)![1]!.toLowerCase()) ? m : '[ip]'
      })
      .replace(/\b0x[0-9A-Fa-f]{8,}\b/g, '[steamId]')
      .replace(
        /\b76561(?:19[7-9]|20[0-2])\d{9}\b|\b0?1100001[0-9A-Fa-f]{8}\b|\bSTEAM_[0-5]:[01]:\d+|\[U:1:\d+\]/g,
        '[steamId]',
      )
      .replace(/\b[0-9A-Fa-f]{6,}(?:-[0-9A-Fa-f]{3,}){2,}\b/g, '[hwid]')
      .replace(/\b[mM][0-9A-Fa-f]{16}\b/g, '[hwid]') // the HWID format of the game
      .replace(/\b[g-zG-Z]?[0-9A-Fa-f]{20,}\b/g, (m) => (hasDigitAndLetter(m) ? '[hwid]' : m))
  )
}
const sessionId = (x: { serverId: string; playerId: string; joinedAt: string }) =>
  parseInt(fnv(`${x.serverId}/${x.playerId}/${x.joinedAt}`), 16) % 2147483647 || 1

export function createMockTransport(
  role?: 'admin' | 'moderator' | 'viewer',
  opts: { config?: ConfigMode } = {},
): Transport {
  const DEMO_USER = demoUser(role)
  const now = startOf()
  const r = rng(Date.now() % 100000)
  const rows = new Map<string, Row>(makeServers(130, now).map((x) => [x.summary.id, x]))
  // players who spoke in the chat are in the history even after they left (like the real recorder)
  const spoke = new Map<string, Map<string, Player>>()
  // history times are fixed per run, so a session keeps its id (sessionId) between requests
  const histNow = Date.now()
  const rowHistory = (row: Row) => {
    const now = histNow
    const base = makeHistory(row, now)
    const live = new Set(row.players.map((p) => `${p.id}/${p.name}`))
    const gone = [...(spoke.get(row.summary.id)?.values() ?? [])]
      .filter((p) => !live.has(`${p.id}/${p.name}`))
      .map((p) => ({
        id: 0,
        serverId: row.summary.id,
        playerId: p.id,
        name: p.name,
        team: p.team,
        ip: p.ip,
        hwid: p.hwid,
        uuid: p.uuid,
        steamId: p.steamId,
        joinedAt: new Date(now - 20 * 60000).toISOString(),
        leftAt: new Date(now - 60000).toISOString(),
      }))
    return [...base, ...gone].map(idOf).sort((a, b) => b.joinedAt.localeCompare(a.joinedAt))
  }
  // every server's history, newest first; some people also appear on other servers under another name (same HWID), like real alts
  const allHistory = () => {
    const all = [...rows.values()].flatMap((row) => rowHistory(row))
    const ids = [...rows.keys()]
    const alts = all
      .filter((_, i) => i % 29 === 0 && all[i]!.hwid)
      .map((x, i) => ({
        ...x,
        id: 0,
        serverId: ids[(ids.indexOf(x.serverId) + 7 + i) % ids.length]!,
        playerId: String(900 + i),
        name: `${x.name}${['_', 'x', '2'][i % 3]}`,
        ip: x.ip,
        joinedAt: new Date(Date.parse(x.joinedAt) - (3 + i) * 3600000).toISOString(),
        leftAt: new Date(Date.parse(x.joinedAt) - (2 + i) * 3600000).toISOString(),
      }))
    // a demo cheater with three names on three servers, so the player search shows the grouping
    const demo = [
      ['Nitro_Joe', 2],
      ['JoeNitro', 30],
      ['xX_Joe_Xx', 80],
    ].map(([name, h], i) => ({
      id: 0,
      serverId: ids[(i * 11 + 3) % ids.length]!,
      playerId: String(700 + i),
      name: name as string,
      team: 'Nod',
      ip: '198.18.12.7',
      hwid: 'm5A7E91C0D4B2F338',
      uuid: '',
      steamId: '0x0110000100DEADBEEF',
      joinedAt: new Date(histNow - (h as number) * 3600000).toISOString(),
      leftAt: new Date(histNow - ((h as number) - 1) * 3600000).toISOString(),
    }))
    return [...all, ...alts, ...demo].map(idOf).sort((a, b) => b.joinedAt.localeCompare(a.joinedAt))
  }
  // `sources`: the servers a ban's identifier values came from (like the backend); null = unknown (a ban from before RBAC)
  type MockBan = Ban & { sources: string[] | null }
  let bans: MockBan[] = makeBans([...rows.values()], now).map((b) => ({ ...b, sources: [] }))
  let nextBan = 100
  // the configuration file of the demo owns the tags of the last server of the list (no test or screen edits it)
  const taggedByFile = [...rows.values()].at(-1)!
  taggedByFile.summary.tagsManaged = true
  let cfg: ReturnType<typeof createConfig> | undefined
  const rbac = createRbac({
    localLoginManaged: () => !!cfg?.owns('localLogin'),
    servers: () => [...rows.values()].map((x) => ({ id: x.summary.id, name: x.summary.name, tags: x.summary.tags })),
    moderatorTag: MOCK_MOD_TAG,
    redact: redactText,
  })
  // the signed-in account (kept for the tab); a session of an account that no longer exists is no session
  const cfgMock = (cfg = createConfig({
    mode: configMode(opts.config),
    needAdmin: () => {
      if (!rbac.everywhere(meId, 'auth.manage')) throw new ApiError(403, 'forbidden')
    },
    deps: {
      userExists: (n) => !!rbac.byName(n),
      serverExists: (n) => [...rows.values()].some((x) => x.summary.name === n || x.summary.id === n),
    },
    snapshot: () => rbac.snapshot(),
    serverTags: () =>
      [...rows.values()]
        .filter((x) => !x.summary.tagsManaged)
        .map((x) => ({ name: x.summary.name, tags: x.summary.tags })),
    managedCounts: () => rbac.managedCounts(),
    tagsManagedCount: () => [...rows.values()].filter((x) => x.summary.tagsManaged).length,
  }))
  let meId = (() => {
    try {
      const v = sessionStorage.getItem(SESSION_KEY)
      return v === '1' ? `u_${DEMO_USER}` : (v ?? '')
    } catch {
      return ''
    }
  })()
  let loggedIn = !!rbac.userById(meId)
  // the stage of this tab's session ("enrol": the account must still enrol a second factor) and when it last passed a strong check
  let stage: 'full' | 'enrol' = (() => {
    try {
      return sessionStorage.getItem('panel.mock.stage') === 'enrol' ? 'enrol' : 'full'
    } catch {
      return 'full'
    }
  })()
  let freshAt = 0
  let reauthAt = 0
  const startSession = (id: string, st: 'full' | 'enrol' = 'full') => {
    meId = id
    loggedIn = true
    stage = st
    freshAt = Date.now()
    reauthAt = 0
    try {
      sessionStorage.setItem(SESSION_KEY, id)
      sessionStorage.setItem('panel.mock.stage', st)
    } catch {
      /* ignore */
    }
  }
  const endSession = () => {
    loggedIn = false
    try {
      sessionStorage.removeItem(SESSION_KEY)
    } catch {
      /* ignore */
    }
  }
  // like the backend, a change of someone's access ends their sessions
  rbac.onAccessChanged((ids) => {
    if (ids.includes(meId) || !rbac.userById(meId)) endSession()
  })
  const security = createSecurity(rbac, () =>
    [...rows.values()].map((x) => ({ id: x.summary.id, name: x.summary.name, tags: x.summary.tags })),
  )
  const FRESH_MS = 5 * 60000
  // for the browser checks of a stale session: the five minutes are over (mock mode only)
  ;(globalThis as { __mockAgeSession?: () => void }).__mockAgeSession = () => {
    freshAt = 0
    reauthAt = 0
  }
  const secCtx = () => ({
    meId,
    stage,
    fresh: Date.now() - freshAt < FRESH_MS,
    reauthed: Date.now() - reauthAt < FRESH_MS,
    markFresh: () => {
      freshAt = reauthAt = Date.now()
    },
    setStage: (s: 'full' | 'enrol') => {
      stage = s
      try {
        sessionStorage.setItem('panel.mock.stage', s)
      } catch {
        /* ignore */
      }
    },
    startSession,
    endSession,
  })
  // what an enrolment-only session may use (the server refuses everything else with two_factor_required)
  const ENROL_OK = [
    '/auth/me',
    '/auth/logout',
    '/account/security',
    '/account/reauth',
    '/account/reauth/passkey/begin',
    '/account/reauth/passkey/finish',
    '/account/totp',
    '/account/totp/confirm',
    '/account/passkeys/begin',
    '/account/passkeys/finish',
  ]
  const ROLE = {
    get user() {
      return rbac.userById(meId)?.username ?? ''
    },
    get perms() {
      return ALL_SCOPABLE.filter((p) => rbac.anywhere(meId, p))
    },
  }
  let initialPassword = true
  let checkedAt = iso()
  const logs = new Map<string, LogLine[]>()
  const subs = new Set<(ev: string, data: unknown) => void>()
  const logSubs = new Map<string, Set<(l: LogLine) => void>>()

  const emit = (ev: string, data: unknown) => subs.forEach((f) => f(ev, data))
  const touch = (row: Row) => {
    row.summary.players = row.players.filter((p) => !p.bot).length
    row.summary.playersKnown = row.summary.state === 'online' && row.summary.service !== 'activating' // like after a reconnect: online, and no list yet
    row.summary.bots = row.players.filter((p) => p.bot).length
    emit('server', { ...row.summary })
  }
  // permissions of the demo role: a server outside its tag scope does not exist for it
  const everywhere = (perm: string) => rbac.everywhere(meId, perm)
  const can = (row: Row, perm: string) =>
    rbac.can(meId, perm, { id: row.summary.id, name: row.summary.name, tags: row.summary.tags })
  const need = (row: Row, perm: string) => {
    if (!can(row, perm)) throw new ApiError(403, 'forbidden')
  }
  const needGlobal = (perm: string) => {
    if (!everywhere(perm)) throw new ApiError(403, 'forbidden')
  }
  const sees = (row: Row) => can(row, 'players.view_identifiers')
  const get = (id: string): Row => {
    const row = rows.get(id)
    if (!row || !can(row, 'servers.view')) throw new ApiError(404, 'not_found')
    return row
  }
  const PERM_OF: Record<string, string> = {
    kick: 'players.kick',
    forcekick: 'players.kick',
    revokeadmin: 'players.kick',
    makeadmin: 'console.run',
    mute: 'players.mute',
    unmute: 'players.mute',
    kill: 'players.manage',
    team: 'players.manage',
    spectate: 'players.manage',
    unspectate: 'players.manage',
    warn: 'players.message',
    message: 'players.message',
    adminmessage: 'players.message',
    say: 'chat.send',
    announce: 'chat.send',
    changemap: 'map.manage',
    endmap: 'map.manage',
    swapteams: 'map.manage',
  }
  // ban reach: which servers a reach covers now, and whether the role holds a permission on all of them
  type Reach = { reach: BanReach; serverId: string | null; tags: string[] }
  const reachRows = (r: Reach) =>
    [...rows.values()].filter(
      (x) =>
        r.reach === 'all' ||
        (r.reach === 'server' ? x.summary.id === r.serverId : x.summary.tags.some((t) => r.tags.includes(t))),
    )
  const allOnReach = (r: Reach, perm: string) =>
    r.reach === 'all' || !reachRows(r).length ? everywhere(perm) : reachRows(r).every((x) => can(x, perm))
  const anyOnReach = (r: Reach, perm: string) =>
    reachRows(r).length ? reachRows(r).some((x) => can(x, perm)) : everywhere(perm)
  // values only with players.view_identifiers on the reach and on every source; never keys (a key would confirm a guess)
  const seesBan = (b: MockBan) =>
    allOnReach(b, 'players.view_identifiers') &&
    (b.sources === null
      ? everywhere('players.view_identifiers')
      : b.sources.every((id) => {
          const r = rows.get(id)
          return r ? can(r, 'players.view_identifiers') : everywhere('players.view_identifiers')
        }))
  const viewBan = (b: MockBan): Ban => {
    const { sources: _sources, ...pub } = b
    const v: Ban = { ...pub, canLift: allOnReach(b, 'bans.lift') }
    if (seesBan(b)) return v
    return {
      ...v,
      known: { ip: !!b.ip, hwid: !!b.hwid, uuid: !!b.uuid, steamId: !!b.steamId },
      ip: '',
      hwid: '',
      uuid: '',
      steamId: '',
      name: redactText(b.name),
      reason: redactText(b.reason),
    }
  }
  const idOf = (x: Session): Session => ({ ...x, id: sessionId(x) })
  const viewSession = (x: Session): Session => {
    const row = rows.get(x.serverId)
    return row && sees(row) ? x : redactIds(x)
  }
  const needOnline = (row: Row) => {
    if (row.summary.state !== 'online')
      throw new ApiError(
        503,
        row.summary.state === 'auth_failed' ? 'rcon_error' : 'rcon_not_connected',
        row.summary.state === 'auth_failed' ? { message: 'Authentication failed' } : {},
      )
  }
  const player = (row: Row, id: string | undefined, name?: string): Player => {
    const p = row.players.find((x) => x.id === id)
    // like the backend: with a name (what the dialog showed) the number must still belong to that player
    if (name && (!p || p.name.toLowerCase() !== name.toLowerCase())) throw new ApiError(409, 'player_changed')
    if (!p) throw new ApiError(404, 'invalid_player')
    return p
  }

  function addLog(id: string, kind: string, text: string) {
    const ring = logs.get(id) ?? []
    logs.set(id, ring)
    const line: LogLine = { seq: (ring.at(-1)?.seq ?? 0) + 1, ts: iso(), kind, text }
    ring.push(line)
    if (ring.length > 500) ring.shift()
    logSubs.get(id)?.forEach((f) => f(line))
  }
  const ref = (p: Player) => `${p.team},${p.id},${p.name}`
  function randomLine(row: Row) {
    const id = row.summary.id
    const roll = r.next()
    const ps = row.players.filter((p) => !p.bot)
    if (roll < 0.45 && ps.length) {
      const p = r.pick(ps)
      ;(spoke.get(id) ?? spoke.set(id, new Map()).get(id)!).set(`${p.id}/${p.name}`, { ...p })
      addLog(id, 'chat', `CHAT | Say; | ${ref(p)} | ${r.pick(CHAT)}`)
    } else if (roll < 0.58 && row.players.length < row.summary.maxPlayers) {
      const p = makePlayer(r, row.nextPlayerId++, r.chance(0.5) ? 'GDI' : 'Nod', Date.now())
      p.joinedAt = iso()
      row.players.push(p)
      addLog(
        id,
        'player',
        `PLAYER | Enter; | ${ref(p)} | from | ${p.ip} | hwid | ${p.hwid} | ${p.steamId || 'nosteam'} | UUID | ${p.uuid}`,
      )
      addLog(id, 'player', `PLAYER | HWID; | player | ${ref(p)} | hwid | ${p.hwid} | UUID | ${p.uuid}`)
      touch(row)
    } else if (roll < 0.68 && ps.length > 2) {
      const p = r.pick(ps)
      row.players = row.players.filter((x) => x !== p)
      addLog(id, 'player', `PLAYER | Exit; | ${ref(p)} | from | ${p.ip}`)
      touch(row)
    } else if (roll < 0.74)
      addLog(
        id,
        'vote',
        `VOTE | Start; | ${r.pick(['Skip map', 'Mine limit', 'Kick player'])} | by | ${ps.length ? r.pick(ps).name : 'n/a'}`,
      )
    else if (roll < 0.76 && ps.length) {
      const p = r.pick(ps)
      for (const n of [-10, -5, -3])
        addLog(
          id,
          'chat',
          `CHAT | PAdminWarn; | ${ref(p)} | to | ${ref(p)} | said: | You will be kicked in ${n} for being idle unless you show activity!`,
        )
    } else if (roll < 0.8)
      addLog(
        id,
        'rcon',
        `RCON | Command; | 3 | executed: | ${r.pick(['ClientVarList ID Name Team', 'GameInfo', 'Ping'])}`,
      )
    else
      addLog(
        id,
        'game',
        `GAME | ${r.pick(['Building destroyed', 'Vehicle purchased', 'Beacon placed', 'Harvester killed'])}; | ${r.pick(['GDI', 'Nod'])} | ${r.pick(['Refinery', 'Power Plant', 'Barracks', 'Airstrip', 'Hand of Nod'])}`,
      )
  }
  function seedLog(row: Row) {
    if (logs.has(row.summary.id)) return
    logs.set(row.summary.id, [])
    addLog(row.summary.id, 'map', `MAP | Start; | ${row.summary.map}`)
    for (let i = 0; i < 80; i++) randomLine(row)
  }

  // world ticker: players come and go, queued actions fire when empty
  setInterval(() => {
    for (let i = 0; i < 5; i++) {
      const row = r.pick([...rows.values()])
      if (row.summary.state !== 'online') continue
      const delta = r.chance(0.5) ? 1 : -1
      if (delta > 0 && row.players.length < row.summary.maxPlayers)
        row.players.push(makePlayer(r, row.nextPlayerId++, r.chance(0.5) ? 'GDI' : 'Nod', Date.now()))
      else if (delta < 0 && row.players.length) row.players.splice(r.int(0, row.players.length - 1), 1)
      if (row.summary.pending && row.players.length === 0) {
        row.summary.pending = null
        if (row.summary.runtime === 'systemd') row.summary.updateAvailable = false
      }
      touch(row)
    }
  }, 2500)
  setInterval(() => {
    for (const [id, set] of logSubs) if (set.size) randomLine(rows.get(id)!)
  }, 1100)

  const auth = () => {
    if (!loggedIn) {
      notifyUnauthorized()
      throw new ApiError(401, 'unauthorized')
    }
  }

  function detail(row: Row): ServerDetail {
    return {
      ...row.summary,
      config: { ...row.config },
      playerList: row.players.map((p) => ({ ...p })),
      rotation: [...row.rotation],
      // same keys the real game sends (GameInfo / ServerInfo)
      game:
        row.summary.state === 'online'
          ? {
              PlayerLimit: String(row.summary.maxPlayers),
              VehicleLimit: row.summary.maxPlayers > 32 ? '12' : '8',
              MineLimit: '24',
              TimeLimit: row.summary.tags.includes('ranked') ? '45' : '0',
              MatchState: 'MatchInProgress',
              bBots: String(row.summary.bots > 0 ? 'True' : 'False'),
              bSpawnCrates: 'True',
              bPassworded: 'False',
              bIsCompetitive: row.summary.tags.includes('ranked') ? 'True' : 'False',
              bSteamRequired: 'False',
              bAllowPrivateMessaging: 'True',
              bPrivateMessageTeamOnly: 'False',
            }
          : {},
      info:
        row.summary.state === 'online'
          ? {
              Name: row.summary.serverName,
              Level: row.summary.map,
              Players: String(row.players.length),
              Bots: String(row.summary.bots),
              Port: String(row.summary.gamePort ?? 7777),
            }
          : {},
    }
  }
  const viewDetail = (row: Row): ServerDetail => {
    const d = detail(row)
    d.config.updateCommandSet = !!row.config.updateCommand
    if (!everywhere('servers.update_command')) d.config.updateCommand = ''
    if (!sees(row)) d.playerList = d.playerList.map(redactIds)
    return d
  }
  const updateStatus = (): UpdateStatus => ({
    latest: { build: LATEST.build, name: LATEST.name, checkedAt },
    error: null,
    servers: [...rows.values()]
      .filter((x) => can(x, 'servers.view'))
      .map((x) => ({ id: x.summary.id, build: x.summary.build, outdated: x.summary.updateAvailable })),
  })

  function runPlayerAction(
    row: Row,
    body: { action: string; playerId?: string; text?: string; playerName?: string },
  ): string {
    needOnline(row)
    const id = row.summary.id
    switch (body.action) {
      case 'kick':
      case 'forcekick': {
        const p = player(row, body.playerId, body.playerName)
        row.players = row.players.filter((x) => x !== p)
        addLog(
          id,
          'admin',
          `RCON | Command; | 1 | executed: | ${body.action === 'kick' ? 'Kick' : 'FKick'} pid${p.id} ${body.text ?? ''}`,
        )
        touch(row)
        return `Kicked ${p.name}`
      }
      case 'mute':
      case 'unmute': {
        const p = player(row, body.playerId, body.playerName)
        p.muted = body.action === 'mute'
        addLog(id, 'admin', `RCON | Command; | 1 | executed: | ${p.muted ? 'TextMute' : 'TextUnMute'} pid${p.id}`)
        return 'ok'
      }
      case 'makeadmin': {
        const p = player(row, body.playerId, body.playerName)
        if (p.bot) return 'Error: Player is not human'
        if (p.admin) return 'Error: Player already admin'
        p.admin = true
        addLog(id, 'admin', `ADMIN | Login; | ${p.team},${p.id},${p.name} | as | administrator`)
        return 'Set player as admin'
      }
      case 'revokeadmin': {
        const p = player(row, body.playerId, body.playerName)
        row.players = row.players.filter((x) => x !== p)
        touch(row)
        addLog(id, 'player', `PLAYER | Kick; | ${p.team},${p.id},${p.name} | for | Your admin rights were removed`)
        return 'ok'
      }
      case 'kill': {
        const p = player(row, body.playerId, body.playerName)
        p.deaths++
        return `Killed ${p.name}`
      }
      case 'team': {
        const p = player(row, body.playerId, body.playerName)
        p.team = p.team === 'GDI' ? 'Nod' : 'GDI'
        return `${p.name} -> ${p.team}`
      }
      case 'spectate': {
        const p = player(row, body.playerId, body.playerName)
        p.team = 'Spectator'
        return 'ok'
      }
      case 'unspectate': {
        const p = player(row, body.playerId, body.playerName)
        p.team = r.chance(0.5) ? 'GDI' : 'Nod'
        return 'ok'
      }
      case 'warn':
      case 'message':
      case 'adminmessage': {
        player(row, body.playerId, body.playerName)
        if (!body.text) throw new ApiError(400, 'missing_text')
        return 'sent'
      }
      case 'say': {
        if (!body.text) throw new ApiError(400, 'missing_text')
        addLog(id, 'chat', `CHAT | HostSay; | said: | ${body.text}`)
        return 'sent'
      }
      case 'announce': {
        if (!body.text) throw new ApiError(400, 'missing_text')
        addLog(id, 'chat', `CHAT | HostAdminMsg; | said: | ${body.text}`)
        return 'sent'
      }
      case 'changemap': {
        if (!body.text) throw new ApiError(400, 'missing_text')
        if (!MAPS.includes(body.text as (typeof MAPS)[number]) && !row.rotation.includes(body.text))
          throw new ApiError(400, 'invalid_map')
        row.summary.map = body.text
        row.players.forEach((p) => {
          p.muted = false
        })
        addLog(id, 'map', `MAP | Start; | ${body.text}`)
        touch(row)
        return 'ok'
      }
      case 'endmap': {
        const next = row.rotation[(row.rotation.indexOf(row.summary.map) + 1) % row.rotation.length] ?? row.summary.map
        row.summary.map = next
        row.players.forEach((p) => {
          p.muted = false
        })
        addLog(id, 'map', `MAP | Start; | ${next}`)
        touch(row)
        return 'ok'
      }
      case 'swapteams': {
        row.players.forEach((p) => {
          if (p.team === 'GDI') p.team = 'Nod'
          else if (p.team === 'Nod') p.team = 'GDI'
        })
        return 'ok'
      }
      default:
        throw new ApiError(400, 'unknown_action')
    }
  }

  /** Like the backend: the players of every server where the role may speak to everyone read it. */
  function announce(
    body: { announce?: boolean } | undefined,
    kind: AnnounceKind,
    name: string,
    reason: string,
    minutes = 0,
  ) {
    const line = body?.announce ? announceLine(kind, name, reason, minutes) : ''
    if (!line) return
    for (const row of rows.values())
      if (row.summary.state === 'online' && row.players.length && can(row, 'servers.view') && can(row, 'chat.send'))
        addLog(row.summary.id, 'chat', `CHAT | HostAdminMsg; | said: | ${line}`)
  }

  function consoleExec(row: Row, cmd: string): string {
    needOnline(row)
    const [name = '', ...rest] = cmd.trim().split(/\s+/)
    switch (name.toLowerCase()) {
      case 'ping':
        return 'Pong'
      case 'help':
        return rest[0]
          ? (COMMANDS[Object.keys(COMMANDS).find((k) => k.toLowerCase() === rest[0]!.toLowerCase()) ?? ''] ??
              'Unknown command')
          : Object.keys(COMMANDS).join('\n')
      case 'gameinfo':
        return Object.entries(detail(row).game)
          .map(([k, v]) => `${k}: ${v}`)
          .join('\n')
      case 'serverinfo':
        return Object.entries(detail(row).info)
          .map(([k, v]) => `${k}: ${v}`)
          .join('\n')
      case 'rotation':
        return row.rotation.join('\n')
      case 'clientvarlist':
        return [
          'ID\tName\tTeam\tPing\tScore\tIP',
          ...row.players.map((p) => `${p.id}\t${p.name}\t${p.team}\t${p.ping}\t${p.score}\t${p.ip}`),
        ].join('\n')
      case 'say':
      case 'hostsay':
        return 'ok'
      default:
        return `Unknown command: ${name}`
    }
  }

  function setRuntime(row: Row, action: string): ServerSummary {
    const s = row.summary
    if (s.runtime === 'none') throw new ApiError(409, 'runtime_unavailable')
    if (action === 'update_when_empty' && !row.config.updateCommand.trim())
      throw new ApiError(400, 'bad_request', { field: 'updateCommand' })
    switch (action) {
      case 'start':
        s.service = 'active'
        s.state = 'online'
        break
      case 'stop':
        s.service = 'inactive'
        s.state = 'offline'
        row.players = []
        s.map = ''
        break
      case 'restart':
        s.service = 'activating'
        setTimeout(() => {
          s.service = 'active'
          touch(row)
        }, 2500)
        row.players = []
        break
      case 'restart_when_empty':
        s.pending = { kind: 'restart', when: 'empty', since: iso() }
        break
      case 'update_when_empty':
        s.pending = { kind: 'update', when: 'empty', since: iso() }
        break
      case 'cancel_pending':
        s.pending = null
        break
      default:
        throw new ApiError(400, 'unknown_action')
    }
    touch(row)
    return { ...s }
  }

  function applyConfig(row: Row, input: Partial<ServerConfig> & { password?: string }) {
    const { password, ...cfg } = input as Partial<ServerConfig> & { password?: string }
    Object.assign(row.config, cfg)
    if (password) row.config.passwordSet = true
    const s = row.summary
    s.name = row.config.name
    s.host = row.config.host
    s.rconPort = row.config.rconPort
    s.gamePort = row.config.gamePort
    s.updateCommandSet = !!row.config.updateCommand
    s.tags = row.config.tags
    s.runtime = row.config.runtime
    if (s.runtime === 'none') {
      s.service = 'unknown'
      s.pending = null
    }
  }

  // like the backend: a server or tag that is unknown or outside the scope answers 403 reach (only an account that may ban everywhere hears about the typo)
  const checkReach = (r: Reach) => {
    const empty =
      r.reach === 'server'
        ? !rows.has(r.serverId ?? '')
        : r.reach === 'tags' &&
          (!r.tags.length || r.tags.some((t) => ![...rows.values()].some((x) => x.summary.tags.includes(t))))
    if (empty && everywhere('players.ban'))
      throw new ApiError(400, 'invalid_server', { field: r.reach === 'server' ? 'serverId' : 'tags' })
    if (
      empty ||
      !allOnReach(r, 'players.ban') ||
      r.tags.some((t) => !allOnReach({ reach: 'tags', serverId: null, tags: [t] }, 'players.ban'))
    )
      throw new ApiError(403, 'forbidden', { reason: 'reach' })
  }
  const newBan = (
    o: {
      name: string
      hwid: string
      steamId: string
      uuid: string
      ip: string
      matchIp: boolean
      reason: string
      durationMinutes?: number
    },
    r: Reach,
    sources: string[],
  ): MockBan => ({
    id: nextBan++,
    name: o.name,
    hwid: o.hwid,
    steamId: o.steamId,
    uuid: o.uuid,
    ip: o.ip,
    matchIp: o.matchIp,
    reason: o.reason,
    reach: r.reach,
    serverId: r.reach === 'server' ? r.serverId : null,
    tags: r.reach === 'tags' ? r.tags : [],
    createdBy: ROLE.user,
    liftedBy: '',
    canLift: true,
    createdAt: iso(),
    expiresAt: o.durationMinutes ? iso(Date.now() + o.durationMinutes * 60000) : null,
    active: true,
    liftedAt: null,
    hits: 0,
    lastHitAt: null,
    sources,
  })

  async function handle(method: Method, rawPath: string, body: any): Promise<any> {
    await sleep(50 + Math.random() * 120)
    const url = new URL(rawPath, 'http://x')
    const path = url.pathname
    const qp = url.searchParams
    let m: RegExpMatchArray | null

    if (path === '/health')
      return { ok: true, version: 'mock', sourceUrl: 'https://github.com/TECBURST-FOUNDRY/firestorm-rcon-commander' }
    // public: the invite link and the first-run setup (a session may start from them)
    const pub = rbac.handlePublic(method, path, body)
    if (pub !== NO_MATCH) {
      if (pub.user) startSession(pub.user.id)
      return pub.result
    }
    const sp = security.handlePublic(method, path, body)
    if (sp !== NO_MATCH) {
      if (sp.user) {
        startSession(sp.user)
        security.newSessions(sp.method ?? 'password', 'full')
      }
      return sp.result
    }
    if (path === '/auth/login') {
      if (!body?.username) throw new ApiError(400, 'bad_request', { field: 'username' })
      if (!body?.password) throw new ApiError(400, 'bad_request')
      const u = rbac.login(String(body.username), String(body.password))
      const o = security.afterPassword(u)
      if ('twoFactor' in o) return o // no session until the second step
      startSession(u.id, o.stage)
      security.newSessions('password', o.stage)
      return undefined
    }
    if (path === '/auth/logout') {
      endSession()
      return undefined
    }
    if (path === '/auth/me') {
      auth()
      if (stage === 'enrol') {
        return {
          user: ROLE.user,
          userId: meId,
          displayName: rbac.userById(meId)?.displayName ?? ROLE.user,
          initialPassword: false,
          globalPermissions: [],
          allPermissions: [],
          servers: {},
          provider: 'local',
          waiting: false,
          stage,
          twoFactor: false,
          twoFactorRequired: true,
          breakGlass: false,
          token: false,
          ban: { all: false, tags: [], typed: { all: false, tags: [] } },
        }
      }
      const vis = [...rows.values()].filter((x) => can(x, 'servers.view'))
      const byTag = new Map<string, Row[]>()
      for (const x of rows.values()) for (const t of x.summary.tags) byTag.set(t, [...(byTag.get(t) ?? []), x])
      return {
        user: ROLE.user,
        userId: meId,
        displayName: rbac.userById(meId)?.displayName ?? ROLE.user,
        initialPassword: meId === 'u_admin' && initialPassword,
        globalPermissions: ALL_GLOBALS.filter(everywhere),
        allPermissions: ALL_SCOPABLE.filter(everywhere),
        servers: Object.fromEntries(vis.map((x) => [x.summary.id, ALL_SCOPABLE.filter((p) => can(x, p))])),
        provider: rbac.userById(meId)?.provider ?? 'local',
        waiting: rbac.status(meId) === 'waiting',
        stage,
        twoFactor: security.has(meId),
        twoFactorRequired: rbac.requiresTwoFactor(meId),
        breakGlass: rbac.isBreakGlass(meId),
        token: false,
        ban: {
          all: everywhere('players.ban'),
          tags: [...byTag]
            .filter(([, l]) => l.every((x) => can(x, 'players.ban')))
            .map(([tag, l]) => ({ tag, servers: l.length }))
            .sort((a, b) => a.tag.localeCompare(b.tag)),
          typed: {
            all: everywhere('players.ban') && everywhere('players.view_identifiers'),
            tags: [...byTag]
              .filter(([, l]) => l.every((x) => can(x, 'players.ban') && can(x, 'players.view_identifiers')))
              .map(([tag]) => tag)
              .sort(),
          },
        },
      }
    }
    auth()
    if (stage === 'enrol' && !ENROL_OK.includes(path)) throw new ApiError(403, 'two_factor_required')
    const acct = security.handle(secCtx(), method, path, body)
    if (acct !== NO_MATCH) return acct
    const cf = cfgMock.handle(method, path, body)
    if (cf !== cfgMock.NO) return cf
    const adm = rbac.handle(rbac.userById(meId)!, method, path, qp, body)
    if (adm !== NO_MATCH) {
      const gone = path.match(/^\/users\/([^/]+)$/)
      if (gone && method === 'DELETE') security.dropTokensOf(gone[1]!)
      return adm
    }
    if (path === '/auth/password') {
      if (security.has(meId) && Date.now() - freshAt >= FRESH_MS)
        throw new ApiError(428, 'reauth_required', { method: 'second' })
      if (body.current === 'wrong') throw new ApiError(400, 'invalid_password')
      if (checkNewPassword(String(body?.next ?? '')) !== 'ok') throw new ApiError(400, 'bad_request', { field: 'next' })
      initialPassword = false
      return undefined
    }
    if (path === '/servers') {
      if (method === 'GET')
        return [...rows.values()].filter((x) => can(x, 'servers.view')).map((x) => ({ ...x.summary }))
      needGlobal('servers.create')
      const input = body as ServerConfig & { password?: string }
      const id = slug(input.name ?? '')
      if (!input.name || !input.host || !input.rconPort) throw new ApiError(400, 'invalid_server')
      if (rows.has(id)) throw new ApiError(409, 'server_name_taken')
      const config: ServerConfig = { ...input, passwordSet: !!input.password }
      const summary: ServerSummary = {
        id,
        name: input.name,
        serverName: '',
        state: 'connecting',
        host: input.host,
        rconPort: input.rconPort,
        gamePort: input.gamePort,
        map: '',
        players: 0,
        maxPlayers: 0,
        bots: 0,
        build: null,
        versionName: '',
        updateAvailable: false,
        service: input.runtime === 'none' ? 'unknown' : 'inactive',
        runtime: input.runtime,
        pending: null,
        tags: input.tags ?? [],
        playersKnown: false,
        updateCommandSet: !!input.updateCommand,
      }
      const row: Row = { summary, config, players: [], rotation: [], nextPlayerId: 100 }
      rows.set(id, row)
      emit('server', { ...summary })
      setTimeout(() => {
        summary.state = 'online'
        summary.serverName = input.name
        summary.maxPlayers = 32
        summary.map = MAPS[0]
        summary.build = LATEST.build
        summary.versionName = LATEST.name
        row.rotation = [...MAPS].slice(0, 5)
        touch(row)
      }, 1800)
      return { ...summary }
    }
    if ((m = path.match(/^\/servers\/([^/]+)$/))) {
      const row = get(decodeURIComponent(m[1]!))
      if (method === 'GET') return viewDetail(row)
      if (method === 'PATCH') {
        const c = row.config
        if (
          (body?.host !== undefined && body.host !== c.host) ||
          (body?.rconPort !== undefined && body.rconPort !== c.rconPort) ||
          body?.password ||
          (body?.runtime !== undefined && body.runtime !== c.runtime) ||
          (body?.unit !== undefined && body.unit !== c.unit)
        )
          needGlobal('servers.connection')
        if (body?.updateCommand !== undefined && body.updateCommand !== c.updateCommand)
          needGlobal('servers.update_command')
        if (body?.tags !== undefined && JSON.stringify([...body.tags].sort()) !== JSON.stringify([...c.tags].sort())) {
          needGlobal('servers.tags')
          if (row.summary.tagsManaged) throw new ApiError(409, 'managed_by_config', { object: 'tags' })
        }
        need(row, 'server.settings')
        const moved =
          (body?.host !== undefined && body.host !== row.config.host) ||
          (body?.rconPort !== undefined && body.rconPort !== row.config.rconPort)
        if (moved && !body.password) throw new ApiError(400, 'bad_request', { field: 'password' })
        const cmd = body?.updateCommand ?? row.config.updateCommand
        if ((body?.autoUpdateWhenEmpty ?? row.config.autoUpdateWhenEmpty) && !String(cmd).trim())
          throw new ApiError(400, 'bad_request', { field: 'updateCommand' })
        applyConfig(row, body)
        touch(row)
        return { ...row.summary }
      }
      needGlobal('servers.delete')
      rows.delete(row.summary.id)
      emit('removed', { id: row.summary.id })
      return undefined
    }
    if ((m = path.match(/^\/servers\/([^/]+)\/actions$/))) {
      const row = get(decodeURIComponent(m[1]!))
      const perm = PERM_OF[body?.action]
      if (!perm) throw new ApiError(400, 'unknown_action')
      need(row, perm)
      const kind = ({ kick: 'kick', forcekick: 'kick', mute: 'mute' } as Record<string, AnnounceKind>)[body.action]
      if (body.announce && !kind) throw new ApiError(400, 'bad_request', { field: 'announce' })
      const who = row.players.find((p) => p.id === body.playerId)
      const output = runPlayerAction(row, body)
      if (kind && who && !who.bot) announce(body, kind, who.name, body.text ?? '')
      return { output }
    }
    if ((m = path.match(/^\/servers\/([^/]+)\/console$/))) {
      const row = get(decodeURIComponent(m[1]!))
      need(row, 'console.run')
      need(row, 'players.view_identifiers')
      return { output: consoleExec(row, body?.command ?? '') }
    }
    if ((m = path.match(/^\/servers\/([^/]+)\/commands$/))) {
      need(get(decodeURIComponent(m[1]!)), 'console.run')
      if (qp.get('help') === '1') {
        await sleep(300)
        return { commands: Object.entries(COMMANDS).map(([name, text]) => ({ name, ...splitHelp(text) })) }
      }
      return { commands: Object.keys(COMMANDS) }
    }
    if ((m = path.match(/^\/servers\/([^/]+)\/commands\/([^/]+)$/))) {
      const c = Object.keys(COMMANDS).find((k) => k.toLowerCase() === decodeURIComponent(m![2]!).toLowerCase())
      if (!c) throw new ApiError(404, 'not_found')
      return { help: COMMANDS[c] }
    }
    if ((m = path.match(/^\/servers\/([^/]+)\/runtime$/))) {
      const row = get(decodeURIComponent(m[1]!))
      need(
        row,
        body?.action === 'update_when_empty' ||
          (body?.action === 'cancel_pending' && row.summary.pending?.kind === 'update')
          ? 'server.update'
          : 'server.runtime',
      )
      return setRuntime(row, body?.action)
    }
    // q matches names only on servers whose identifiers the role may not see
    const histMatch = (s: Session, needle: string) => {
      const row = rows.get(s.serverId)
      return (
        !needle ||
        (row && sees(row) ? [s.name, s.ip, s.hwid, s.uuid, s.steamId] : [s.name]).some((v) =>
          v.toLowerCase().includes(needle),
        )
      )
    }
    // one computer under several names (like internal/history/shared.go): the newest session of each name on each server
    const sharedSessions = () => {
      const by = new Map<string, Session[]>()
      for (const s of allHistory()) {
        const row = rows.get(s.serverId)
        if (s.hwid && row && can(row, 'history.view')) (by.get(s.hwid) ?? by.set(s.hwid, []).get(s.hwid)!).push(s)
      }
      return [...by.values()]
        .filter((l) => new Set(l.map((s) => s.name.toLowerCase())).size > 1)
        .map((l) => l.filter((s, i) => l.findIndex((x) => x.name === s.name && x.serverId === s.serverId) === i))
    }
    if (path === '/history/shared') {
      if (!ROLE.perms.includes('history.view')) throw new ApiError(403, 'forbidden')
      const needle = (qp.get('q') ?? '').toLowerCase()
      const found = pageOf(
        sharedSessions().filter((l) => l.some((s) => histMatch(s, needle))),
        qp,
      )
      const seesAll = (l: Session[]) =>
        l.every((s) => {
          const row = rows.get(s.serverId)
          return !!row && sees(row)
        })
      return new PagedResult(
        (found.items as Session[][]).flatMap((l) => (seesAll(l) ? l : l.map(redactIds))),
        found.total,
      )
    }
    if ((m = path.match(/^\/servers\/([^/]+)\/names$/))) {
      const row = get(decodeURIComponent(m[1]!))
      need(row, 'history.view')
      const all = sharedSessions()
      return Object.fromEntries(
        row.players.flatMap((p) => {
          const l = p.hwid ? all.find((x) => x[0]!.hwid === p.hwid) : undefined,
            n = [...new Set(l?.map((s) => s.name))].filter((x) => x !== p.name)
          return n.length ? [[p.id, n]] : []
        }),
      )
    }
    if (path === '/history') {
      if (!ROLE.perms.includes('history.view')) throw new ApiError(403, 'forbidden')
      const needle = (qp.get('q') ?? '').toLowerCase()
      return pageOf(
        allHistory()
          .filter((s) => {
            const row = rows.get(s.serverId)
            return !!row && can(row, 'history.view') && histMatch(s, needle)
          })
          .map(viewSession),
        qp,
      )
    }
    if ((m = path.match(/^\/servers\/([^/]+)\/history$/))) {
      const row = get(decodeURIComponent(m[1]!))
      need(row, 'history.view')
      const needle = (qp.get('q') ?? '').toLowerCase()
      return pageOf(
        rowHistory(row)
          .filter((s) => histMatch(s, needle))
          .map(viewSession),
        qp,
      )
    }
    if ((m = path.match(/^\/servers\/([^/]+)\/players\/([^/]+)\/ban$/))) {
      const row = get(decodeURIComponent(m[1]!))
      need(row, 'players.ban')
      needOnline(row)
      const p = player(row, decodeURIComponent(m[2]!), body?.playerName)
      if (!body?.playerName) throw new ApiError(400, 'bad_request', { field: 'playerName' }) // a session must say whom it picked (a token may not)
      if (!body?.reason) throw new ApiError(400, 'bad_request')
      if (body.durationMinutes > MAX_BAN_MINUTES) throw new ApiError(400, 'bad_request', { field: 'durationMinutes' })
      const reach: Reach = {
        reach: (body.reach ?? (body.allServers ? 'all' : 'server')) as BanReach,
        serverId: row.summary.id,
        tags: body.tags ?? [],
      }
      checkReach(reach)
      // only an IP known: the admin has to ask for matching on it (matchIp)
      const chosen: string[] | undefined = body.identifiers
      if (chosen && !chosen.every((k) => ['hwid', 'steamId', 'uuid', 'ip'].includes(k)))
        throw new ApiError(400, 'bad_request', { field: 'identifiers' })
      const use = (k: 'hwid' | 'steamId' | 'uuid' | 'ip') => (chosen ? chosen.includes(k) : true)
      const ids = {
        hwid: use('hwid') ? p.hwid : '',
        steamId: use('steamId') ? p.steamId : '',
        uuid: use('uuid') ? p.uuid : '',
        ip: use('ip') ? p.ip : '',
      }
      const matchIp = chosen ? chosen.includes('ip') && !!p.ip : !!body.matchIp
      if (chosen ? !(ids.hwid || ids.steamId || ids.uuid || ids.ip) : !p.hwid && !p.steamId && !p.uuid && !body.matchIp)
        throw new ApiError(400, 'no_identifier')
      const ban = newBan(
        { name: p.name, ...ids, matchIp, reason: body.reason, durationMinutes: body.durationMinutes },
        reach,
        [row.summary.id],
      )
      bans.unshift(ban)
      row.players = row.players.filter((x) => x !== p)
      addLog(row.summary.id, 'admin', `BAN | ${ref(p)} | ${body.reason}`)
      touch(row)
      if (!p.bot) announce(body, 'ban', p.name, body.reason, body.durationMinutes)
      return viewBan(ban)
    }
    if (path === '/bans') {
      if (method === 'GET') {
        if (!ROLE.perms.includes('bans.view')) throw new ApiError(403, 'forbidden')
        const needle = (qp.get('q') ?? '').toLowerCase()
        const active = qp.get('active') ?? 'all'
        const sid = qp.get('serverId')
        const hay = (b: MockBan) =>
          seesBan(b) ? [b.name, b.reason, b.ip, b.hwid, b.uuid, b.steamId] : [redactText(b.name), redactText(b.reason)]
        return pageOf(
          bans
            .filter(
              (b) =>
                anyOnReach(b, 'bans.view') &&
                (active === 'all' || String(b.active) === active) &&
                (!sid || (sid === '*' ? b.reach === 'all' : b.reach === 'server' && b.serverId === sid)) &&
                (!needle || hay(b).some((v) => v.toLowerCase().includes(needle))),
            )
            .map(viewBan),
          qp,
        )
      }
      if (!body?.reason) throw new ApiError(400, 'bad_request')
      if (body.durationMinutes > MAX_BAN_MINUTES) throw new ApiError(400, 'bad_request', { field: 'durationMinutes' })
      if (!ROLE.perms.includes('players.ban')) throw new ApiError(403, 'forbidden')
      const reach: Reach = {
        reach: (body.reach ?? (body.serverId ? 'server' : 'all')) as BanReach,
        serverId: body.serverId ?? null,
        tags: body.tags ?? [],
      }
      checkReach(reach)
      // raw values typed by the caller need players.view_identifiers on the whole reach (else: ban by session)
      if ((body.hwid || body.steamId || body.uuid || body.ip) && !allOnReach(reach, 'players.view_identifiers'))
        throw new ApiError(403, 'forbidden', { reason: 'identifiers' })
      if ((body.aliasKeys ?? []).length + (body.aliasSessions ?? []).length > 20)
        throw new ApiError(400, 'bad_request', { field: 'aliasKeys' })
      let sources: string[] = []
      let idn = { hwid: body.hwid ?? '', steamId: body.steamId ?? '', uuid: body.uuid ?? '', ip: body.ip ?? '' }
      let name = body.name ?? ''
      let matchIp = !!body.matchIp
      const extra: { hwid: string; steamId: string; uuid: string; sources: string[] }[] = []
      if (body.sessionId) {
        // like the backend: identifiers come from the session, aliases from keys, never from the client
        const all = allHistory()
        const sess = all.find((x) => x.id === body.sessionId)
        const srow = sess && rows.get(sess.serverId)
        if (!sess || !srow || !can(srow, 'history.view')) throw new ApiError(404, 'invalid_player')
        sources = [sess.serverId]
        const chosen: string[] | undefined = body.identifiers
        if (chosen && !chosen.every((k) => ['hwid', 'steamId', 'uuid', 'ip'].includes(k)))
          throw new ApiError(400, 'bad_request', { field: 'identifiers' })
        const use = (k: string) => (chosen ? chosen.includes(k) : k !== 'ip')
        idn = {
          hwid: use('hwid') ? sess.hwid : '',
          steamId: use('steamId') ? sess.steamId : '',
          uuid: use('uuid') ? sess.uuid : '',
          ip: use('ip') ? sess.ip : '',
        }
        matchIp = !!idn.ip
        name ||= sess.name
        const visible = all.filter((x) => {
          const r = rows.get(x.serverId)
          return !!r && can(r, 'history.view')
        })
        for (const ak of (body.aliasKeys ?? []) as { hwid?: string; steamId?: string; uuid?: string }[]) {
          const a = { hwid: '', steamId: '', uuid: '', sources: [] as string[] }
          for (const k of ['hwid', 'steamId', 'uuid'] as const) {
            if (!ak[k] || !use(k)) continue
            const hit = visible.find((x) => keyOf(k, x[k]) === ak[k])
            if (!hit) throw new ApiError(400, 'bad_request', { field: 'aliasKeys' })
            a[k] = hit[k]
            a.sources.push(...new Set(visible.filter((x) => x[k] && keyOf(k, x[k]) === ak[k]).map((x) => x.serverId)))
          }
          if (a.hwid || a.steamId || a.uuid) extra.push(a)
        }
        // alias sessions: resolved like the session itself, their server is a source
        for (const id of (body.aliasSessions ?? []) as number[]) {
          const as = all.find((x) => x.id === id)
          const arow = as && rows.get(as.serverId)
          if (!as || !arow || !can(arow, 'history.view')) throw new ApiError(404, 'invalid_player')
          const a = {
            hwid: use('hwid') ? as.hwid : '',
            steamId: use('steamId') ? as.steamId : '',
            uuid: use('uuid') ? as.uuid : '',
            sources: [as.serverId],
          }
          if (
            (a.hwid || a.steamId || a.uuid) &&
            !extra.some((x) => x.hwid === a.hwid && x.steamId === a.steamId && x.uuid === a.uuid)
          )
            extra.push(a)
        }
      } else if ((body.aliasKeys ?? []).length || (body.aliasSessions ?? []).length)
        throw new ApiError(400, 'bad_request', { field: 'aliasKeys' })
      if (!(idn.hwid || idn.steamId || idn.uuid || idn.ip)) throw new ApiError(400, 'no_identifier')
      // an IP-only ban always matches the IP
      const ban = newBan(
        {
          name,
          ...idn,
          matchIp: matchIp || !(idn.hwid || idn.steamId || idn.uuid),
          reason: body.reason,
          durationMinutes: body.durationMinutes,
        },
        reach,
        sources,
      )
      bans.unshift(ban)
      for (const { sources: src, ...a } of extra)
        bans.unshift(
          newBan(
            { name, ...a, ip: '', matchIp: false, reason: body.reason, durationMinutes: body.durationMinutes },
            reach,
            src,
          ),
        )
      // enforcement: a live player who matches is kicked on the next poll
      for (const row of reachRows(reach)) {
        const hit = (p: Player) =>
          !!(
            (ban.hwid && p.hwid === ban.hwid) ||
            (ban.steamId && p.steamId === ban.steamId) ||
            (ban.uuid && p.uuid === ban.uuid) ||
            (ban.matchIp && ban.ip && p.ip === ban.ip)
          )
        if (row.players.some(hit)) {
          row.players = row.players.filter((p) => !hit(p))
          touch(row)
        }
      }
      announce(body, 'ban', name, body.reason, body.durationMinutes)
      return viewBan(ban)
    }
    if ((m = path.match(/^\/bans\/(\d+)$/))) {
      const b = bans.find((x) => x.id === Number(m![1]))
      if (!b || !anyOnReach(b, 'bans.view')) throw new ApiError(404, 'ban_not_found')
      if (!allOnReach(b, 'bans.lift')) throw new ApiError(403, 'forbidden', { reason: 'reach' })
      b.active = false
      b.liftedAt = iso()
      b.liftedBy = ROLE.user
      return undefined
    }
    if (path === '/updates' || path === '/updates/check') {
      if (!ROLE.perms.includes('server.update')) throw new ApiError(403, 'forbidden')
      if (path === '/updates/check') {
        await sleep(600)
        checkedAt = iso()
      }
      return updateStatus()
    }
    throw new ApiError(404, 'not_found')
  }

  // open stream count, readable as window.__mockStreams (checks that a tab holds one connection)
  let open = 0
  const track = (h: StreamHandle): StreamHandle => {
    open++
    ;(globalThis as { __mockStreams?: number }).__mockStreams = open
    let done = false
    return {
      close() {
        if (!done) {
          done = true
          open--
          ;(globalThis as { __mockStreams?: number }).__mockStreams = open
        }
        h.close()
      },
    }
  }
  function stream(path: string, opts: StreamOptions): StreamHandle {
    return track(rawStream(path, opts))
  }
  function rawStream(path: string, opts: StreamOptions): StreamHandle {
    let closed = false
    const dispatch = (ev: string, data: unknown) => {
      if (!closed) opts.on[ev]?.(JSON.parse(JSON.stringify(record(data))))
    }
    opts.onStatus?.('connecting')
    if (!loggedIn) {
      notifyUnauthorized()
      return { close() {} }
    }
    if (path === '/events' || path.startsWith('/events?')) {
      // like the backend: fleet changes, plus detail and log lines when ?server= is set
      const url = new URL(opts.resolvePath ? opts.resolvePath() : path, 'http://x')
      const sid = url.searchParams.get('server')
      const row = sid ? rows.get(sid) : undefined
      if (sid && (!row || !can(row, 'servers.view'))) {
        opts.onStatus?.('reconnecting')
        return { close() {} }
      }
      const since = Number(url.searchParams.get('since') ?? 0)
      const fn = (ev: string, data: unknown) => {
        const r = ev === 'server' ? rows.get((data as { id: string }).id) : undefined
        if (ev === 'server' && (!r || !can(r, 'servers.view'))) return
        dispatch(ev, data)
      }
      const lineFn = (l: LogLine) => dispatch('line', row && !sees(row) ? { ...l, text: redactText(l.text) } : l)
      let iv: ReturnType<typeof setInterval> | undefined
      const t0 = setTimeout(() => {
        opts.onStatus?.('open')
        dispatch(
          'servers',
          [...rows.values()].filter((x) => can(x, 'servers.view')).map((x) => x.summary),
        )
        subs.add(fn)
        if (!row || !sid) return
        // mock: push the detail on open and then every 2 s (the world ticker changes it)
        const push = () => dispatch('detail', viewDetail(row))
        push()
        iv = setInterval(push, 2000)
        seedLog(row)
        if (can(row, 'log.view')) {
          for (const l of logs.get(sid) ?? []) if (l.seq > since) lineFn(l)
          const set = logSubs.get(sid) ?? new Set()
          set.add(lineFn)
          logSubs.set(sid, set)
        }
      }, 150)
      return {
        close() {
          closed = true
          clearTimeout(t0)
          clearInterval(iv)
          subs.delete(fn)
          if (sid) logSubs.get(sid)?.delete(lineFn)
        },
      }
    }
    return { close() {} }
  }

  // every response body the page got, for browser checks (mock mode has no network): window.__mockBodies
  const record = (v: unknown) => {
    try {
      ;((globalThis as { __mockBodies?: string[] }).__mockBodies ??= []).push(JSON.stringify(v ?? null))
    } catch {
      /* ignore */
    }
    return v
  }
  const unwrap = (r: unknown) => (r instanceof PagedResult ? r.items : r)
  return {
    request: async (method, path, body) => unwrap(record(await handle(method, path, body))) as never,
    requestPaged: async <T>(path: string): Promise<Paged<T>> => {
      const r = record(await handle('GET', path, undefined))
      return r instanceof PagedResult
        ? { items: r.items as T[], total: r.total }
        : { items: r as T[], total: (r as T[]).length }
    },
    stream,
  }
}
