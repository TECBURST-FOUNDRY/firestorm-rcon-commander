// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { describe, expect, it } from 'vitest'
import { clampPage, offsetOf, pageAfterLoad, pageCount, parsePage, parsePageSize, rangeOf } from './paging'

describe('paging', () => {
  it('parses ?page= defensively', () => {
    expect(parsePage('3')).toBe(3)
    expect(parsePage(['4', '5'])).toBe(4)
    for (const bad of [undefined, null, '', '0', '-2', '1.5', 'abc', '99999999999']) expect(parsePage(bad)).toBe(1)
  })
  it('accepts only the offered page sizes', () => {
    expect(parsePageSize('100')).toBe(100)
    expect(parsePageSize('7')).toBe(50)
    expect(parsePageSize(undefined)).toBe(50)
  })
  it('counts pages and offsets', () => {
    expect(pageCount(0, 50)).toBe(1)
    expect(pageCount(50, 50)).toBe(1)
    expect(pageCount(51, 50)).toBe(2)
    expect(pageCount(1234, 25)).toBe(50)
    expect(offsetOf(1, 50)).toBe(0)
    expect(offsetOf(3, 25)).toBe(50)
    expect(offsetOf(0, 25)).toBe(0)
  })
  it('clamps a page past the end to the last one', () => {
    expect(clampPage(99, 120, 50)).toBe(3)
    expect(clampPage(0, 120, 50)).toBe(1)
    expect(clampPage(5, 0, 50)).toBe(1)
  })
  it('describes the shown range', () => {
    expect(rangeOf(1, 50, 1234)).toEqual({ from: 1, to: 50 })
    expect(rangeOf(25, 50, 1234)).toEqual({ from: 1201, to: 1234 })
    expect(rangeOf(2, 50, 60, 10)).toEqual({ from: 51, to: 60 })
    expect(rangeOf(1, 50, 0)).toEqual({ from: 0, to: 0 })
  })
  it('asks for an earlier page when the current one ran empty', () => {
    expect(pageAfterLoad(3, 120, 50, 0)).toBe(3)
    expect(pageAfterLoad(9, 120, 50, 0)).toBe(3)
    expect(pageAfterLoad(2, 0, 50, 0)).toBeNull()
    expect(pageAfterLoad(1, 10, 50, 10)).toBeNull()
  })
})
