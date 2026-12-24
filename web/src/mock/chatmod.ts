// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Mock mode of the chat moderation and of removing a person's data (docs/api.md). All names and messages are invented.
//
// Cases a developer can reach in the settings page (type them into the address, or the key):
//   address host contains   unauth -> unauthorized   wrongaddr -> wrong_address   down -> unavailable   other -> other_client
//                           timeout, busy, err5, weird, refused, noctx   (test results: timeout, rate_limited, service_error,
//                           unexpected_answer, no_connection, context_not_ready)
//   key "wrong"             the test (and a saved key) says unauthorized
//   the first ~25 seconds   two deletions are outstanding: clearing the address or the key, or another origin, is deletions_pending
//   another origin       service_in_use (the old service holds messages): save again with newService, which the page asks for
//   switched off, then a decision on the message the service never answered (view "More messages", the last one): off
// Cases in "Remove player data" (type the value as hardware id): m0000000000000002 -> too_many on the preview,
//   m0000000000000003 -> outcome_unknown on the removal, m0000000000000004 -> changed on the first removal,
//   m0000000000000005 -> an identity that is shared (more than 100 sessions), m0000000000000006 -> the first removal is busy
//   (503 with Retry-After, the events are not written yet); a person who is online is player_online.
import { ApiError } from '../api/transport'
import type {
  Ban, ChatModerationSettings, ChatResult, ChatReviewItem, ChatServiceState, ChatTestError, ChatVerdict, EraseCounts, EraseIdentity, EraseKind, ErasePreview, Session,
} from '../api/types'
import { NO_MATCH } from './rbac'

const iso = (t = Date.now()) => new Date(t).toISOString()
const MIN = 60000

interface Stored extends ChatReviewItem { _result: ChatResult | null; _flagged: boolean }
type Msg = ChatReviewItem['messages'][number]

export interface ChatModDeps {
  servers: () => { id: string; tags: string[] }[]
  can: (serverId: string, perm: string) => boolean
  everywhere: (perm: string) => boolean
  /** throws 428 when the session has not passed a strong check lately */
  fresh: () => void
  sessions: () => Session[]
  bans: () => Ban[]
  eraseSessions: (ids: number[]) => void
  removeBans: (ids: number[]) => void
  audit: (action: string, target: string, detail: string) => void
}

// invented people; the lines are mild on purpose and in several languages
const CAST = [['Brindle', 'GDI'], ['Quillon', 'Nod'], ['Tarnwick', 'GDI'], ['Mossgrove', 'Nod'], ['Pixelfox', 'GDI'], ['Dunmarrow', 'Nod'], ['Zephyra', 'GDI'], ['Corvane', 'Nod']] as const
const person = (i: number) => CAST[i % CAST.length]!
const line = (who: number, text: string, seconds: number, target = false): Msg => ({ name: person(who)[0], team: person(who)[1], text, seconds, target })

