// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import type { ChatReviewItem } from '../api'
import { fmtDistance, inView, loadMoreOffset, mergePage, needsKey, nextOpenId, notScoredYet, originOf, replaceItem, revealed, settingsBody, stateTone, testBody, testKey, testWorks, waitingKey } from './chatReview'

const item = (id: string, over: Partial<ChatReviewItem> = {}): ChatReviewItem => ({
  id, serverId: 's1', ts: '2026-12-23T10:00:00Z', channel: 'all', messages: [], state: 'scored', verdict: null, verdictBy: null, verdictAt: null, verdictState: null, result: null, ...over,
})
const result = { review: 'flagged' as const, language: 'en', abuse: { score: 0.9, threshold: 0.5, flagged: true }, spam: null, model: 'm' }

describe('what may be shown before a decision', () => {
  it('scores show only for a decided item that has an answer', () => {
    expect(revealed(item('a'))).toBe(false)
    expect(revealed(item('a', { result }))).toBe(false) // a result without a verdict is never shown
    expect(revealed(item('a', { verdict: 'abuse' }))).toBe(false)
    expect(revealed(item('a', { verdict: 'abuse', result }))).toBe(true)
  })
  it('a decision without an answer of the service is "not scored yet"', () => {
    expect(notScoredYet(item('a', { verdict: 'spam' }))).toBe(true)
    expect(notScoredYet(item('a', { verdict: 'spam', result }))).toBe(false)
    expect(notScoredYet(item('a'))).toBe(false)
  })
  it('names the state of an undecided item', () => {
    expect(waitingKey(item('a', { state: 'failed' }))).toBe('moderation.stateFailed')
    expect(waitingKey(item('a', { state: 'ready' }))).toBe('moderation.stateNotScored')
    expect(waitingKey(item('a', { state: 'scored' }))).toBe('')
  })
})

describe('growing the lists', () => {
  const list = [item('1'), item('2', { verdict: 'neither' }), item('3'), item('4', { verdict: 'spam' })]
  it('counts only items that still belong to the view for the next offset', () => {
    // two were decided on this page and left "open" on the server: offset 2, not 4 (or two messages would be skipped)
    expect(loadMoreOffset(list, 'open')).toBe(2)
    expect(loadMoreOffset(list, 'other')).toBe(2)
    expect(loadMoreOffset(list, 'done')).toBe(2)
    expect(inView(list[1]!, 'done')).toBe(true)
  })
  it('merges a page without doubles and keeps the first copy', () => {
    const next = mergePage(list, [item('3', { state: 'failed' }), item('5')])
    expect(next.map((i) => i.id)).toEqual(['1', '2', '3', '4', '5'])
    expect(next[2]!.state).toBe('scored')
  })
  it('replaces an item in place', () => {
    const next = replaceItem(list, item('3', { verdict: 'unsure' }))
    expect(next.map((i) => i.id)).toEqual(['1', '2', '3', '4'])
    expect(next[2]!.verdict).toBe('unsure')
  })
  it('finds the next open item after one, then the first before it', () => {
    expect(nextOpenId(list, '1')).toBe('3')
    expect(nextOpenId(list, '3')).toBe('1')
    expect(nextOpenId([item('a', { verdict: 'spam' })], 'a')).toBeNull()
  })
})

describe('the settings form', () => {
  it('sends the key only when one was typed (an empty string would delete the stored key)', () => {
    expect(settingsBody({ enabled: true, url: ' https://x.example/api ', key: '' })).toEqual({ enabled: true, url: 'https://x.example/api' })
    expect('key' in settingsBody({ enabled: true, url: 'https://x.example', key: '' })).toBe(false)
    expect(settingsBody({ enabled: false, url: '', key: 'k1' })).toEqual({ enabled: false, url: '', key: 'k1' })
    // only after the person said the address is another service
    expect(settingsBody({ enabled: true, url: 'https://y.example', key: 'k2' }, true)).toEqual({ enabled: true, url: 'https://y.example', key: 'k2', newService: true })
    expect('newService' in settingsBody({ enabled: true, url: 'https://y.example', key: 'k2' })).toBe(false)
  })
  it('tests the stored settings when nothing changed', () => {
    expect(testBody({ url: 'https://x.example', key: '' }, { url: 'https://x.example' })).toEqual({})
    expect(testBody({ url: 'https://y.example', key: 'k' }, { url: 'https://x.example' })).toEqual({ url: 'https://y.example', key: 'k' })
  })
  it('needs the key again for another origin, not for another path', () => {
    const stored = { url: 'https://x.example:8443/api' }
    expect(needsKey('https://x.example:8443/other', stored)).toBe(false)
    expect(needsKey('https://x.example:9443/api', stored)).toBe(true)
    expect(needsKey('http://x.example:8443/api', stored)).toBe(true)
    expect(needsKey('', stored)).toBe(false)
    expect(needsKey('https://x.example', { url: '' })).toBe(true)
    expect(originOf('not a url')).toBe('')
  })
})

describe('words for results', () => {
  it('gives every test result its own key, apart from the API error texts', () => {
    expect(testKey({ ok: true, contextReady: true })).toBe('chatmod.test_ok')
    expect(testKey({ ok: true, contextReady: false })).toBe('chatmod.test_context_not_ready')
    expect(testKey({ ok: false, contextReady: false, error: 'unauthorized' })).toBe('chatmod.test_unauthorized')
    expect(testKey({ ok: true, contextReady: true, error: 'other_client' })).toBe('chatmod.test_other_client')
    expect(testWorks({ ok: true, contextReady: true, error: 'other_client' })).toBe(false)
    expect(testWorks({ ok: true, contextReady: true })).toBe(true)
  })
  it('maps states to tones', () => {
    expect(stateTone('ok')).toBe('ok')
    expect(stateTone('off')).toBe('muted')
    expect(stateTone('unavailable')).toBe('warn')
    expect(stateTone('unauthorized')).toBe('danger')
    expect(stateTone('key_unreadable')).toBe('danger')
  })
  it('writes distances with a sign, in minutes from two minutes on', () => {
    expect(fmtDistance(-42, 'en')).toMatch(/^[-−]42\s?s$/)
    expect(fmtDistance(12, 'en')).toMatch(/^\+12\s?s$/)
    expect(fmtDistance(-300, 'en')).toMatch(/^[-−]5\s?m/)
    expect(fmtDistance(0, 'en')).toMatch(/^0\s?s$/)
  })
})
