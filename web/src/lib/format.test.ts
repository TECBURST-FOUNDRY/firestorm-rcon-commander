// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { formatDateTime, formatTime, isValidZone, zoneHint } from './format'

const iso = '2026-12-19T19:52:21Z'
const o = (format: 'auto' | '24' | '12', zone: string, locale = 'en-US') => ({ format, zone, locale })

describe('formatTime', () => {
  it('24-hour has no AM/PM', () => {
    expect(formatTime(iso, o('24', 'UTC'))).toBe('19:52:21')
  })
  it('12-hour shows PM', () => {
    expect(formatTime(iso, o('12', 'UTC'))).toMatch(/^7:52:21\s?PM$/)
  })
  it('auto follows the locale', () => {
    expect(formatTime(iso, o('auto', 'UTC', 'en-US'))).toMatch(/PM/)
    expect(formatTime(iso, o('auto', 'UTC', 'de-DE'))).toBe('19:52:21')
  })
  it('midnight is 00:xx in 24-hour', () => {
    expect(formatTime('2026-12-19T00:05:00Z', o('24', 'UTC'))).toBe('00:05:00')
  })
  it('applies an explicit zone', () => {
    expect(formatTime(iso, o('24', 'Asia/Tokyo'))).toBe('04:52:21')
    expect(formatTime(iso, o('24', 'America/New_York'))).toBe('14:52:21')
  })
  it('UTC differs from a zone with an offset', () => {
    expect(formatTime(iso, o('24', 'UTC'))).not.toBe(formatTime(iso, o('24', 'Asia/Kolkata')))
  })
  it('unknown zone falls back to local instead of throwing', () => {
    expect(() => formatTime(iso, o('24', 'Not/AZone'))).not.toThrow()
  })
})

describe('formatDateTime', () => {
  it('includes the date and honours zone and cycle', () => {
    const s = formatDateTime(iso, o('24', 'Asia/Tokyo'))
    expect(s).toContain('Dec 20, 2026')
    expect(s).toContain('04:52')
    expect(formatDateTime(iso, o('12', 'UTC'))).toMatch(/7:52\s?PM/)
  })
  it('empty for null', () => {
    expect(formatDateTime(null, o('24', 'UTC'))).toBe('')
  })
})

describe('zones', () => {
  it('validates', () => {
    expect(isValidZone('UTC')).toBe(true)
    expect(isValidZone('local')).toBe(true)
    expect(isValidZone('Europe/Berlin')).toBe(true)
    expect(isValidZone('nope')).toBe(false)
  })
  it('hint is empty for local', () => {
    expect(zoneHint('local')).toBe('')
    expect(zoneHint('UTC')).toBe('UTC')
  })
})

describe('fmtDuration', () => {
  const t0 = '2026-01-01T10:00:00Z'
  it('uses the unit of the language', async () => {
    const { fmtDuration } = await import('./format')
    expect(fmtDuration(t0, '2026-01-01T10:42:00Z', 'en')).toBe('42 min')
    expect(fmtDuration(t0, '2026-01-01T11:05:00Z', 'en')).toBe('1:05 h')
    expect(fmtDuration(t0, '2026-01-01T10:42:00Z', 'ru')).toMatch(/^42 мин/)
    expect(fmtDuration(t0, '2026-01-01T10:42:00Z', 'ja')).toMatch(/42/)
  })
})
