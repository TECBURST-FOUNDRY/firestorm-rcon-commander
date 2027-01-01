// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Realistic fake data for mock mode. Nothing here is real: names, IPs and IDs are random.
import type { Ban, Player, ServerConfig, ServerSummary, Session } from '../api/types'

export function rng(seed: number) {
  let a = seed >>> 0
  const next = () => {
    a = (a + 0x6d2b79f5) >>> 0
    let t = a
    t = Math.imul(t ^ (t >>> 15), t | 1)
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61)
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
  const int = (lo: number, hi: number) => lo + Math.floor(next() * (hi - lo + 1))
  const pick = <T>(xs: readonly T[]): T => xs[Math.floor(next() * xs.length)]!
  const hex = (n: number) => Array.from({ length: n }, () => '0123456789ABCDEF'[int(0, 15)]).join('')
  return { next, int, pick, hex, chance: (p: number) => next() < p }
}
export type Rng = ReturnType<typeof rng>

export const MAPS = [
  'CQ-StormPoint',
  'CQ-Snofall',
  'CQ-Pharaoh',
  'CQ-Phoenix',
  'CQ-ScrinSite',
  'CQ-Wasteland',
  'CQ-Fissure',
  'CQ-Islands',
  'CQ-Field',
  'CQ-Walls_Flying',
  'CQ-Canyon',
  'CQ-Volcano',
] as const
export const LATEST = { build: 18775, name: 'Release 1.0.1250' }
export const OLD = { build: 18702, name: 'Release 1.0.1241' }

const NAMES = [
  'TECBURST',
  'Havoc',
  'Sakura',
  'Nova',
  'Reaper',
  'ToxicRain',
  'Ironclad',
  'Viper',
  'Mammoth',
  'Frostbite',
  'Ghost',
  'Blitz',
  'Kane_fan',
  'Skyfall',
  'Hotwire',
  'Sydney',
  'Raveshaw',
  'Mendoza',
  'Orca',
  'Apache',
  'Stealth',
  'Rhino',
  'Sniper_Elf',
  'NoobSlayer',
  'Grim',
  'Echo',
  'Vortex',
  'Cobra',
  'Tanya',
  'Boris',
  'Zed',
  'Pixel',
  'Moxie',
  'Drift',
  'Bolt',
  'Nitro',
  'Kestrel',
  'Onyx',
  'Quartz',
  'Lynx',
  'Falcon',
  'Hex',
  'Rook',
  'Jinx',
  'Mako',
  'Tundra',
  'Sable',
  'Cinder',
]
const PREFIX = [
  'Firestorm',
  'Obelisk',
  'Nod Rush',
  'GDI Frontline',
  'Community Cup',
  'Tiberium Wars',
  'Hourglass',
  'Red Alert',
  'Old School',
  'Clan Arena',
]
const REGION = ['EU', 'US East', 'US West', 'Asia', 'Oceania', 'DE', 'FR', 'UK', 'PL', 'BR']
// address, tag and game name of a server fit the region in its name
const PLACE: Record<string, [host: string, tag: string, prefix: string]> = {
  'US East': ['us', 'us', 'US'],
  'US West': ['us', 'us', 'US'],
  BR: ['us', 'us', 'US'],
  Asia: ['as', 'asia', 'INT'],
  Oceania: ['oc', 'asia', 'INT'],
}
const PLACE_EU: [string, string, string] = ['eu', 'eu', 'EU']
const place = (name: string) => Object.entries(PLACE).find(([k]) => name.includes(` ${k} #`))?.[1] ?? PLACE_EU
const GEO = ['eu', 'us', 'asia']
export const TAGS = ['official', 'eu', 'us', 'asia', 'ranked', 'casual', 'clan', 'test', 'night']
const REASONS = ['Cheating', 'Racism', 'Spam', 'Team killing', 'Ban evasion', 'Abusive chat', 'Griefing']

export interface Row {
  summary: ServerSummary
  config: ServerConfig
  players: Player[]
  rotation: string[]
  nextPlayerId: number
}

export const slug = (s: string) =>
  s
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 40) || 'server'