interface Seed { server: number; ago: number; channel: 'all' | 'team'; messages: Msg[]; flagged: boolean; review: ChatResult['review']; abuse: number; spam: number; language: string; verdict?: ChatVerdict; state?: ChatReviewItem['state'] }
const SEEDS: Seed[] = [
  { server: 0, ago: 4, channel: 'all', flagged: true, review: 'flagged', abuse: 0.93, spam: 0.02, language: 'en', messages: [line(0, 'anyone up for another round?', -42), line(1, 'sure, my team is a mess though', -20), line(2, 'you are a complete clown, uninstall the game', 0, true), line(1, 'calm down', 12), line(0, 'report him lol', 25)] },
  { server: 0, ago: 11, channel: 'all', flagged: true, review: 'flagged', abuse: 0.81, spam: 0.4, language: 'de', messages: [line(3, 'wer hat die Raffinerie?', -30), line(4, 'Du bist echt ein Vollidiot, geh doch heim', 0, true), line(3, 'ganz ruhig, es ist nur ein Spiel', 9)] },
  { server: 1, ago: 17, channel: 'team', flagged: true, review: 'flagged', abuse: 0.12, spam: 0.97, language: 'en', messages: [line(5, 'CHEAP CREDITS at shop.example.invalid, best price, buy now!!!', 0, true), line(5, 'CHEAP CREDITS at shop.example.invalid, best price, buy now!!!', 8), line(6, 'mods?', 15)] },
  { server: 1, ago: 26, channel: 'all', flagged: true, review: 'flagged', abuse: 0.71, spam: 0.01, language: 'en', messages: [line(6, 'who took my harvester', -60), line(7, 'kill the harvester, the stupid harvester is stuck again', 0, true), line(6, 'lol yes', 6), line(7, 'it never moves', 14)] },
  { server: 2, ago: 33, channel: 'all', flagged: true, review: 'flagged', abuse: 0.88, spam: 0.05, language: 'es', messages: [line(0, 'vamos a atacar por la izquierda', -25), line(2, 'eres un inútil, deja de jugar', 0, true), line(0, 'tranquilo hombre', 7)] },
  { server: 2, ago: 41, channel: 'all', flagged: true, review: 'flagged', abuse: 0.76, spam: 0.03, language: 'ru', messages: [line(1, 'на мину не наступай', -18), line(3, 'ты просто нуб, удали игру', 0, true), line(1, 'ладно, ладно', 10)] },
  { server: 0, ago: 55, channel: 'all', flagged: true, review: 'flagged', abuse: 0.64, spam: 0.02, language: 'fr', messages: [line(4, 'on défend la base ?', -33), line(5, 't\'es nul, retourne jouer aux billes', 0, true), line(4, 'sois sympa', 11), line(6, 'gg quand même', 40)] },
  { server: 3, ago: 70, channel: 'all', flagged: true, review: 'flagged', abuse: 0.58, spam: 0.02, language: 'pl', messages: [line(7, 'ktoś ma mikrofon?', -12), line(0, 'ale z ciebie ciamajda', 0, true)] },
  { server: 1, ago: 95, channel: 'all', flagged: false, review: 'borderline', abuse: 0.44, spam: 0.01, language: 'en', messages: [line(2, 'nice try, rookie', 0, true), line(3, 'thanks I guess', 5)] },
  { server: 0, ago: 130, channel: 'team', flagged: false, review: 'sample', abuse: 0.02, spam: 0.01, language: 'en', messages: [line(4, 'sniper on the hill', 0, true), line(5, 'on it', 3)] },
  { server: 2, ago: 160, channel: 'all', flagged: false, review: 'sample', abuse: 0.03, spam: 0.2, language: 'de', messages: [line(6, 'Treffen wir uns um acht im Teamspeak?', 0, true)] },
  { server: 2, ago: 230, channel: 'all', flagged: false, review: '', abuse: 0, spam: 0, language: 'en', state: 'failed', messages: [line(5, 'anyone seen the new patch notes?', 0, true)] },
  { server: 3, ago: 200, channel: 'all', flagged: false, review: '', abuse: 0.01, spam: 0.01, language: 'en', state: 'ready', messages: [line(1, 'gg everyone', 0, true)] },
  { server: 1, ago: 260, channel: 'all', flagged: true, review: 'flagged', abuse: 0.9, spam: 0.0, language: 'en', verdict: 'abuse', messages: [line(3, 'you play like a potato, quit', 0, true), line(2, 'ok', 4)] },
  { server: 2, ago: 300, channel: 'all', flagged: true, review: 'flagged', abuse: 0.55, spam: 0.0, language: 'en', verdict: 'neither', messages: [line(4, 'I will destroy your barracks', 0, true), line(5, 'bring it', 5)] },
  { server: 0, ago: 420, channel: 'all', flagged: true, review: 'flagged', abuse: 0.2, spam: 0.85, language: 'en', verdict: 'spam', messages: [line(7, 'join our clan!!! join our clan!!!', 0, true)] },
]

const MOCK_URL = 'https://moderation.example.org/api'

