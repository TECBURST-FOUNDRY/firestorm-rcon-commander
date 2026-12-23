// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { createMockTransport } from './index'
import type { ChatModerationSettings, ChatReviewItem, ChatReviewList, ErasePreview } from '../api/types'

const code = (p: Promise<unknown>) => p.then(() => 'ok', (e) => `${e.code}${e.params?.field ? ':' + e.params.field : ''}`)
const as = async (user: 'admin' | 'mod') => {
  const t = createMockTransport(user === 'admin' ? 'admin' : 'moderator')
  await t.request('POST', '/auth/login', { username: user, password: 'x' })
  return t
}
const list = (t: Awaited<ReturnType<typeof as>>, q = '') => t.request<ChatReviewList>('GET', `/chat-reviews${q}`)
const SCORE_WORDS = ['"score"', '"threshold"', '"language"', '"model"', '"review"', '"abuse":{', '"spam":{', '"_result"']

describe('mock chat review list', () => {
  it('never carries a score, reason, language or model before a decision', async () => {
    const t = await as('admin')
    for (const view of ['open', 'other']) {
      const l = await list(t, `?view=${view}`)
      expect(l.items.length).toBeGreaterThan(0)
      const text = JSON.stringify(l)
      for (const w of SCORE_WORDS) expect(text).not.toContain(w)
      expect(l.items.every((i) => i.result === null && i.verdict === null)).toBe(true)
    }
    const done = await list(t, '?view=done')
    expect(done.items.every((i) => i.verdict !== null && i.result !== null)).toBe(true)
  })
  it('answers with an object, counts the open ones and pages', async () => {
    const t = await as('admin')
    const a = await list(t, '?view=open&limit=3')
    expect(a.items).toHaveLength(3)
    expect(a.total).toBeGreaterThan(3)
    expect(a.open).toBe(a.total)
    const b = await list(t, '?view=open&limit=3&offset=3')
    expect(b.items.map((i) => i.id)).not.toContain(a.items[0]!.id)
    expect(await code(list(t, '?view=nope'))).toBe('bad_request:view')
    expect(await code(list(t, '?limit=0'))).toBe('bad_request:limit')
  })
  it('a moderator sees only the servers of the binding; a viewer is refused', async () => {
    const admin = await as('admin')
    const mod = await as('mod')
    const all = await list(admin)
    const mine = await list(mod)
    expect(mine.total).toBeGreaterThan(0)
    expect(mine.total).toBeLessThan(all.total)
    const viewer = createMockTransport('viewer')
    await viewer.request('POST', '/auth/login', { username: 'viewer', password: 'x' })
    expect(await code(list(viewer))).toBe('forbidden')
  })
  it('a decision shows scores, leaves the open view and keeps the open count right', async () => {
    const t = await as('admin')
    const open = await list(t)
    const first = open.items[0]!
    const done = await t.request<ChatReviewItem>('PUT', `/servers/${first.serverId}/chat-reviews/${first.id}`, { verdict: 'neither' })
    expect(done.verdict).toBe('neither')
    expect(done.result?.abuse?.score).toBeGreaterThan(0)
    const after = await list(t)
    expect(after.items.map((i) => i.id)).not.toContain(first.id)
    expect(after.open).toBe(open.open - 1)
    // changing it again is allowed
    expect((await t.request<ChatReviewItem>('PUT', `/servers/${first.serverId}/chat-reviews/${first.id}`, { verdict: 'abuse' })).verdict).toBe('abuse')
  })
  it('refuses a verdict on a message the service never answered while the feature is off', async () => {
    const t = await as('admin')
    const failed = (await list(t, '?view=other')).items.find((i) => i.state === 'failed')!
    expect(failed).toBeTruthy()
    ;(globalThis as { __mockDeliverDeletions?: () => void }).__mockDeliverDeletions?.()
    await t.request('PUT', '/chat-moderation', { enabled: false, url: 'https://moderation.example.org/api' })
    expect(await code(t.request('PUT', `/servers/${failed.serverId}/chat-reviews/${failed.id}`, { verdict: 'spam' }))).toBe('off')
    await t.request('PUT', '/chat-moderation', { enabled: true, url: 'https://moderation.example.org/api' })
    expect((await t.request<ChatReviewItem>('PUT', `/servers/${failed.serverId}/chat-reviews/${failed.id}`, { verdict: 'spam' })).state).toBe('ready')
  })
  it('refuses a verdict that is no verdict, and a check that was not taken in', async () => {
    const t = await as('admin')
    const first = (await list(t)).items[0]!
    expect(await code(t.request('PUT', `/servers/${first.serverId}/chat-reviews/${first.id}`, { verdict: 'guilty' }))).toBe('bad_request:verdict')
    expect(await code(t.request('PUT', `/servers/${first.serverId}/chat-reviews/ffffffff-ffff-4fff-8fff-ffffffffffff`, { verdict: 'spam' }))).toBe('check_not_found')
  })
  it('me.chatModeration is true for the reviewers and false for a viewer', async () => {
    expect((await (await as('admin')).request<{ chatModeration: boolean }>('GET', '/auth/me')).chatModeration).toBe(true)
    const v = createMockTransport('viewer'); await v.request('POST', '/auth/login', { username: 'viewer', password: 'x' })
    expect((await v.request<{ chatModeration: boolean }>('GET', '/auth/me')).chatModeration).toBe(false)
  })
})