export function makePlayer(r: Rng, id: number, team: string, now: number): Player {
  const bot = r.chance(0.04)
  const std = r.chance(0.5)
  const ipOnly = r.chance(0.15) // the game reported no hwid, SteamID or UUID: only the IP is known
  return {
    id: String(id),
    name: bot ? `Bot_${r.pick(NAMES)}` : r.pick(NAMES) + (r.chance(0.4) ? r.int(1, 99) : ''),
    team,
    ping: bot ? 0 : r.int(18, 190),
    score: r.int(0, 4200),
    kills: r.int(0, 40),
    deaths: r.int(0, 30),
    credits: r.int(0, 6000),
    admin: !bot && r.chance(0.04),
    muted: false,
    bot,
    // 198.18.0.0/15 belongs to nobody (RFC 2544): screenshots of the demo never show a real person's address
    ip: bot ? '' : `198.${r.pick([18, 19])}.${r.int(0, 255)}.${r.int(1, 254)}`,
    hwid: bot || ipOnly ? '' : `m${r.hex(16)}`,
    steamId: bot || ipOnly || r.chance(0.3) ? '' : `0x0110000100${r.hex(6)}`,
    uuid:
      bot || ipOnly
        ? ''
        : std
          ? `${r.hex(8)}-${r.hex(4)}-${r.hex(4)}-${r.hex(4)}-${r.hex(12)}`.toLowerCase()
          : `${r.hex(9).toLowerCase()}-${r.int(1000, 9999)}`,
    joinedAt: new Date(now - r.int(1, 55) * 60000).toISOString(),
  }
}

export function makeServers(count: number, now: number): Row[] {
  const r = rng(1337)
  const rows: Row[] = []
  const used = new Set<string>()
  for (let i = 0; i < count; i++) {
    let name: string
    let id: string
    do {
      name = `${r.pick(PREFIX)} ${r.pick(REGION)} #${r.int(1, 40)}`
      id = slug(name)
    } while (used.has(id))
    used.add(id)
    const local = i % 16 === 0
    const roll = r.next()
    const state = roll < 0.82 ? 'online' : roll < 0.9 ? 'offline' : roll < 0.95 ? 'connecting' : 'auth_failed'
    const online = state === 'online'
    const maxPlayers = r.pick([32, 40, 40, 24, 16])
    const fill = r.pick([0, 0.05, 0.3, 0.55, 0.8, 1, 0.9, 0.2])
    const outdated = r.chance(0.17)
    const version = outdated ? OLD : LATEST
    const map = r.pick(MAPS)
    const updating = online && !local ? false : false
    const config: ServerConfig = {
      name,
      host: local
        ? '127.0.0.1'
        : `${(r.next(), place(name)[0])}${r.int(1, 9)}.${r.pick(['gamehost', 'fs-nodes', 'renx-hosting'])}.example`,
      rconPort: local ? 7777 + i : 7777,
      gamePort: local ? 7778 + i : 7778,
      passwordSet: true,
      runtime: local ? 'systemd' : 'none',
      unit: local ? `firestorm-${id}` : '',
      userUnit: local,
      updateCommand: local ? '/opt/firestorm/update.sh' : '',
      autoUpdateWhenEmpty: local && r.chance(0.5),
      tags: Array.from(new Set([r.pick(TAGS), r.pick(TAGS)].map((x) => (GEO.includes(x) ? place(name)[1] : x)))),
    }
    const players: Player[] = []
    let nid = 100
    if (online) {
      const n = Math.min(40, Math.round(maxPlayers * fill))
      for (let k = 0; k < n; k++) players.push(makePlayer(r, nid++, k % 2 ? 'Nod' : 'GDI', now))
    }
    const rotation = [map, ...Array.from({ length: 6 }, () => r.pick(MAPS))].filter((m, k, a) => a.indexOf(m) === k)
    const summary: ServerSummary = {
      id,
      name,
      serverName: `[${(r.next(), place(name)[2])}] ${name}`,
      state,
      host: config.host,
      rconPort: config.rconPort,
      gamePort: config.gamePort,
      map: online ? map : '',
      players: players.filter((p) => !p.bot).length,
      maxPlayers,
      bots: players.filter((p) => p.bot).length,
      build: state === 'offline' || state === 'auth_failed' ? null : version.build,
      versionName: state === 'offline' || state === 'auth_failed' ? '' : version.name,
      updateAvailable: outdated && state !== 'offline',
      service: local ? (state === 'offline' ? 'inactive' : updating ? 'activating' : 'active') : 'unknown',
      runtime: config.runtime,
      pending: null,
      tags: config.tags,
      playersKnown: online,
      updateCommandSet: !!config.updateCommand,
    }
    if (local && online && outdated && r.chance(0.5))
      summary.pending = { kind: 'update', when: 'empty', since: new Date(now - 600000).toISOString() }
    rows.push({ summary, config, players, rotation, nextPlayerId: nid })
  }
  // a pair of servers in the middle of an update
  for (const row of rows.filter((x) => x.config.runtime === 'systemd').slice(0, 2)) {
    row.summary.service = 'activating'
    row.summary.state = 'connecting'
    row.summary.players = 0
    row.summary.playersKnown = false
    row.players = []
  }
  rows.sort((a, b) => a.summary.name.localeCompare(b.summary.name))
  return rows
}

