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
    for (const s of [
      'Release 1.0.1250',
      'build 18775',
      '19:04:12 chat',
      'CQ-StormPoint',
      'hello 300.1.1.1 x',
      'gg wp 12:30',
    ]) {
      expect(maskText(s)).toBe(s)
    }
  })
  it('IPv6 full, compressed, loopback, mapped', () => {
    for (const ip of [
      '2001:db8:85a3:0:0:8a2e:370:7334',
      '2001:db8::1',
      'fe80::1ff:fe23:4567:890a',
      '::1',
      '::ffff:192.168.1.5',
    ]) {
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
  it('a character nobody sees does not keep any part of an identifier readable', () => {
    const ids = [
      '203.0.113.77',
      '2001:db8::dead:beef:1:2',
      '0a1b2c3d-4e5f-6789-abcd-ef0123456789',
      '76561198000000001',
      '0x0110000100ABCDEF',
      'A1B2C3D4E5F60718',
    ]
    for (const c of ['\u202e', '\u2068\u2069', '\u200e', '\u200b', '\u2069', '\ufe0f', '\u034f', '\u3164', '\u0001'])
      for (const id of ids)
        for (let i = 1; i < id.length; i++)
          expect(maskShown(`from ${id.slice(0, i)}${c}${id.slice(i)} x`), `${id} at ${i}`).toBe(`from ${MASK} x`)
    expect(maskShown('hwid |\u200b short99')).not.toContain('short99')
    expect(maskShown('abc\u200b1.2.3.4 and 5.6.\u200b7.8')).toBe(`abc\u200b${MASK} and ${MASK}`) // each of the two ways misses one of them
    expect(maskShown('abc\u200b1.2.3.4')).toBe(`abc\u200b${MASK}`)
  })
  it('two identifiers glued by an unseen character are both hidden, and a neighbour stays', () => {
    const ids = [
      '203.0.113.77',
      '2001:db8::dead:beef:1:2',
      '0a1b2c3d-4e5f-6789-abcd-ef0123456789',
      '76561198000000001',
      '0x0110000100ABCDEF',
      'A1B2C3D4E5F60718',
    ]
    for (const x of ids) {
      for (const y of ids) expect(maskShown(`${x}\u200b${y}`), `${x} ${y}`).toBe(MASK)
      expect(maskShown(`${x}\u200bx, x\u200b${x}`), x).toBe(`${MASK}\u200bx, x\u200b${MASK}`)
    }
    expect(maskShown('\ud83d\ude80\u200b\u{e0001}1.2.3.4\ud83d\ude80')).toBe(
      `\ud83d\ude80\u200b\u{e0001}${MASK}\ud83d\ude80`,
    )
    expect(maskShown('1.\u20682.3.4\u2069 x')).toBe(`${MASK} x`)
  })
  it('an IPv6 address at the end of a sentence', () => {
    expect(maskText('from fe80::1. And 2001:db8::... or fe80::1:')).toBe(`from ${MASK}. And ${MASK}... or ${MASK}:`)
    expect(maskText('at 12:30:45. ok: yes')).toBe('at 12:30:45. ok: yes')
  })
  it('an identifier stays hidden when an address begins in its end', () => {
    for (const s of ['player a076c4156-3071::1. left', 'player a076c4156-3071::1 left', 'a076c4156-255.10.0.9 x'])
      expect(maskText(s), s).not.toMatch(/a076|\d{2}/)
  })
  it('colons alone are no address', () => {
    for (const s of ['a ::: b', `gg ${':'.repeat(60)} wp`, 'Name::x', 'a:b', '12:30:45::: x', 'bad::: gg']) {
      expect(maskText(s)).toBe(s)
      expect(maskShown(`${s}\u200b`)).toBe(`${s}\u200b`)
    }
  })
  it('finds the next address when the one before it is hidden', () => {
    expect(maskShown('1.2.3.4\u200b5.6.\u200b7.8')).not.toMatch(/\d/)
  })
  it('a private use character is not taken for a hidden one', () => {
    expect(maskShown('\ue000 hi\u200b')).toBe('\ue000 hi\u200b')
  })
  it('a very long line takes no time', () => {
    const n = 100_000,
      t = performance.now()
    for (const s of [
      ':'.repeat(n) + 'g\u200b',
      '1:'.repeat(n / 2) + 'z\u200b',
      ':'.repeat(n) + 'a',
      '.:'.repeat(n / 2) + '1',
      'fe80::1' + '.'.repeat(n),
      '0a1b2c3d-'.repeat(n / 9) + '_',
      'hwid ' + ' '.repeat(n),
    ])
      maskShown(s)
    expect(performance.now() - t).toBeLessThan(5000) // was 15 s for the first alone
  })
  it('leaves the rest as it is', () => {
    expect(maskShown('\u20681.2.3.4\u2069 (3) \u2068Kane\u2069')).toBe(`\u2068${MASK}\u2069 (3) \u2068Kane\u2069`) // our own isolates
    for (const s of ['👩\u200d🚀 gg ❤️', 'a\tb\nc', 'خادم عربي']) expect(maskShown(s)).toBe(s)
  })
  it('containsSensitive', () => {
    expect(containsSensitive('from 1.2.3.4')).toBe(true)
    expect(containsSensitive('gg')).toBe(false)
  })
})