describe('mock chat moderation settings', () => {
  const save = (t: Awaited<ReturnType<typeof as>>, body: unknown) => t.request<ChatModerationSettings>('PUT', '/chat-moderation', body)
  it('is for settings.manage only, and never returns the key', async () => {
    expect(await code((await as('mod')).request('GET', '/chat-moderation'))).toBe('forbidden')
    const s = await (await as('admin')).request<ChatModerationSettings>('GET', '/chat-moderation')
    expect(s.keySet).toBe(true)
    expect(JSON.stringify(s)).not.toContain('mock-key')
    expect(s.deletions.refused[0]).toMatchObject({ status: 422, code: 'bad_request' })
  })
  it('asks for the key when the origin changes, and checks the address', async () => {
    const t = await as('admin')
    expect(await code(save(t, { enabled: true, url: 'https://other-host.example/api' }))).toBe('key_needed')
    expect(await code(save(t, { enabled: true, url: 'http://remote.example' }))).toBe('bad_request:url')
    expect(await code(save(t, { enabled: true, url: 'https://moderation.example.org/api?x=1' }))).toBe('bad_request:url')
    expect(await code(save(t, { enabled: true }))).toBe('bad_request:url')
    expect(await code(save(t, { enabled: true, url: 'https://new-host.example/', key: 'abc' }))).toBe('deletions_pending')
    ;(globalThis as { __mockDeliverDeletions?: () => void }).__mockDeliverDeletions?.()
    // the old service holds messages: the move needs the word that it is another service
    expect(await code(save(t, { enabled: true, url: 'https://new-host.example/', key: 'abc' }))).toBe('service_in_use')
    const ok = await save(t, { enabled: true, url: 'https://new-host.example/', key: 'abc', newService: true })
    expect(ok.url).toBe('https://new-host.example')
  })
  it('lets an address change on that does not move to another origin without the word', async () => {
    const t = await as('admin')
    expect((await save(t, { enabled: true, url: 'https://moderation.example.org/other-path' })).url).toBe('https://moderation.example.org/other-path')
  })
  it('keeps outstanding deletions from being cut off', async () => {
    const t = await as('admin')
    expect((await t.request<ChatModerationSettings>('GET', '/chat-moderation')).deletions.pending).toBe(2)
    expect(await code(save(t, { enabled: false, url: '' }))).toBe('deletions_pending')
    expect(await code(save(t, { enabled: false, url: 'https://moderation.example.org/api', key: '' }))).toBe('deletions_pending')
  })
  it('needs a fresh login for a key', async () => {
    const t = await as('admin')
    ;(globalThis as { __mockAgeSession?: () => void }).__mockAgeSession?.()
    expect(await code(save(t, { enabled: true, url: 'https://moderation.example.org/api', key: 'k' }))).toBe('reauth_required')
  })
  it('gives every test result a code a developer can reach', async () => {
    const t = await as('admin')
    const test = (url: string, key = 'k') => t.request<{ ok: boolean; contextReady: boolean; error?: string }>('POST', '/chat-moderation/test', { url, key })
    expect(await test('https://moderation.example.org/api')).toMatchObject({ ok: true, contextReady: true })
    for (const [host, error] of [['unauth', 'unauthorized'], ['wrongaddr', 'wrong_address'], ['refused', 'no_connection'], ['timeout', 'timeout'], ['busy', 'rate_limited'], ['err5', 'service_error'], ['weird', 'unexpected_answer'], ['noctx', 'context_not_ready'], ['other', 'other_client']] as const) {
      expect((await test(`https://${host}.example`)).error).toBe(error)
    }
    expect((await test('https://fine.example', 'wrong')).error).toBe('unauthorized')
    expect(await code(t.request('POST', '/chat-moderation/test', { url: 'https://other-host.example' }))).toBe('key_needed')
  })
  it('resends and discards', async () => {
    const t = await as('admin')
    expect(await t.request('POST', '/chat-moderation/resend', { since: new Date(Date.now() - 86400000).toISOString() })).toEqual({ count: 2 })
    expect(await code(t.request('POST', '/chat-moderation/resend', { since: 'yesterday' }))).toBe('bad_request:since')
    // the refused deletions go out again; both words, or none, is a bad request
    expect(await code(t.request('POST', '/chat-moderation/resend', { refused: true, since: new Date().toISOString() }))).toBe('bad_request:since')
    expect(await t.request('POST', '/chat-moderation/resend', { refused: true })).toEqual({ count: 1 })
    expect((await t.request<ChatModerationSettings>('GET', '/chat-moderation')).deletions.refused).toEqual([])
    const before = await list(t)
    const gone = await t.request<{ count: number }>('POST', '/chat-moderation/discard', {})
    expect(gone.count).toBeGreaterThanOrEqual(before.total)
    expect((await list(t)).total).toBe(0)
  })
})