export function createChatMod(deps: ChatModDeps) {
  const now = Date.now()
  let seeded = false
  let items: Stored[] = []
  let nextId = 1
  const uuid = () => `${(0x7000 + nextId++).toString(16).padStart(8, '0')}-0c3a-4b1e-9d2f-${(now % 0xffffffffff).toString(16).padStart(12, '0')}`

  const settings = { enabled: true, url: MOCK_URL, keySet: true, client: 'club-eu', since: iso(now - 3 * 3600000) }
  let refused = [{ at: iso(now - 26 * MIN), status: 422, code: 'bad_request' }]
  // the old service holds messages that were sent to it, until the address was saved as another service
  let holdsOld = true
  let pendingUntil = now + 25000
  const pending = () => (Date.now() < pendingUntil ? 2 : 0)
  // for the browser checks and tests: the outstanding deletions are delivered (mock mode only)
  ;(globalThis as { __mockDeliverDeletions?: () => void }).__mockDeliverDeletions = () => { pendingUntil = 0 }
  let dropped = 3
  const skipped = 2
  let storedKey = 'mock-key'
  const resent: { at: number; since: string }[] = []

  function seed() {
    if (seeded) return
    seeded = true
    const ids = deps.servers().map((s) => s.id)
    // the first two servers carry a tag a tag-bound moderator holds; the others do not
    const eu = deps.servers().filter((s) => s.tags.includes('eu')).map((s) => s.id)
    const rest = ids.filter((id) => !eu.includes(id))
    const pool = [eu[0], eu[1], rest[0], rest[1]].filter((x): x is string => !!x)
    for (const s of SEEDS) {
      const id = pool[s.server % pool.length] ?? ids[0]!
      const state = s.state ?? 'scored'
      const decided = s.verdict ?? null
      const result: ChatResult | null = state === 'scored' ? { review: s.review, language: s.language, abuse: { score: s.abuse, threshold: 0.5, flagged: s.abuse >= 0.5 }, spam: { score: s.spam, threshold: 0.5, flagged: s.spam >= 0.5 }, model: 'mock-model-1' } : null
      items.push({
        id: uuid(), serverId: id, ts: iso(now - s.ago * MIN), channel: s.channel, messages: s.messages, state, verdict: decided, verdictBy: decided ? 'mod' : null,
        verdictAt: decided ? iso(now - (s.ago - 3) * MIN) : null, verdictState: decided ? 'sent' : null, result: null, _result: result, _flagged: s.flagged,
      })
    }
  }
  /** What leaves the mock server: no score, reason, language or model before a verdict, like the real one. */
  const view = (i: Stored): ChatReviewItem => {
    const { _result, _flagged, ...pub } = i
    void _flagged
    return { ...pub, result: i.verdict && state_ok(i) ? _result : null }
  }
  const state_ok = (i: Stored) => i.state === 'scored'
  const visible = (i: Stored) => deps.can(i.serverId, 'chat.review') && deps.can(i.serverId, 'servers.view')
  const listed = (i: Stored) => i.state === 'scored' || i.state === 'ready' || i.state === 'failed'
  const inOpen = (i: Stored) => i.verdict === null && i._flagged && i.state === 'scored'

  /** A chat line that the feed shows with a Report button: registers its check (not scored yet). Some are "not taken in". */
  function take(serverId: string, who: { name: string; team: string }, text: string): string {
    seed()
    if (Math.random() < 0.15) return 'ffffffff-ffff-4fff-8fff-ffffffffffff' // a check the service never got: check_not_found
    const id = uuid()
    items.push({ id, serverId, ts: iso(), channel: 'all', messages: [{ name: who.name, team: who.team, text, seconds: 0, target: true }], state: 'ready', verdict: null, verdictBy: null, verdictAt: null, verdictState: null, result: null, _result: null, _flagged: false })
    if (items.length > 400) items = items.filter((x) => x.verdict !== null || x.state !== 'ready' || Date.parse(x.ts) > Date.now() - 600000)
    return id
  }

  const hostOf = (u: string) => { try { return new URL(u).host.toLowerCase() } catch { return '' } }
  const originOf = (u: string) => { try { return new URL(u).origin } catch { return '' } }
  const validUrl = (u: string) => {
    if (u === '') return true
    try {
      const x = new URL(u)
      const loop = ['localhost', '127.0.0.1', '[::1]'].includes(x.hostname)
      return (x.protocol === 'https:' || (x.protocol === 'http:' && loop)) && !x.username && !x.password && !x.search && !x.hash && u.length <= 2048
    } catch { return false }
  }
  const probe = (url: string, key: string): { error?: ChatTestError; ok: boolean; contextReady: boolean } => {
    const h = hostOf(url)
    if (key === 'wrong' || h.includes('unauth')) return { ok: false, contextReady: false, error: 'unauthorized' }
    if (h.includes('wrongaddr')) return { ok: false, contextReady: false, error: 'wrong_address' }
    if (h.includes('refused')) return { ok: false, contextReady: false, error: 'no_connection' }
    if (h.includes('timeout')) return { ok: false, contextReady: false, error: 'timeout' }
    if (h.includes('busy')) return { ok: false, contextReady: false, error: 'rate_limited' }
    if (h.includes('err5')) return { ok: false, contextReady: false, error: 'service_error' }
    if (h.includes('weird')) return { ok: false, contextReady: false, error: 'unexpected_answer' }
    if (h.includes('other')) return { ok: true, contextReady: true, error: 'other_client' }
    if (h.includes('noctx')) return { ok: true, contextReady: false, error: 'context_not_ready' }
    return { ok: true, contextReady: true }
  }
  const serviceState = (): ChatServiceState => {
    if (!settings.enabled) return 'off'
    if (!settings.url || !settings.keySet) return 'not_ready'
    const p = probe(settings.url, storedKey)
    if (p.error === 'unauthorized') return 'unauthorized'
    if (p.error === 'wrong_address') return 'wrong_address'
    if (p.error === 'other_client') return 'other_client'
    if (p.error === 'timeout' || p.error === 'rate_limited' || p.error === 'service_error' || p.error === 'no_connection') return 'unavailable'
    return 'ok'
  }
  const openCount = (allServers: boolean) => items.filter((i) => inOpen(i) && (allServers || visible(i))).length
  const settingsBody = (): ChatModerationSettings => ({
    enabled: settings.enabled, url: settings.url, keySet: settings.keySet, state: serviceState(), stateSince: settings.since, dropped, skipped, waiting: items.filter((i) => i.state === 'ready').length,
    open: openCount(true), deletions: { pending: pending(), refused: refused.map((r) => ({ ...r })) },
  })
  const needSettings = () => { if (!deps.everywhere('settings.manage')) throw new ApiError(403, 'forbidden') }
  const bad = (field: string) => new ApiError(400, 'bad_request', { field })

  /** The account sees the page: switched on, or flagged messages wait; for the settings role without a server check. */
  function pageVisible(): boolean {
    seed()
    const manage = deps.everywhere('settings.manage')
    const anyOpen = items.some((i) => inOpen(i) && (manage || visible(i)))
    const reviews = deps.servers().some((s) => deps.can(s.id, 'chat.review'))
    return (manage || reviews) && (settings.enabled || anyOpen)
  }

  // ---- removing a person ----
  const erased = new Set<number>()
  let changedOnce = false
  let busyOnce = false
  const hash = (s: string) => { let h = 0x811c9dc5; for (let i = 0; i < s.length; i++) { h ^= s.charCodeAt(i); h = Math.imul(h, 0x01000193) } return (h >>> 0).toString(16).padStart(8, '0') }
  const idKey = (k: string, v: string) => `${k}\0${v.toLowerCase()}`
  const kinds: EraseKind[] = ['uuid', 'hwid', 'steamId']
  const normSteam = (v: string) => {
    const t = v.trim()
    if (/^7656119\d{10}$/.test(t)) return `0x0110000100${BigInt(t).toString(16).slice(-6).padStart(6, '0')}`.toUpperCase().replace('0X', '0x')
    return t
  }
  const startOf = (body: { sessionId?: number; kind?: EraseKind; value?: string }, all: Session[]) => {
    if (body.sessionId !== undefined) {
      if (!Number.isInteger(body.sessionId)) throw bad('sessionId')
      const s = all.find((x) => x.id === body.sessionId)
      if (!s) throw new ApiError(404, 'not_found')
      return { session: s, ids: kinds.map((k) => ({ kind: k, value: s[k] })).filter((x) => x.value) }
    }
    if (!body.kind || !kinds.includes(body.kind)) throw bad('kind')
    const value = body.kind === 'steamId' ? normSteam(String(body.value ?? '')) : String(body.value ?? '').trim()
    if (!value || value.length > 200) throw bad('value')
    return { session: null, ids: [{ kind: body.kind, value }] }
  }

  function build(body: { sessionId?: number; kind?: EraseKind; value?: string; picks?: { kind: EraseKind; value: string }[] }): ErasePreview & { _sessions: Session[] } {
    const all = deps.sessions().filter((s) => !erased.has(s.id))
    const start = startOf(body, all)
    if (start.ids.some((x) => x.value.toLowerCase() === 'm0000000000000002')) throw new ApiError(409, 'too_many')
    const idents = new Map<string, EraseIdentity>()
    const add = (kind: EraseKind, value: string, via: EraseIdentity['links'][number]) => {
      const k = idKey(kind, value)
      const have = idents.get(k)
      if (have) { if (!have.links.some((l) => l.via === via.via && l.value === via.value)) have.links.push(via); return }
      idents.set(k, { kind, value, names: [], visits: 0, servers: [], firstSeen: null, lastSeen: null, links: [via], selected: false, shared: false, online: false })
    }
    for (const x of start.ids) add(x.kind, x.value, { via: 'start' })
    // follow shared identifiers until nothing new turns up
    for (let round = 0; round < 4; round++) {
      let grew = false
      for (const s of all) {
        const held = kinds.map((k) => ({ kind: k, value: s[k] })).filter((x) => x.value)
        const via = held.find((h) => idents.has(idKey(h.kind, h.value)))
        if (!via) continue
        for (const h of held) if (!idents.has(idKey(h.kind, h.value))) { add(h.kind, h.value, { via: via.kind, value: via.value }); grew = true }
      }
      if (!grew) break
    }
    for (const id of idents.values()) {
      const held = all.filter((s) => s[id.kind] && s[id.kind].toLowerCase() === id.value.toLowerCase())
      id.visits = held.length
      id.names = [...new Set(held.map((s) => s.name))].slice(0, 6)
      id.servers = [...new Set(held.map((s) => s.serverId))].slice(0, 6)
      id.firstSeen = held.length ? held.reduce((a, s) => (s.joinedAt < a ? s.joinedAt : a), held[0]!.joinedAt) : null
      id.lastSeen = held.length ? held.reduce((a, s) => ((s.leftAt ?? s.joinedAt) > a ? (s.leftAt ?? s.joinedAt) : a), held[0]!.joinedAt) : null
      id.online = held.some((s) => !s.leftAt)
    }
    const typed = body.sessionId === undefined
    const list = [...idents.values()]
    if (list.some((x) => x.value.toLowerCase() === 'm0000000000000005')) { const x = list.find((y) => y.value.toLowerCase() === 'm0000000000000005')!; x.visits = 240; x.shared = true; x.names = ['Pixelfox', 'Quillon']; x.servers = ['s1', 's2'] }
    // the default selection: same UUID or SteamID; a hardware id link is shown, not selected
    const startHwidOnly = start.ids.every((x) => x.kind === 'hwid')
    for (const x of list) x.selected = x.links.some((l) => l.via === 'start') ? (x.kind !== 'hwid' || startHwidOnly || typed) : !x.links.every((l) => l.via === 'hwid')
    const picks = body.picks ? new Set(body.picks.map((p) => idKey(p.kind, p.value))) : new Set(list.filter((x) => x.selected).map((x) => idKey(x.kind, x.value)))
    if (body.picks) { for (const p of body.picks) if (!idents.has(idKey(p.kind, p.value))) throw bad('picks'); for (const x of list) x.selected = picks.has(idKey(x.kind, x.value)) }
    const picked = (kind: EraseKind, v: string) => !!v && picks.has(idKey(kind, v))
    const goes = (s: Session) => picked('uuid', s.uuid) || picked('steamId', s.steamId) || (picked('hwid', s.hwid) && !s.uuid && !s.steamId)
    const sessions = all.filter(goes)
    const bans = deps.bans().filter((b) => picked('uuid', b.uuid) || picked('steamId', b.steamId) || picked('hwid', b.hwid))
    const names = new Set(sessions.map((s) => s.name))
    seed()
    const counts: EraseCounts = { sessions: sessions.length, logLines: sessions.length * 7, checks: items.filter((i) => i.messages.some((m) => names.has(m.name))).length, bans: bans.length, audit: sessions.length > 1 ? 1 : 0 }
    const identities: EraseIdentity[] = list
    const token = hash(JSON.stringify(identities.map((x) => [x.kind, x.value, x.visits, x.names])) + bans.map((b) => b.id).join(','))
    return { identities, online: sessions.some((s) => !s.leftAt), counts, token, _sessions: sessions }
  }

  function handle(method: string, path: string, qp: URLSearchParams, body: any, meName: string): unknown {
    let m: RegExpMatchArray | null
    if (path === '/chat-moderation' && method === 'GET') { needSettings(); seed(); return settingsBody() }
    if (path === '/chat-moderation' && method === 'PUT') {
      needSettings(); seed()
      if (typeof body?.enabled !== 'boolean') throw bad('enabled')
      if (typeof body.url !== 'string' || !validUrl(body.url)) throw bad('url')
      if (body.key !== undefined && (typeof body.key !== 'string' || !/^[\x21-\x7e]{0,512}$/.test(body.key))) throw bad('key')
      const url = body.url.replace(/\/+$/, '')
      if (body.newService !== undefined && typeof body.newService !== 'boolean') throw bad('newService')
      const changedUrl = url !== settings.url
      deps.fresh() // every save, also one that only changes the switch
      const keyAfter = body.key === undefined ? settings.keySet : body.key !== ''
      if (body.enabled && (!url || !keyAfter)) throw new ApiError(409, 'incomplete')
      const moved = !!url && originOf(url) !== originOf(settings.url)
      if (moved && !body.key) throw new ApiError(409, 'key_needed')
      const confirms = serviceState() === 'other_client'
      if (pending() > 0 && (!url || body.key === '' || moved || confirms)) throw new ApiError(409, 'deletions_pending')
      if (moved && holdsOld && body.newService !== true) throw new ApiError(409, 'service_in_use')
      if (moved && body.newService === true) holdsOld = false
      const detail = [`enabled=${body.enabled}`, `host=${hostOf(url)}`, body.key === undefined ? '' : `key=${body.key === '' ? 'removed' : settings.keySet ? 'replaced' : 'set'}`].filter(Boolean).join(' ')
      settings.enabled = body.enabled; settings.url = url
      if (body.key !== undefined) { storedKey = body.key; settings.keySet = body.key !== '' }
      settings.since = iso()
      deps.audit('chat_moderation.update', '', changedUrl || body.key !== undefined || confirms ? detail : 'no change')
      return settingsBody()
    }
    if (path === '/chat-moderation/test' && method === 'POST') {
      needSettings()
      const url = typeof body?.url === 'string' && body.url !== '' ? body.url.replace(/\/+$/, '') : settings.url
      if (!validUrl(url)) throw bad('url')
      const typedKey = typeof body?.key === 'string' && body.key !== '' ? body.key : ''
      if (typedKey || url !== settings.url) deps.fresh()
      if (!url || (!typedKey && !settings.keySet)) throw new ApiError(409, 'incomplete')
      if (originOf(url) !== originOf(settings.url) && !typedKey) throw new ApiError(409, 'key_needed')
      return probe(url, typedKey || storedKey)
    }
    if (path === '/chat-moderation/resend' && method === 'POST') {
      needSettings()
      if (body?.refused === true) {
        if (body.since !== undefined) throw bad('since')
        const n = refused.length
        refused = []
        deps.audit('chat_moderation.resend', '', `count=${n} refused=true`)
        return { count: n }
      }
      const t = Date.parse(String(body?.since ?? ''))
      if (!body?.since || Number.isNaN(t)) throw bad('since')
      resent.push({ at: Date.now(), since: String(body.since) })
      const n = Date.now() - t < 7 * 86400000 ? 2 : 0
      deps.audit('chat_moderation.resend', '', `count=${n} since=${body.since}`)
      return { count: n }
    }
    if (path === '/chat-moderation/discard' && method === 'POST') {
      needSettings(); seed()
      const gone = items.filter((i) => i.verdict === null)
      items = items.filter((i) => i.verdict !== null)
      dropped = 0
      deps.audit('chat_moderation.discard', '', `count=${gone.length}`)
      return { count: gone.length }
    }
    if (path === '/chat-reviews' && method === 'GET') {
      seed()
      const viewName = qp.get('view') ?? 'open'
      if (!['open', 'other', 'done'].includes(viewName)) throw bad('view')
      const lim = qp.get('limit'), off = qp.get('offset')
      if (lim !== null && !(Number.isInteger(+lim) && +lim >= 1 && +lim <= 200)) throw bad('limit')
      if (off !== null && !(Number.isInteger(+off) && +off >= 0)) throw bad('offset')
      const limit = lim ? +lim : 50, offset = off ? +off : 0
      const server = qp.get('server')
      if (server) {
        if (!deps.can(server, 'servers.view')) throw new ApiError(404, 'not_found')
        if (!deps.can(server, 'chat.review')) throw new ApiError(403, 'forbidden')
      } else if (!deps.servers().some((s) => deps.can(s.id, 'chat.review'))) throw new ApiError(403, 'forbidden')
      const mine = items.filter((i) => listed(i) && visible(i) && (!server || i.serverId === server))
      const pick = viewName === 'done' ? mine.filter((i) => i.verdict !== null) : viewName === 'open' ? mine.filter(inOpen) : mine.filter((i) => i.verdict === null && !inOpen(i))
      pick.sort((a, b) => b.ts.localeCompare(a.ts))
      return { items: pick.slice(offset, offset + limit).map(view), total: pick.length, open: mine.filter(inOpen).length }
    }
    if ((m = path.match(/^\/servers\/([^/]+)\/chat-reviews\/([^/]+)$/)) && method === 'PUT') {
      seed()
      const sid = decodeURIComponent(m[1]!)
      if (!deps.can(sid, 'servers.view')) throw new ApiError(404, 'not_found')
      if (!deps.can(sid, 'chat.review')) throw new ApiError(403, 'forbidden')
      if (!VERDICT_SET.has(body?.verdict)) throw bad('verdict')
      const id = decodeURIComponent(m[2]!)
      const it = items.find((i) => i.id === id && i.serverId === sid)
      if (!it) throw new ApiError(404, 'check_not_found')
      if (it.state === 'failed' && !settings.enabled) throw new ApiError(409, 'off')
      it.verdict = body.verdict; it.verdictBy = meName; it.verdictAt = iso(); it.verdictState = it.state === 'scored' ? 'sent' : 'queued'
      if (it.state === 'failed') it.state = 'ready'
      deps.audit('chat.review', it.id, body.verdict)
      return view(it)
    }
    if (path === '/players/erase/preview' && method === 'POST') {
      if (!deps.everywhere('players.erase')) throw new ApiError(403, 'forbidden')
      const { _sessions, ...p } = build(body ?? {}); void _sessions
      deps.audit('identifiers.open', 'players.erase', '')
      return p
    }
    if (path === '/players/erase' && method === 'POST') {
      if (!deps.everywhere('players.erase')) throw new ApiError(403, 'forbidden')
      deps.fresh()
      if (!Array.isArray(body?.picks)) throw bad('picks')
      const full = build({ ...body, picks: undefined })
      if (full.identities.some((x) => x.value.toLowerCase() === 'm0000000000000006') && !busyOnce) { busyOnce = true; throw new ApiError(503, 'internal') } // Retry-After: the events are not all written yet
      if (full.identities.some((x) => x.value.toLowerCase() === 'm0000000000000003')) throw new ApiError(503, 'outcome_unknown')
      if (body.picks.length === 0 && full.identities.length > 0) throw bad('picks')
      const p = build(body)
      if (typeof body.token !== 'string' || body.token !== p.token) throw new ApiError(409, 'changed')
      if (p.identities.some((x) => x.value.toLowerCase() === 'm0000000000000004') && !changedOnce) { changedOnce = true; throw new ApiError(409, 'changed') }
      if (p._sessions.some((s) => !s.leftAt)) throw new ApiError(409, 'player_online')
      const ids = p._sessions.map((s) => s.id)
      ids.forEach((i) => erased.add(i))
      deps.eraseSessions(ids)
      const bans = body.bans === true ? deps.bans().filter((b) => p.identities.some((x) => x.selected && ((x.kind === 'uuid' && x.value === b.uuid) || (x.kind === 'steamId' && x.value === b.steamId) || (x.kind === 'hwid' && x.value === b.hwid)))) : []
      deps.removeBans(bans.map((b) => b.id))
      const names = new Set(p._sessions.map((s) => s.name))
      items = items.filter((i) => !i.messages.some((x) => names.has(x.name)))
      deps.audit('player.erase', '', `sessions=${ids.length} logLines=${p.counts.logLines} checks=${p.counts.checks} bans=${bans.length} audit=${p.counts.audit} deletions=${settings.keySet ? p.identities.filter((x) => x.selected).length : 0}`)
      return { sessions: ids.length, logLines: p.counts.logLines, checks: p.counts.checks, bans: bans.length, audit: p.counts.audit, deletions: settings.keySet ? p.identities.filter((x) => x.selected).length : 0, ringLines: ids.length * 2 }
    }
    return NO_MATCH
  }

  return { handle, take, pageVisible, isErased: (id: number) => erased.has(id), sessionsOf: () => erased }
}

const VERDICT_SET = new Set(['abuse', 'spam', 'neither', 'unsure'])
