// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import type { EraseIdentity, ErasePreview } from '../api'
import { canContinue, detectKind, failureOf, identKey, picksOf, removesAlone, selectionAfter, sensitiveKind } from './erase'

const ident = (kind: EraseIdentity['kind'], value: string, selected = false): EraseIdentity => ({ kind, value, names: [], visits: 1, servers: [], firstSeen: null, lastSeen: null, links: [{ via: 'start' }], selected, shared: false, online: false })
const preview = (identities: EraseIdentity[]): ErasePreview => ({ identities, online: false, counts: { sessions: 0, logLines: 0, checks: 0, bans: 0, audit: 0 }, token: 't' })

describe('typed values', () => {
  it('recognises the three kinds', () => {
    expect(detectKind('76561198000000001')).toBe('steamId')
    expect(detectKind('0x0110000100ABCDEF')).toBe('steamId')
    expect(detectKind('STEAM_0:1:123')).toBe('steamId')
    expect(detectKind('[U:1:123]')).toBe('steamId')
    expect(detectKind('5d3c0e2a-6a53-4a0e-9f4b-0c7d2b9a8e11')).toBe('uuid')
    expect(detectKind('m5A7E91C0D4B2F338')).toBe('hwid')
    expect(detectKind('something else')).toBeNull()
    expect(detectKind('')).toBeNull()
  })
})

describe('the selection', () => {
  const a = ident('uuid', 'u1', true), b = ident('hwid', 'h1'), c = ident('steamId', 's1', true)
  it('starts with the preselection of the server', () => {
    expect([...selectionAfter(null, preview([a, b, c]))]).toEqual([identKey(a), identKey(c)])
  })
  it('keeps the picks that still exist after a new preview, and falls back when none is left', () => {
    const prev = new Set([identKey(b), identKey(ident('uuid', 'gone'))])
    expect([...selectionAfter(prev, preview([a, b, c]))]).toEqual([identKey(b)])
    expect([...selectionAfter(new Set([identKey(ident('uuid', 'gone'))]), preview([a, b, c]))]).toEqual([identKey(a), identKey(c)])
  })
  it('sends exactly the picked identities', () => {
    expect(picksOf([a, b, c], new Set([identKey(c), identKey(b)]))).toEqual([{ kind: 'hwid', value: 'h1' }, { kind: 'steamId', value: 's1' }])
  })
  it('a history row without any identifier is removed alone', () => {
    expect(removesAlone(preview([]))).toBe(true)
    expect(removesAlone(preview([a]))).toBe(false)
  })
})

describe('when the button may be pressed', () => {
  const ok = { picked: 2, counting: false, countedFor: 'x', selection: 'x', hasToken: true }
  it('needs a pick, finished counting and counts of this very selection', () => {
    expect(canContinue(ok)).toBe(true)
    expect(canContinue({ ...ok, picked: 0 })).toBe(false)
    expect(canContinue({ ...ok, counting: true })).toBe(false)
    expect(canContinue({ ...ok, selection: 'y' })).toBe(false)
    expect(canContinue({ ...ok, hasToken: false })).toBe(false)
  })
})

describe('failures', () => {
  it('tells the cases apart', () => {
    expect(failureOf({ code: 'changed' })).toBe('changed')
    expect(failureOf({ code: 'player_online' })).toBe('online')
    expect(failureOf({ code: 'outcome_unknown' })).toBe('unknown')
    expect(failureOf({ code: 'too_many' })).toBe('other')
    expect(failureOf(new Error('x'))).toBe('other')
  })
  it('names the kind for Sensitive', () => {
    expect(sensitiveKind('steamId')).toBe('steam')
    expect(sensitiveKind('hwid')).toBe('hwid')
  })
})
