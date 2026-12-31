// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { containsSensitive, isIPv6, MASK, maskShown, maskText } from './masker'

const leaks = (out: string, ...raw: string[]) => raw.filter((r) => out.includes(r))

describe('maskText with real log formats', () => {
  it('masks the join line (ip + empty hwid + steam)', () => {
    const line = 'PLAYER | Enter; | GDI,256,TECBURST | from | 192.168.1.1 | hwid | | nosteam | UUID |'
    const out = maskText(line)
    expect(out).not.toContain('192.168.1.1')
    expect(out).toContain('GDI,256,TECBURST')
    expect(out).toContain('nosteam')
  })

  it('masks hwid and game-style uuid lines', () => {
    const line = 'PLAYER | HWID; | player | GDI,256,TECBURST | hwid | mEFD82363000001A4 | UUID | a076c4156-3071'
    const out = maskText(line)
    expect(leaks(out, 'mEFD82363000001A4', 'a076c4156-3071')).toEqual([])
    expect(out).toContain('TECBURST')
  })

  it('masks the exit line and prototype test formats', () => {
    expect(maskText('PLAYER | Exit; | GDI,256,TECBURST | from | 192.168.1.1')).not.toContain('192.168.1.1')
    expect(maskText('07:41:44 PLAYER | Enter; | GDI,256,TECBURST')).toBe('07:41:44 PLAYER | Enter; | GDI,256,TECBURST')
  })

  it('masks hwid, uuid, steam without a key too', () => {
    const out = maskText('lost mEFD82363000001A4 and a076c4156-3071 and 0x0110000100000001')
    expect(leaks(out, 'mEFD82363000001A4', 'a076c4156-3071', '0x0110000100000001')).toEqual([])
  })
})

describe('maskText formats', () => {
  it('HWID and UUID of the game in free text, without a key word', () => {
    for (const id of ['c1a2b3d4e-f5a6-4b7c-8d9e-0f1a2b3c4d5e', 'e5d4c3b2a-91f0-40b39-0a5f-e1d2c3b4a59']) {
      expect(maskText(`same as ${id}, watch out`)).toBe(`same as ${MASK}, watch out`)
    }
    for (const s of ['2026-12-21', 'CNC-Field-Day', '10-20-30', 'a-b-c']) expect(maskText(s)).toBe(s)
  })
  it('IPv4 incl. with port', () => {
    expect(maskText('from 10.0.0.7:7777 ok')).toBe(`from ${MASK}:7777 ok`)
    expect(maskText('8.8.8.8')).toBe(MASK)
  })
  it('does not mask versions, times, maps or plain chat', () => {
    for (const s of ['Release 1.0.1250', 'build 18775', '19:04:12 chat', 'CQ-StormPoint', 'hello 300.1.1.1 x', 'gg wp 12:30']) {
      expect(maskText(s)).toBe(s)
    }
  })
  it('IPv6 full, compressed, loopback, mapped', () => {
    for (const ip of ['2001:db8:85a3:0:0:8a2e:370:7334', '2001:db8::1', 'fe80::1ff:fe23:4567:890a', '::1', '::ffff:192.168.1.5']) {
      const out = maskText(`ip ${ip} end`)
      expect(out, ip).toBe(`ip ${MASK} end`)
    }
    expect(isIPv6('12:30:45')).toBe(false)
    expect(maskText('Map::Name and a::b')).toBe('Map::Name and a::b'.replace('a::b', MASK))
  })
  it('UUID standard', () => {
    expect(maskText('id 123e4567-e89b-12d3-a456-426614174000.')).toBe(`id ${MASK}.`)
  })
  it('SteamID hex and decimal', () => {
    expect(maskText('steam 0x0110000100ABCDEF!')).toBe(`steam ${MASK}!`)
    expect(maskText('76561198000000001')).toBe(MASK)
  })
  it('long hex run', () => {
    expect(maskText('x A1B2C3D4E5F60718 y')).toBe(`x ${MASK} y`)
  })
  it('is idempotent and handles empty', () => {
    const once = maskText('a 1.2.3.4 b')
    expect(maskText(once)).toBe(once)
    expect(maskText('')).toBe('')
  })
  it('a character nobody sees does not keep an address readable', () => {
    for (const c of ['\u202e', '\u2068\u2069', '\u200e', '\u200b', '\u2069']) expect(maskShown(`from 1.2.${c}3.4 x`)).toBe(`from ${MASK} x`)
    expect(maskShown('\u20681.2.3.4\u2069 (3) \u2068Kane\u2069')).toBe(`\u2068${MASK}\u2069 (3) \u2068Kane\u2069`) // our own isolates stay
    expect(maskShown('👩\u200d🚀 gg')).toBe('👩\u200d🚀 gg')
  })
  it('containsSensitive', () => {
    expect(containsSensitive('from 1.2.3.4')).toBe(true)
    expect(containsSensitive('gg')).toBe(false)
  })
})