describe('mock removing a person', () => {
  const preview = (t: Awaited<ReturnType<typeof as>>, body: unknown) => t.request<ErasePreview>('POST', '/players/erase/preview', body)
  const hwid = 'm5A7E91C0D4B2F338' // the demo cheater with three names (mock/index.ts)
  it('is for players.erase only', async () => {
    expect(await code(preview(await as('mod'), { kind: 'hwid', value: hwid }))).toBe('forbidden')
  })
  it('lists the identities that share a session, selects the start and explains the links', async () => {
    const t = await as('admin')
    const p = await preview(t, { kind: 'steamId', value: '0x0110000100DEADBEEF' })
    expect(p.identities[0]).toMatchObject({ kind: 'steamId', links: [{ via: 'start' }], selected: true })
    const h = p.identities.find((x) => x.kind === 'hwid')!
    expect(h.value).toBe(hwid)
    expect(h.names.length).toBe(3)
    expect(h.links[0]).toMatchObject({ via: 'steamId' })
    expect(p.counts.sessions).toBeGreaterThanOrEqual(3)
    expect(p.token).toMatch(/^[0-9a-f]{8}$/)
  })
  it('a typed hardware id alone is selected; a value nobody holds is one identity with no visits', async () => {
    const t = await as('admin')
    expect((await preview(t, { kind: 'hwid', value: hwid })).identities[0]!.selected).toBe(true)
    const none = await preview(t, { kind: 'uuid', value: 'nobody-here' })
    expect(none.identities).toHaveLength(1)
    expect(none.identities[0]!.visits).toBe(0)
    expect(none.counts.sessions).toBe(0)
  })
  it('counts follow the picks, and a removal needs the matching token', async () => {
    const t = await as('admin')
    const p = await preview(t, { kind: 'steamId', value: '0x0110000100DEADBEEF' })
    const start = { kind: p.identities[0]!.kind, value: p.identities[0]!.value }
    const fewer = await preview(t, { kind: 'steamId', value: '0x0110000100DEADBEEF', picks: [start] })
    expect(fewer.counts.sessions).toBeLessThanOrEqual(p.counts.sessions)
    expect(await code(t.request('POST', '/players/erase', { kind: 'steamId', value: '0x0110000100DEADBEEF', picks: [start], bans: false, token: 'stale' }))).toBe('changed')
    expect(await code(t.request('POST', '/players/erase', { kind: 'steamId', value: '0x0110000100DEADBEEF', picks: [], bans: false, token: p.token }))).toBe('bad_request:picks')
  })
  it('removes the sessions from the history once', async () => {
    const t = await as('admin')
    const body = { kind: 'steamId' as const, value: '0x0110000100DEADBEEF' }
    const p = await preview(t, body)
    const picks = p.identities.filter((x) => x.selected).map((x) => ({ kind: x.kind, value: x.value }))
    const r = await t.request<{ sessions: number }>('POST', '/players/erase', { ...body, picks, bans: false, token: p.token })
    expect(r.sessions).toBe(p.counts.sessions)
    const again = await preview(t, body)
    expect(again.counts.sessions).toBe(0)
  })
  it('reaches the error cases of the developer', async () => {
    const t = await as('admin')
    expect(await code(preview(t, { kind: 'hwid', value: 'm0000000000000002' }))).toBe('too_many')
    const unknown = await preview(t, { kind: 'hwid', value: 'm0000000000000003' })
    expect(await code(t.request('POST', '/players/erase', { kind: 'hwid', value: 'm0000000000000003', picks: [{ kind: 'hwid', value: 'm0000000000000003' }], bans: false, token: unknown.token }))).toBe('outcome_unknown')
    const shared = await preview(t, { kind: 'hwid', value: 'm0000000000000005' })
    expect(shared.identities[0]).toMatchObject({ shared: true, visits: 240 })
    const one = await preview(t, { kind: 'hwid', value: 'm0000000000000004' })
    const body = { kind: 'hwid', value: 'm0000000000000004', picks: [{ kind: 'hwid', value: 'm0000000000000004' }], bans: false, token: one.token }
    expect(await code(t.request('POST', '/players/erase', body))).toBe('changed')
    expect(await code(t.request('POST', '/players/erase', body))).toBe('ok')
    // busy: the first removal is a 503, the same request a moment later goes through
    const busy = await preview(t, { kind: 'hwid', value: 'm0000000000000006' })
    const again = { kind: 'hwid', value: 'm0000000000000006', picks: [{ kind: 'hwid', value: 'm0000000000000006' }], bans: false, token: busy.token }
    const failed = await t.request('POST', '/players/erase', again).catch((e: { status: number; code: string }) => e) as { status: number; code: string }
    expect([failed.status, failed.code]).toEqual([503, 'internal'])
    expect(await code(t.request('POST', '/players/erase', again))).toBe('ok')
  })
})