export function makeBans(rows: Row[], now: number): Ban[] {
  const r = rng(99)
  const bans: Ban[] = []
  for (let i = 1; i <= 26; i++) {
    const p = makePlayer(r, i, 'GDI', now)
    const created = now - r.int(1, 90) * 86400000
    const perm = r.chance(0.4)
    const expires = perm ? null : created + r.pick([1, 7, 30, 60]) * 86400000
    const lifted = r.chance(0.15) ? created + 3600000 : null
    const tagBan = i % 7 === 0
    const sid = tagBan || r.chance(0.5) ? null : r.pick(rows).summary.id
    bans.push({
      id: i,
      name: p.name,
      hwid: p.hwid,
      steamId: p.steamId,
      uuid: p.uuid,
      ip: p.ip,
      matchIp: r.chance(0.2),
      reason: r.pick(REASONS),
      serverId: sid,
      reach: tagBan ? 'tags' : sid ? 'server' : 'all',
      tags: tagBan ? ['eu'] : [],
      createdBy: 'admin',
      liftedBy: '',
      canLift: true,
      createdAt: new Date(created).toISOString(),
      expiresAt: expires ? new Date(expires).toISOString() : null,
      liftedAt: lifted ? new Date(lifted).toISOString() : null,
      active: !lifted && (!expires || expires > now),
      hits: r.int(0, 14),
      lastHitAt: r.chance(0.6) ? new Date(now - r.int(1, 30) * 86400000).toISOString() : null,
    })
  }
  return bans.sort((a, b) => b.createdAt.localeCompare(a.createdAt))
}

export function makeHistory(row: Row, now: number): Session[] {
  const r = rng(row.summary.id.length * 977 + row.summary.id.charCodeAt(0))
  const out: Session[] = row.players.map((p) => ({
    id: 0,
    serverId: row.summary.id,
    playerId: p.id,
    name: p.name,
    team: p.team,
    ip: p.ip,
    hwid: p.hwid,
    uuid: p.uuid,
    steamId: p.steamId,
    joinedAt: p.joinedAt ?? new Date(now).toISOString(),
    leftAt: null,
  }))
  for (let i = 0; i < 70; i++) {
    const p = makePlayer(r, 500 + i, r.chance(0.5) ? 'GDI' : 'Nod', now)
    const joined = now - r.int(30, 60 * 24 * 3) * 60000
    out.push({
      id: 0,
      serverId: row.summary.id,
      playerId: p.id,
      name: p.name,
      team: p.team,
      ip: p.ip,
      hwid: p.hwid,
      uuid: p.uuid,
      steamId: p.steamId,
      joinedAt: new Date(joined).toISOString(),
      leftAt: new Date(joined + r.int(3, 70) * 60000).toISOString(),
    })
  }
  return out.sort((a, b) => b.joinedAt.localeCompare(a.joinedAt))
}

export const CHAT = [
  'gg',
  'nice one',
  'need an engi on the left',
  'who has the ref?',
  'rush b!',
  'lol',
  'defend the AGT pls',
  'anyone got a mic?',
  'wp team',
  'switch teams? it is unbalanced',
  'mines are down',
  'sniper on the hill',
  'brb',
  'good game everyone',
]
